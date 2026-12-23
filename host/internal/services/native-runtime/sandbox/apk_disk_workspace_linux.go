//go:build linux

package sandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// The old 2612016 project-quota contract is retained for recovery of exact
// previously recorded stages only. New installation uses the bounded owned
// image in apk_loop_workspace_linux.go. Shared signed-size/free-space planning
// remains canonical. Never change host filesystem quota configuration.
const (
	apkDiskIntentName = ".workspace-quota.json"
	apkProjectInherit = 0x200
	apkFSGetXattr     = 0x801c581f
	apkFSSetXattr     = 0x401c5820
	apkQuotaGet       = 0x80000702 // QCMD(Q_GETQUOTA, PRJQUOTA)
	apkQuotaSet       = 0x80000802 // QCMD(Q_SETQUOTA, PRJQUOTA)
	apkQuotaLimits    = 1 | 4      // QIF_BLIMITS | QIF_ILIMITS
	apkQuotaUsage     = 2 | 8      // QIF_SPACE | QIF_INODES
	apkExt4Magic      = 0xef53
)

type apkProjectAttrs struct {
	Flags, ExtSize, Nextents, Project, CowExtSize uint32
	Pad                                           [8]byte
}

type apkProjectQuota struct {
	HardBlocks, SoftBlocks, Space, HardInodes, SoftInodes, Inodes, BlockTime, InodeTime uint64
	Valid                                                                               uint32
	_                                                                                   uint32
}

type apkDiskIntent struct {
	Version           int
	Session, Revision string
	Stage, Root       fileIdentity
	Mapping           Mapping
	Budget            apkWorkspaceBudget
}

func (i apkDiskIntent) valid() bool {
	return i.Version == 1 && sessionID.MatchString(i.Session) && digest.MatchString(i.Revision) &&
		i.Stage.present() && i.Root.present() && i.Root.Device == i.Stage.Device && i.Root.Inode != i.Stage.Inode && i.Root.Inode <= 1<<32-1 && i.mappingBudgetValid()
}
func (i apkDiskIntent) mappingBudgetValid() bool {
	_, e := i.Budget.options(i.Mapping)
	return e == nil && i.Budget.Bytes%1024 == 0
}
func (i apkDiskIntent) project() uint32 { return uint32(i.Root.Inode) }

// Signed installed sizes are used for planning, not as the enforcement
// boundary. The bounded filesystem covers all writes, including script output.
func apkDiskBudget(expected map[string]apkIndexEntry, policy apkWorkspaceBudget) (apkWorkspaceBudget, error) {
	if policy.Bytes < uint64(os.Getpagesize()) || policy.Bytes > 1<<63-1 || policy.Inodes == 0 || policy.Inodes > 1<<63-1 || len(expected) == 0 {
		return apkWorkspaceBudget{}, errors.New("P4_INVALID_WORKSPACE_BUDGET")
	}
	var required uint64
	for _, entry := range expected {
		if !entry.hasInstalledSize || entry.size <= 0 {
			return apkWorkspaceBudget{}, errors.New("P4_APK_INSTALLED_SIZE_MISSING")
		}
		n := max(uint64(entry.size), entry.installedSize)
		if n > policy.Bytes-required {
			return apkWorkspaceBudget{}, errors.New("P4_WORKSPACE_SIGNED_SIZE_BUDGET")
		}
		required += n
	}
	// Fixed bounded slack for database, directories, block rounding and scripts.
	// Do not enlarge the Core-authorized policy limit. Round down for the ext4 image block size.
	slack := required/4 + (64 << 20)
	effective := required + min(slack, policy.Bytes-required)
	effective = effective / 4096 * 4096
	if effective < required || effective < uint64(os.Getpagesize()) {
		return apkWorkspaceBudget{}, errors.New("P4_WORKSPACE_SIGNED_SIZE_BUDGET")
	}
	return apkWorkspaceBudget{Bytes: effective, Inodes: policy.Inodes}, nil
}

func apkDiskMountEvidence(raw, root, stage string) error {
	if e := checkAPKWorkspaceParent(raw, root, stage); e != nil {
		return e
	}
	count := 0
	for _, line := range strings.Split(raw, "\n") {
		left, right, ok := strings.Cut(line, " - ")
		f, fs := strings.Fields(left), strings.Fields(right)
		if !ok || len(f) < 6 {
			continue
		}
		if f[4] == stage || strings.HasPrefix(f[4], stage+"/") {
			return errors.New("P4_FOREIGN_OR_NESTED_WORKSPACE_MOUNT")
		}
		if f[4] == root {
			count++
			if len(fs) < 3 || fs[0] != "ext4" || !strings.Contains(","+fs[2]+",", ",prjquota,") || !strings.Contains(","+f[5]+",", ",rw,") {
				return errors.New("P4_WORKSPACE_DISK_QUOTA_UNAVAILABLE")
			}
		}
	}
	if count != 1 {
		return errors.New("P4_WORKSPACE_DISK_QUOTA_UNAVAILABLE")
	}
	return nil
}

func apkDiskFreeSpace(fs syscall.Statfs_t, b, publication apkWorkspaceBudget) error {
	if fs.Bsize <= 0 || fs.Type == tmpfsMagic {
		return errors.New("P4_WORKSPACE_DISK_QUOTA_UNAVAILABLE")
	}
	// The immutable publication is copied before the stage is removed. Require
	// room for both bounded copies plus a fixed reserve on the existing volume.
	// Other filesystem users can still consume free space; EDQUOT/ENOSPC fail
	// closed and never authorize a partial publication.
	const reserve = uint64(64 << 20)
	block := uint64(fs.Bsize)
	if publication.Bytes > 1<<63-1-reserve || b.Bytes > 1<<63-1-reserve-publication.Bytes || publication.Inodes > 1<<63-1 || b.Inodes > 1<<63-1-publication.Inodes {
		return errors.New("P4_WORKSPACE_DISK_SPACE")
	}
	need := b.Bytes + publication.Bytes + reserve
	if fs.Bavail < need/block+boolUint(need%block != 0) || fs.Ffree < b.Inodes+publication.Inodes {
		return errors.New("P4_WORKSPACE_DISK_SPACE")
	}
	return nil
}
func boolUint(v bool) uint64 {
	if v {
		return 1
	}
	return 0
}

func apkProjectAttributes(f *os.File, attrs *apkProjectAttrs, set bool) error {
	cmd := uintptr(apkFSGetXattr)
	if set {
		cmd = apkFSSetXattr
	}
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), cmd, uintptr(unsafe.Pointer(attrs)))
	if e != 0 {
		return e
	}
	return nil
}
func apkQuota(f *os.File, id uint32, q *apkProjectQuota, set bool) error {
	cmd := uintptr(apkQuotaGet)
	if set {
		cmd = apkQuotaSet
	}
	nr := uintptr(directSyscalls["quotactl_fd"])
	if nr != 443 || id == 0 {
		return errors.New("P4_WORKSPACE_DISK_QUOTA_UNAVAILABLE")
	}
	_, _, e := syscall.Syscall6(nr, f.Fd(), cmd, uintptr(id), uintptr(unsafe.Pointer(q)), 0, 0)
	if e != 0 {
		return e
	}
	return nil
}
func readAPKQuota(f *os.File, id uint32) (apkProjectQuota, error) {
	var q apkProjectQuota
	if e := apkQuota(f, id, &q, false); e != nil {
		return q, fmt.Errorf("P4_WORKSPACE_DISK_QUOTA_UNAVAILABLE: %w", e)
	}
	if q.Valid&(apkQuotaLimits|apkQuotaUsage) != (apkQuotaLimits | apkQuotaUsage) {
		return q, errors.New("P4_WORKSPACE_DISK_QUOTA_UNAVAILABLE")
	}
	return q, nil
}
func (q apkProjectQuota) matches(b apkWorkspaceBudget) bool {
	return q.HardBlocks == b.Bytes/1024 && q.SoftBlocks == 0 && q.HardInodes == b.Inodes && q.SoftInodes == 0
}
func (q apkProjectQuota) unlimited() bool { return q.matches(apkWorkspaceBudget{}) }
func setAPKQuota(f *os.File, id uint32, b apkWorkspaceBudget) error {
	q := apkProjectQuota{HardBlocks: b.Bytes / 1024, HardInodes: b.Inodes, Valid: apkQuotaLimits}
	if e := apkQuota(f, id, &q, true); e != nil {
		return fmt.Errorf("P4_WORKSPACE_DISK_QUOTA_UNAVAILABLE: %w", e)
	}
	got, e := readAPKQuota(f, id)
	if e != nil {
		return e
	}
	if !got.matches(b) {
		return errors.New("P4_WORKSPACE_DISK_QUOTA_MISMATCH")
	}
	return nil
}
func openAPKDiskRoot(path string) (*os.File, fileIdentity, syscall.Stat_t, error) {
	var st syscall.Stat_t
	fd, e := syscall.Open(path, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if e != nil {
		return nil, fileIdentity{}, st, e
	}
	f := os.NewFile(uintptr(fd), path)
	if e = syscall.Fstat(fd, &st); e != nil {
		f.Close()
		return nil, fileIdentity{}, st, e
	}
	return f, fileIdentity{uint64(st.Dev), st.Ino}, st, nil
}
func writeAPKDiskIntent(stage string, i apkDiskIntent) error {
	if !i.valid() || filepath.Base(stage) != i.Session {
		return errors.New("P4_WORKSPACE_DISK_INTENT")
	}
	f, e := os.CreateTemp(stage, ".quota-intent-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	e = errors.Join(json.NewEncoder(f).Encode(i), f.Sync(), f.Close())
	if e != nil {
		return e
	}
	path := filepath.Join(stage, apkDiskIntentName)
	if _, e = os.Lstat(path); !os.IsNotExist(e) {
		return errors.New("P4_WORKSPACE_DISK_INTENT")
	}
	if e = os.Rename(f.Name(), path); e != nil {
		return e
	}
	// Make the exclusive directory and its parent entries durable before
	// assigning a project ID that can survive a manager/kernel interruption.
	return errors.Join(syncAPKDir(stage), syncAPKDir(filepath.Dir(stage)), syncAPKDir(filepath.Dir(filepath.Dir(stage))))
}
func readAPKDiskIntent(stage string) (apkDiskIntent, error) {
	var i apkDiskIntent
	path := filepath.Join(stage, apkDiskIntentName)
	if e := checkRecordFile(path); e != nil {
		return i, e
	}
	f, e := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if e != nil {
		return i, e
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, 4097))
	d.DisallowUnknownFields()
	if d.Decode(&i) != nil || d.Decode(new(any)) != io.EOF || !i.valid() || i.Session != filepath.Base(stage) {
		return i, errors.New("P4_WORKSPACE_DISK_INTENT")
	}
	return i, nil
}

// Only the manager calls this after proving the exact worker cgroup and all
// stage mounts absent. Do not clear a quota for a different inode or project.
// Keep the inode alive until its quota has been cleared and read back, so a
// crash cannot allow another Nelvi stage to reuse the ID during cleanup.
func releaseAPKDiskStage(root, stage string, i apkDiskIntent) error {
	if !i.valid() || filepath.Dir(stage) != filepath.Join(root, "cache", "apk-staging") || filepath.Base(stage) != i.Session {
		return errors.New("P4_WORKSPACE_DISK_INTENT")
	}
	if e := workerResourcesAbsent(Request{Session: i.Session}); e != nil {
		return e
	}
	if e := noAPKRevisionMounts(root, stage); e != nil {
		return e
	}
	raw, e := os.ReadFile("/proc/self/mountinfo")
	if e != nil {
		return e
	}
	if e = apkDiskMountEvidence(string(raw), root, stage); e != nil {
		return e
	}
	sid, e := ownedDirectory(stage)
	if e != nil || sid != i.Stage {
		return errors.New("P4_WORKSPACE_DISK_IDENTITY")
	}
	saved, e := readAPKDiskIntent(stage)
	if e != nil || saved != i {
		return errors.New("P4_WORKSPACE_DISK_INTENT")
	}
	target := filepath.Join(stage, "rootfs")
	f, id, st, e := openAPKDiskRoot(target)
	// The intent is removed before unlinking the root. A missing root with
	// an extant intent cannot prove quota ownership; do not clear a reused ID.
	if os.IsNotExist(e) {
		return errors.New("P4_WORKSPACE_DISK_IDENTITY")
	}
	if e != nil {
		return e
	}
	defer f.Close()
	if id != i.Root {
		return errors.New("P4_WORKSPACE_DISK_IDENTITY")
	}
	var a apkProjectAttrs
	if e = apkProjectAttributes(f, &a, false); e != nil {
		return e
	}
	if a.Project == 0 && a.Flags&apkProjectInherit == 0 && ((st.Uid == 0 && st.Gid == 0) || (st.Uid == i.Mapping.Base && st.Gid == i.Mapping.Base)) {
		// Intent committed, but project assignment never completed. No quota was set.
		children, e := os.ReadDir(target)
		if e != nil {
			return e
		}
		if len(children) != 0 {
			return errors.New("P4_WORKSPACE_DISK_IDENTITY")
		}
	} else {
		if a.Project != i.project() || a.Flags&apkProjectInherit == 0 {
			return errors.New("P4_WORKSPACE_DISK_QUOTA_MISMATCH")
		}
		q, e := readAPKQuota(f, i.project())
		if e != nil {
			return e
		}
		if !q.matches(i.Budget) && !q.unlimited() {
			return errors.New("P4_WORKSPACE_DISK_QUOTA_MISMATCH")
		}
		children, e := os.ReadDir(target)
		if e != nil {
			return e
		}
		if q.unlimited() && len(children) != 0 {
			return errors.New("P4_WORKSPACE_DISK_QUOTA_MISMATCH")
		}
		for _, child := range children {
			if e = os.RemoveAll(filepath.Join(target, child.Name())); e != nil {
				return e
			}
		}
		if e = f.Sync(); e != nil {
			return e
		}
		if e = syscall.Fstat(int(f.Fd()), &st); e != nil {
			return e
		}
		q, e = readAPKQuota(f, i.project())
		if e != nil {
			return e
		}
		if q.Inodes != 1 || st.Blocks < 0 || q.Space != uint64(st.Blocks)*512 {
			return errors.New("P4_WORKSPACE_DISK_PROJECT_IN_USE")
		}
		if e = setAPKQuota(f, i.project(), apkWorkspaceBudget{}); e != nil {
			return e
		}
		a.Project = 0
		a.Flags &^= apkProjectInherit
		if e = apkProjectAttributes(f, &a, true); e != nil {
			return e
		}
		if e = f.Chown(0, 0); e != nil {
			return e
		}
		if e = f.Sync(); e != nil {
			return e
		}
	}
	if e = os.Remove(filepath.Join(stage, apkDiskIntentName)); e != nil {
		return e
	}
	if e = syncAPKDir(stage); e != nil {
		return e
	}
	if e = os.RemoveAll(stage); e != nil {
		return e
	}
	return syncAPKDir(filepath.Dir(stage))
}

func recoverAPKDiskWorkspaces(root string) error {
	stages := filepath.Join(root, "cache", "apk-staging")
	if _, e := os.Lstat(stages); os.IsNotExist(e) {
		return nil
	} else if e != nil {
		return e
	}
	if e := privateDir(stages); e != nil {
		return e
	}
	entries, e := os.ReadDir(stages)
	if e != nil {
		return e
	}
	for _, entry := range entries {
		if !sessionID.MatchString(entry.Name()) {
			continue
		}
		stage := filepath.Join(stages, entry.Name())
		if e = privateDir(stage); e != nil {
			return e
		}
		if _, e = os.Lstat(filepath.Join(stage, apkDiskIntentName)); os.IsNotExist(e) {
			continue
		} else if e != nil {
			return e
		}
		i, e := readAPKDiskIntent(stage)
		if e != nil {
			return e
		}
		if e = releaseAPKDiskStage(root, stage, i); e != nil {
			return e
		}
	}
	return nil
}
