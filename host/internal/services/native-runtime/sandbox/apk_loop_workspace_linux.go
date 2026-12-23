//go:build linux

package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// A disposable preallocated image, not a user quota or a raw host disk.
// Only the manager may create loop nodes and attach the exact owned image.
// Guests inherit their existing deny-all-block-device cgroup filter.
const (
	apkLoopIntentName = ".workspace-loop.json"
	apkLoopImageName  = ".workspace.ext4"
	loopGetFree       = 0x4c82
	loopConfigure     = 0x4c0a
	loopGetStatus     = 0x4c05
	loopClear         = 0x4c01
	loopAutoClear     = 4
)

type apkLoopInfo struct {
	Device, Inode, RDevice, Offset, SizeLimit  uint64
	Number, EncryptType, EncryptKeySize, Flags uint32
	FileName, CryptName                        [64]byte
	EncryptKey                                 [32]byte
	Init                                       [2]uint64
}
type apkLoopConfig struct {
	FD, BlockSize uint32
	Info          apkLoopInfo
	Reserved      [8]uint64
}
type apkLoopIntent struct {
	Version              int
	Session, Revision    string
	Stage, Target, Image fileIdentity
	Mapping              Mapping
	Budget               apkWorkspaceBudget
	Number, Minor        uint32
}

func (i apkLoopIntent) valid() bool {
	return i.Version == 1 && sessionID.MatchString(i.Session) && digest.MatchString(i.Revision) && i.Stage.present() && i.Target.present() && i.Image.present() && i.Stage.Device == i.Target.Device && i.Stage.Device == i.Image.Device && i.Stage.Inode != i.Target.Inode && i.Stage.Inode != i.Image.Inode && i.Target.Inode != i.Image.Inode && i.Mapping.valid() && i.Number < 1<<20 && i.Minor < 1<<20 && i.Budget.Bytes >= 16<<20 && i.Budget.Bytes <= 1<<63-1 && i.Budget.Bytes%4096 == 0 && i.Budget.Inodes >= 128 && i.Budget.Inodes <= 1<<32-1
}
func (i apkLoopIntent) owns(s apkLoopInfo) bool {
	return s.Device == i.Image.Device && s.Inode == i.Image.Inode && s.Number == i.Number && s.Offset == 0 && s.SizeLimit == 0 && s.Flags == loopAutoClear && s.EncryptType == 0 && s.EncryptKeySize == 0
}
func apkLoopIO(f *os.File, cmd, arg uintptr) (uintptr, error) {
	r, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), cmd, arg)
	if e != 0 {
		return 0, e
	}
	return r, nil
}
func apkLoopStatus(f *os.File) (apkLoopInfo, error) {
	var s apkLoopInfo
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), loopGetStatus, uintptr(unsafe.Pointer(&s)))
	if e != 0 {
		return s, e
	}
	return s, nil
}

// Nodes are exclusively created under a private directory on the manager's
// own /dev, never inside a guest or on the data volume. No preexisting device
// node is trusted; no existing loop association is changed by setup.
func apkLoopNode(major, minor uint32, block bool) (*os.File, string, func(), error) {
	dir, e := os.MkdirTemp("/dev", ".nelvi-apk-")
	if e != nil {
		return nil, "", nil, e
	}
	path := filepath.Join(dir, "device")
	cleanup := func() { _ = os.Remove(path); _ = os.Remove(dir) }
	kind := uint32(syscall.S_IFCHR)
	if block {
		kind = syscall.S_IFBLK
	}
	dev := int((major << 8) | (minor & 255) | ((minor &^ 255) << 12))
	if e = syscall.Mknod(path, kind|0600, dev); e != nil {
		cleanup()
		return nil, "", nil, e
	}
	f, e := os.OpenFile(path, os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if e != nil {
		cleanup()
		return nil, "", nil, e
	}
	var st syscall.Stat_t
	if e = syscall.Fstat(int(f.Fd()), &st); e != nil || st.Mode&syscall.S_IFMT != kind || st.Rdev != uint64(dev) || st.Uid != 0 || st.Gid != 0 || st.Mode&0777 != 0600 {
		f.Close()
		cleanup()
		return nil, "", nil, errors.New("P4_WORKSPACE_LOOP_IDENTITY")
	}
	var once sync.Once
	return f, path, func() { once.Do(func() { _ = f.Close(); cleanup() }) }, nil
}
func apkLoopImage(stage string, i apkLoopIntent) (*os.File, error) {
	path := filepath.Join(stage, apkLoopImageName)
	f, e := os.OpenFile(path, os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if e != nil {
		return nil, e
	}
	var st syscall.Stat_t
	if e = syscall.Fstat(int(f.Fd()), &st); e != nil || st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Mode&0777 != 0600 || st.Uid != 0 || st.Gid != 0 || st.Nlink != 1 || (fileIdentity{uint64(st.Dev), st.Ino}) != i.Image || st.Size != int64(i.Budget.Bytes) || st.Blocks < 0 || uint64(st.Blocks) < i.Budget.Bytes/512 {
		f.Close()
		return nil, errors.New("P4_WORKSPACE_LOOP_IDENTITY")
	}
	return f, nil
}
func readAPKLoopIntent(stage string) (apkLoopIntent, error) {
	var i apkLoopIntent
	path := filepath.Join(stage, apkLoopIntentName)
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
		return i, errors.New("P4_WORKSPACE_LOOP_INTENT")
	}
	return i, nil
}
func writeAPKLoopIntent(stage string, i apkLoopIntent) error {
	if !i.valid() || i.Session != filepath.Base(stage) {
		return errors.New("P4_WORKSPACE_LOOP_INTENT")
	}
	f, e := os.CreateTemp(stage, ".loop-intent-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = errors.Join(json.NewEncoder(f).Encode(i), f.Sync(), f.Close()); e != nil {
		return e
	}
	path := filepath.Join(stage, apkLoopIntentName)
	if _, e = os.Lstat(path); !os.IsNotExist(e) {
		return errors.New("P4_WORKSPACE_LOOP_INTENT")
	}
	if e = os.Rename(f.Name(), path); e != nil {
		return e
	}
	return errors.Join(syncAPKDir(stage), syncAPKDir(filepath.Dir(stage)), syncAPKDir(filepath.Dir(filepath.Dir(stage))))
}

// Select an explicit inode count that cannot be rounded above policy by
// mke2fs's per-block-group inode alignment. Read back the real capacity.
func apkLoopGeometry(b apkWorkspaceBudget) (apkWorkspaceBudget, uint64, error) {
	b.Bytes = b.Bytes / 4096 * 4096
	if b.Bytes < 16<<20 || b.Bytes > 1<<63-1 || b.Inodes < 128 || b.Inodes > 1<<32-1 {
		return b, 0, errors.New("P4_INVALID_WORKSPACE_BUDGET")
	}
	groups := (b.Bytes + (128 << 20) - 1) / (128 << 20)
	n := b.Inodes / groups / 16 * 16 * groups
	// Keep inode tables within the image even for tiny installations with a
	// generous policy inode limit. Each 256-byte inode also needs metadata.
	maxN := b.Bytes / 1024 / groups / 16 * 16 * groups
	n = min(n, maxN)
	if n < 128 {
		return b, 0, errors.New("P4_INVALID_WORKSPACE_BUDGET")
	}
	return b, n, nil
}
func apkLoopMount(raw, root, stage string, i apkLoopIntent) (string, error) {
	if e := checkAPKWorkspaceParent(raw, root, stage); e != nil {
		return "", e
	}
	target := filepath.Join(stage, "rootfs")
	var id string
	for _, line := range strings.Split(raw, "\n") {
		left, right, ok := strings.Cut(line, " - ")
		f, fs := strings.Fields(left), strings.Fields(right)
		if !ok || len(f) < 6 || len(fs) < 3 {
			continue
		}
		if f[4] != stage && !strings.HasPrefix(f[4], stage+"/") {
			continue
		}
		if f[4] != target || id != "" || f[2] != fmt.Sprintf("7:%d", i.Minor) || f[3] != "/" || fs[0] != "ext4" {
			return "", errors.New("P4_FOREIGN_OR_NESTED_WORKSPACE_MOUNT")
		}
		for _, opt := range f[6:] {
			if strings.HasPrefix(opt, "shared:") || strings.HasPrefix(opt, "master:") || strings.HasPrefix(opt, "propagate_from:") {
				return "", errors.New("P4_WORKSPACE_PROPAGATION")
			}
		}
		for _, flag := range []string{"rw", "nosuid", "nodev"} {
			if !strings.Contains(","+f[5]+",", ","+flag+",") {
				return "", errors.New("P4_WORKSPACE_MOUNT_FLAGS")
			}
		}
		id = f[0]
	}
	return id, nil
}
func apkLoopCapacity(target string, b apkWorkspaceBudget) error {
	var fs syscall.Statfs_t
	if e := syscall.Statfs(target, &fs); e != nil {
		return e
	}
	if fs.Type != apkExt4Magic || fs.Bsize != 4096 || fs.Blocks == 0 || fs.Blocks > b.Bytes/4096 || fs.Files == 0 || fs.Files > b.Inodes || fs.Bavail == 0 || fs.Ffree == 0 {
		return errors.New("P4_WORKSPACE_LOOP_CAPACITY")
	}
	return nil
}
func setupAPKLoopWorkspace(root string, w apkWorkspace, revision string, publication apkWorkspaceBudget) (_ apkWorkspace, result error) {
	b, inodes, e := apkLoopGeometry(w.budget)
	if e != nil {
		return w, e
	}
	w.budget = b
	if _, e = backingDevice(w.stage); e != nil {
		return w, e
	}
	var fs syscall.Statfs_t
	if e = syscall.Statfs(w.stage, &fs); e != nil {
		return w, e
	}
	if e = apkDiskFreeSpace(fs, b, publication); e != nil {
		return w, e
	}
	stageID, e := ownedDirectory(w.stage)
	if e != nil {
		return w, e
	}
	targetID, e := ownedDirectory(w.target)
	if e != nil {
		return w, e
	}
	f, e := os.OpenFile(filepath.Join(w.stage, apkLoopImageName), os.O_CREATE|os.O_EXCL|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if e != nil {
		return w, e
	}
	defer f.Close()
	if e = syscall.Fallocate(int(f.Fd()), 0, 0, int64(b.Bytes)); e != nil {
		return w, fmt.Errorf("P4_WORKSPACE_DISK_SPACE: %w", e)
	}
	// Format only the manager-created regular file through an inherited fd.
	// Never run mkfs against a device or a caller-selected path. No discard,
	// journal or lazy inode initialization can release reserved backing blocks.
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/sbin/mkfs.ext4", "-q", "-F", "-b", "4096", "-g", "32768", "-I", "256", "-N", fmt.Sprint(inodes), "-m", "0", "-O", "^has_journal,^orphan_file", "-E", "nodiscard,lazy_itable_init=0", "/proc/self/fd/3")
	cmd.ExtraFiles = []*os.File{f}
	cmd.Env = []string{"PATH=/sbin:/bin:/usr/sbin:/usr/bin", "LC_ALL=C"}
	if e = cmd.Run(); e != nil {
		return w, fmt.Errorf("P4_WORKSPACE_LOOP_FORMAT: %w", e)
	}
	if e = f.Sync(); e != nil {
		return w, e
	}
	var st syscall.Stat_t
	if e = syscall.Fstat(int(f.Fd()), &st); e != nil {
		return w, e
	}
	ctrl, _, closeCtrl, e := apkLoopNode(10, 237, false)
	if e != nil {
		return w, fmt.Errorf("P4_WORKSPACE_LOOP_UNAVAILABLE: %w", e)
	}
	defer closeCtrl()
	number, e := apkLoopIO(ctrl, loopGetFree, 0)
	if e != nil || number >= 1<<20 {
		return w, fmt.Errorf("P4_WORKSPACE_LOOP_CONTROL: %v", e)
	}
	rawDevice, e := os.ReadFile(fmt.Sprintf("/sys/class/block/loop%d/dev", number))
	if e != nil {
		return w, fmt.Errorf("P4_WORKSPACE_LOOP_CONTROL: %w", e)
	}
	minor, e := apkLoopMinor(string(rawDevice))
	if e != nil {
		return w, e
	}
	i := apkLoopIntent{Version: 1, Session: filepath.Base(w.stage), Revision: revision, Stage: stageID, Target: targetID, Image: fileIdentity{uint64(st.Dev), st.Ino}, Mapping: w.mapping, Budget: b, Number: uint32(number), Minor: minor}
	if !i.valid() {
		return w, errors.New("P4_WORKSPACE_LOOP_INTENT")
	}
	check, e := apkLoopImage(w.stage, i)
	if e != nil {
		return w, e
	}
	check.Close()
	dev, path, closeDev, e := apkLoopNode(7, i.Minor, true)
	if e != nil {
		return w, fmt.Errorf("P4_WORKSPACE_LOOP_NODE: %w", e)
	}
	defer closeDev()
	if e = writeAPKLoopIntent(w.stage, i); e != nil {
		return w, e
	}
	defer func() {
		if result != nil {
			closeDev()
			if e := releaseAPKLoopStage(root, w.stage, i); e != nil {
				result = errors.Join(result, fmt.Errorf("P4_WORKSPACE_RECOVERY_REQUIRED: %w", e))
			}
		}
	}()
	cfg := apkLoopConfig{FD: uint32(f.Fd()), BlockSize: 4096, Info: apkLoopInfo{Flags: loopAutoClear}}
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, dev.Fd(), loopConfigure, uintptr(unsafe.Pointer(&cfg))); errno != 0 {
		return w, fmt.Errorf("P4_WORKSPACE_LOOP_CONFIGURE: %w", errno)
	}
	info, e := apkLoopStatus(dev)
	if e != nil || !i.owns(info) {
		return w, errors.New("P4_WORKSPACE_LOOP_IDENTITY")
	}
	if e = syscall.Mount(path, w.target, "ext4", syscall.MS_NOSUID|syscall.MS_NODEV, "nodiscard"); e != nil {
		return w, fmt.Errorf("P4_WORKSPACE_LOOP_MOUNT: %w", e)
	}
	// mke2fs's recovery directory is not part of the application. Remove only
	// this known empty directory before exposing the new filesystem to APK.
	if e = os.Remove(filepath.Join(w.target, "lost+found")); e != nil && !os.IsNotExist(e) {
		return w, fmt.Errorf("P4_WORKSPACE_LOOP_ROOT_PREPARE: %w", e)
	}
	if e = prepareAPKLoopRoot(w.target, w.mapping); e != nil {
		return w, e
	}
	raw, e := os.ReadFile("/proc/self/mountinfo")
	if e != nil {
		return w, e
	}
	w.mountID, e = apkLoopMount(string(raw), root, w.stage, i)
	if e != nil || w.mountID == "" {
		return w, errors.Join(e, errors.New("P4_WORKSPACE_LOOP_MOUNT"))
	}
	w.loop = &i
	if e = w.verifyLoop(); e != nil {
		return w, e
	}
	return w, nil
}

// Set permissions while the new filesystem root still belongs to the manager.
// CHOWN is allowed, but FOWNER is intentionally absent from the manager policy.
// DAC_OVERRIDE cannot authorize chmod after ownership has been transferred.
func prepareAPKLoopRoot(target string, mapping Mapping) error {
	if !mapping.valid() {
		return errors.New("P4_WORKSPACE_LOOP_ROOT_PREPARE")
	}
	if e := os.Chmod(target, 0700); e != nil {
		return fmt.Errorf("P4_WORKSPACE_LOOP_ROOT_CHMOD: %w", e)
	}
	if e := os.Chown(target, int(mapping.Base), int(mapping.Base)); e != nil {
		return fmt.Errorf("P4_WORKSPACE_LOOP_ROOT_CHOWN: %w", e)
	}
	return nil
}
func (w apkWorkspace) verifyLoop() error {
	i := w.loop
	if i == nil || !i.valid() || i.Budget != w.budget || i.Mapping != w.mapping {
		return errors.New("P4_WORKSPACE_LOOP_INTENT")
	}
	saved, e := readAPKLoopIntent(w.stage)
	if e != nil || saved != *i {
		return errors.New("P4_WORKSPACE_LOOP_INTENT")
	}
	if id, e := ownedDirectory(w.stage); e != nil || id != i.Stage {
		return errors.New("P4_WORKSPACE_LOOP_IDENTITY")
	}
	img, e := apkLoopImage(w.stage, *i)
	if e != nil {
		return e
	}
	img.Close()
	raw, e := os.ReadFile("/proc/self/mountinfo")
	if e != nil {
		return e
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(w.stage)))
	id, e := apkLoopMount(string(raw), root, w.stage, *i)
	if e != nil || id == "" || id != w.mountID {
		return errors.New("P4_WORKSPACE_LOOP_IDENTITY")
	}
	dev, _, closeDev, e := apkLoopNode(7, i.Minor, true)
	if e != nil {
		return e
	}
	defer closeDev()
	s, e := apkLoopStatus(dev)
	if e != nil || !i.owns(s) {
		return errors.New("P4_WORKSPACE_LOOP_IDENTITY")
	}
	st, e := os.Lstat(w.target)
	if e != nil {
		return e
	}
	ss, ok := st.Sys().(*syscall.Stat_t)
	if !ok || !st.IsDir() || ss.Uid != w.mapping.Base || ss.Gid != w.mapping.Base || st.Mode().Perm() != 0700 {
		return errors.New("P4_WORKSPACE_OWNER_MISMATCH")
	}
	return apkLoopCapacity(w.target, w.budget)
}
func releaseAPKLoopStage(root, stage string, i apkLoopIntent) error {
	if !i.valid() || filepath.Dir(stage) != filepath.Join(root, "cache", "apk-staging") || filepath.Base(stage) != i.Session {
		return errors.New("P4_WORKSPACE_LOOP_INTENT")
	}
	if e := workerResourcesAbsent(Request{Session: i.Session}); e != nil {
		return e
	}
	saved, e := readAPKLoopIntent(stage)
	if e != nil || saved != i {
		return errors.New("P4_WORKSPACE_LOOP_INTENT")
	}
	if id, e := ownedDirectory(stage); e != nil || id != i.Stage {
		return errors.New("P4_WORKSPACE_LOOP_IDENTITY")
	}
	img, e := apkLoopImage(stage, i)
	if e != nil {
		return e
	}
	defer img.Close()
	raw, e := os.ReadFile("/proc/self/mountinfo")
	if e != nil {
		return e
	}
	mounted, e := apkLoopMount(string(raw), root, stage, i)
	if e != nil {
		return e
	}
	dev, _, closeDev, e := apkLoopNode(7, i.Minor, true)
	if e == nil {
		defer closeDev()
		s, se := apkLoopStatus(dev)
		if se == nil && i.owns(s) {
			if mounted != "" {
				if e = syscall.Unmount(filepath.Join(stage, "rootfs"), 0); e != nil {
					return e
				}
			}
			// AUTOCLEAR guarantees that the association cannot survive the last
			// reference. Clear only a still-open fd with the exact image identity.
			if _, e = apkLoopIO(dev, loopClear, 0); e != nil && !errors.Is(e, syscall.ENXIO) {
				return e
			}
			closeDev()
		} else if mounted != "" || (se != nil && !errors.Is(se, syscall.ENXIO)) || (se == nil && s.Device == i.Image.Device && s.Inode == i.Image.Inode) {
			return errors.New("P4_WORKSPACE_LOOP_IDENTITY")
		}
	} else if mounted != "" || (!errors.Is(e, syscall.ENODEV) && !errors.Is(e, syscall.ENXIO) && !errors.Is(e, syscall.ENOENT)) {
		return e
	}
	if e = proveAPKLoopDetached(i); e != nil {
		return e
	}
	if e = noAPKRevisionMounts(root, stage); e != nil {
		return e
	}
	if id, e := ownedDirectory(filepath.Join(stage, "rootfs")); e != nil || id != i.Target {
		return errors.New("P4_WORKSPACE_LOOP_IDENTITY")
	}
	// The intent is removed only after the mount is gone and the loop cleared.
	// A crash before deleting the stage leaves a normal private disposable stage.
	if e = os.Remove(filepath.Join(stage, apkLoopIntentName)); e != nil {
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
func recoverAPKLoopWorkspaces(root string) error {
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
		if _, e = os.Lstat(filepath.Join(stage, apkLoopIntentName)); os.IsNotExist(e) {
			if e = recoverUnattachedAPKLoopImage(root, stage); e != nil {
				return e
			}
			continue
		} else if e != nil {
			return e
		}
		i, e := readAPKLoopIntent(stage)
		if e != nil {
			return e
		}
		if e = releaseAPKLoopStage(root, stage, i); e != nil {
			return e
		}
	}
	return nil
}
func apkWorkspaceIntentsAbsent(stage string) bool {
	for _, n := range []string{apkDiskIntentName, apkLoopIntentName} {
		if _, e := os.Lstat(filepath.Join(stage, n)); !os.IsNotExist(e) {
			return false
		}
	}
	return true
}

// Real kernel capacity checks on the disposable platform probe. The block
// write must exhaust the filesystem, and so must separate inode allocation.
func probeAPKLoopCapacity(w apkWorkspace) (result error) {
	if w.loop == nil || w.budget.Bytes > 16<<20 || w.budget.Inodes > 128 {
		return errors.New("P4_WORKSPACE_LOOP_CAPACITY")
	}
	if e := w.verify(); e != nil {
		return e
	}
	path := filepath.Join(w.target, ".capacity-probe")
	f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	e = syscall.Fallocate(int(f.Fd()), 0, 0, int64(w.budget.Bytes)+4096)
	closeErr := errors.Join(f.Close(), os.Remove(path))
	if !errors.Is(e, syscall.ENOSPC) || closeErr != nil {
		return errors.Join(errors.New("P4_WORKSPACE_DISK_ENFORCEMENT"), e, closeErr)
	}
	var fs syscall.Statfs_t
	if e = syscall.Statfs(w.target, &fs); e != nil {
		return e
	}
	var created []string
	defer func() {
		for _, p := range created {
			result = errors.Join(result, os.Remove(p))
		}
	}()
	for n := uint64(0); n <= w.budget.Inodes; n++ {
		p := filepath.Join(w.target, fmt.Sprintf(".inode-probe-%d", n))
		f, e := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if errors.Is(e, syscall.ENOSPC) {
			if n == 0 || n != fs.Ffree {
				return errors.New("P4_WORKSPACE_DISK_ENFORCEMENT")
			}
			return nil
		}
		if e != nil {
			return e
		}
		created = append(created, p)
		if e = f.Close(); e != nil {
			return e
		}
	}
	return errors.New("P4_WORKSPACE_DISK_ENFORCEMENT")
}

func apkLoopMinor(raw string) (uint32, error) {
	major, minor, ok := strings.Cut(strings.TrimSpace(raw), ":")
	n, e := strconv.ParseUint(minor, 10, 20)
	if !ok || major != "7" || e != nil || strconv.FormatUint(n, 10) != minor {
		return 0, errors.New("P4_WORKSPACE_LOOP_CONTROL")
	}
	return uint32(n), nil
}

// A clear ioctl can be deferred by the kernel until the last open reference.
// Read back after closing our fd. If a foreign association reused the number,
// do not detach it; only the recorded image must be proven absent.
func proveAPKLoopDetached(i apkLoopIntent) error {
	f, _, closeNode, e := apkLoopNode(7, i.Minor, true)
	if e != nil {
		if errors.Is(e, syscall.ENXIO) || errors.Is(e, syscall.ENODEV) {
			return nil
		}
		return e
	}
	defer closeNode()
	s, e := apkLoopStatus(f)
	if errors.Is(e, syscall.ENXIO) {
		return nil
	}
	if e != nil {
		return e
	}
	if s.Device == i.Image.Device && s.Inode == i.Image.Inode {
		return errors.New("P4_WORKSPACE_LOOP_IDENTITY")
	}
	return nil
}

// The intent is committed before the first possible attach. If the unique
// image exists without that intent, it is either pre-attach or post-detach.
// A legacy or ambiguous stage is never adopted or deleted.
func recoverUnattachedAPKLoopImage(root, stage string) error {
	st, e := os.Lstat(filepath.Join(stage, apkLoopImageName))
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || s.Uid != 0 || s.Gid != 0 || s.Nlink != 1 || !apkWorkspaceIntentsAbsent(stage) {
		return errors.New("P4_WORKSPACE_LOOP_IDENTITY")
	}
	if _, e = ownedDirectory(stage); e != nil {
		return e
	}
	if _, e = ownedDirectory(filepath.Join(stage, "rootfs")); e != nil {
		return e
	}
	if e = workerResourcesAbsent(Request{Session: filepath.Base(stage)}); e != nil {
		return e
	}
	if e = noAPKRevisionMounts(root, stage); e != nil {
		return e
	}
	if e = os.RemoveAll(stage); e != nil {
		return e
	}
	return syncAPKDir(filepath.Dir(stage))
}
