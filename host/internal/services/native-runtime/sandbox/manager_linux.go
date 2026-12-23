package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The runtime manager is the only process authorized to establish this tree.
// This candidate setup is intentionally restricted to a fresh, private cgroup
// namespace. Existing live cgroups are never adopted or cleared by bootstrap;
// P5 reconciles persistent local session evidence after fresh delegation.
const managerGroup = "nelvi-native-manager"
const appsGroup = "nelvi-native-apps"
const requiredControllers = "+cpu +memory +pids +io"

// Manager is the local construction boundary, not a second admission store.
// A trusted future P4/P5 caller holds the canonical allocation lock and
// supplies verified revision evidence and current reservations.
type Manager struct {
	mu             sync.Mutex
	create         func(context.Context, Request, []Mapping, func(string) error) (Created, error)
	verifyRoot     func(context.Context, Request) error
	admit          func(Limits) error
	allocate       func(Request) (Limits, error)
	lifecycle      *sessionLedger
	closing        bool
	installBlocked bool
}

// createVerifiedLocked is the existing construction gate, now reachable only
// via StartSession with committed intent and bundle ownership callbacks.
// The caller holds the manager mutex; no application or transport calls it.
func (m *Manager) createVerifiedLocked(ctx context.Context, r Request, reserved []Mapping, verify func(Request) error, intent func(Request) error, ownBundle func(string) error) (Created, error) {
	if m == nil || m.create == nil || m.verifyRoot == nil || verify == nil || len(r.Seccomp) != 0 {
		return Created{}, errors.New("P3_TRUSTED_MANAGER_REQUIRED")
	}
	r.Seccomp = sessionSeccomp(r.Graphical, r.PublicInternet)
	r.Limits = r.Limits.appLimits()
	if r.Provider != nil && !r.Provider.matches(bindingFor(r)) {
		return Created{}, errors.New("P8_PROVIDER_BINDING_INVALID")
	}
	if err := r.validate(); err != nil {
		return Created{}, err
	}
	if err := checkMapping(r.Mapping, reserved); err != nil {
		return Created{}, err
	}
	if err := verify(r); err != nil {
		return Created{}, fmt.Errorf("P3_REVISION_UNVERIFIED: %w", err)
	}
	if err := m.verifyRoot(ctx, r); err != nil {
		return Created{}, fmt.Errorf("P4_REVISION_UNVERIFIED: %w", err)
	}
	if m.allocate == nil {
		return Created{}, errors.New("P3_RESOURCE_ALLOCATOR_REQUIRED")
	}
	limits, err := m.allocate(r)
	if err != nil {
		return Created{}, err
	}
	r.Limits = limits
	if err := r.validate(); err != nil {
		return Created{}, err
	}
	if r.Limits.Memory <= 0 || r.Limits.CPUQuota <= 0 {
		return Created{}, errors.New("P3_RESOURCE_ALLOCATOR_REQUIRED")
	}
	if intent == nil || ownBundle == nil {
		return Created{}, errors.New("P5_SESSION_INTENT_REQUIRED")
	}
	if err := intent(r); err != nil {
		return Created{}, err
	}
	return m.create(ctx, r, reserved, ownBundle)
}

// BootstrapManager runs only as root PID 1 on the verified private Docker
// cgroup namespace. It never binds the host hierarchy.
func BootstrapManager() (*Manager, error) {
	if os.Getpid() != 1 || os.Geteuid() != 0 {
		return nil, errors.New("P3_MANAGER_NOT_ROOT_PID1")
	}
	member, err := os.ReadFile("/proc/self/cgroup")
	if err != nil || strings.TrimSpace(string(member)) != "0::/" {
		return nil, errors.New("P3_MANAGER_NOT_AT_CGROUP_ROOT")
	}
	if err := managerCapabilities(); err != nil {
		return nil, err
	}
	if err := prepareDelegatedMount(); err != nil {
		return nil, err
	}
	if err := bootstrapTree(cgroupRoot, os.Getpid(), os.ReadFile, os.ReadDir, os.Mkdir, os.WriteFile); err != nil {
		return nil, err
	}
	ledger, err := recoverSessionLedger(managedRoot)
	if err != nil {
		return nil, fmt.Errorf("P5_SESSION_RECOVERY: %w", err)
	}
	if _, err := profileInventory(managedRoot); err != nil {
		return nil, err
	}
	if err := recoverAPKDiskWorkspaces(managedRoot); err != nil {
		return nil, fmt.Errorf("P4_WORKSPACE_RECOVERY_REQUIRED: %w", err)
	}
	if err := recoverAPKLoopWorkspaces(managedRoot); err != nil {
		return nil, fmt.Errorf("P4_WORKSPACE_RECOVERY_REQUIRED: %w", err)
	}
	if err := ledger.pruneRawDiagnostics(time.Now()); err != nil {
		return nil, err
	}
	return &Manager{create: ledger.create, verifyRoot: verifyAPKRevision, admit: admitDirectResources, allocate: allocateAppResources, lifecycle: ledger}, nil
}

// Only the existing private cgroup2 namespace root may be delegated.
// Missing or ambiguous evidence blocks initialization.
type privateCgroupMount struct {
	id, device string
	readonly   bool
}

func checkPrivateMountInfo(raw string) error {
	_, err := privateCgroupMountInfo(raw)
	return err
}
func privateCgroupMountInfo(raw string) (privateCgroupMount, error) {
	var result privateCgroupMount
	matches := 0
	for _, line := range strings.Split(raw, "\n") {
		left, right, ok := strings.Cut(line, " - ")
		f := strings.Fields(left)
		fs := strings.Fields(right)
		if ok && len(f) >= 6 && strings.HasPrefix(f[4], cgroupRoot+"/") {
			return result, errors.New("P3_CGROUP_NESTED_MOUNT")
		}
		if !ok || len(f) < 6 || f[4] != cgroupRoot {
			continue
		}
		matches++
		if f[3] != "/" || len(fs) < 1 || fs[0] != "cgroup2" {
			return result, errors.New("P3_CGROUP_MOUNT_NOT_NAMESPACE_ROOT")
		}
		options := "," + f[5] + ","
		if len(fs) < 3 || !strings.Contains(","+fs[2]+",", ",rw,") || !strings.Contains(options, ",nosuid,") || !strings.Contains(options, ",nodev,") || !strings.Contains(options, ",noexec,") || (strings.Contains(options, ",ro,") == strings.Contains(options, ",rw,")) {
			return result, errors.New("P3_CGROUP_MOUNT_FLAGS_INVALID")
		}
		result = privateCgroupMount{f[0], f[2], strings.Contains(options, ",ro,")}
		for _, opt := range f[6:] {
			if strings.HasPrefix(opt, "shared:") || strings.HasPrefix(opt, "master:") || strings.HasPrefix(opt, "propagate_from:") {
				return result, errors.New("P3_CGROUP_MOUNT_PROPAGATION")
			}
		}
	}
	if matches != 1 {
		return result, errors.New("P3_CGROUP_MOUNT_AMBIGUOUS")
	}
	return result, nil
}
func checkUncappedRoot(read readFileFn) error {
	for _, name := range []string{"memory.max", "pids.max", "cpu.max"} {
		b, err := read(filepath.Join(cgroupRoot, name))
		f := strings.Fields(string(b))
		want := 1
		if name == "cpu.max" {
			want = 2
		}
		if err != nil || len(f) != want || f[0] != "max" {
			return errors.New("P3_CGROUP_PARENT_POLICY")
		}
		if want == 2 {
			n, e := strconv.ParseUint(f[1], 10, 64)
			if e != nil || n < 1000 || n > 1000000 {
				return errors.New("P3_CGROUP_PARENT_POLICY")
			}
		}
	}
	b, err := read(filepath.Join(cgroupRoot, "cgroup.procs"))
	if err != nil || strings.TrimSpace(string(b)) != "1" {
		return errors.New("P3_CGROUP_ROOT_NOT_EXCLUSIVE")
	}
	return nil
}
func prepareDelegatedMount() error {
	return prepareDelegatedMountWith(os.ReadFile, syscall.Statfs, syscall.Mount)
}
func prepareDelegatedMountWith(read readFileFn, stat func(string, *syscall.Statfs_t) error, mount func(string, string, string, uintptr, string) error) error {
	raw, err := read("/proc/self/mountinfo")
	if err != nil {
		return err
	}
	before, err := privateCgroupMountInfo(string(raw))
	if err != nil {
		return err
	}
	if err = checkUncappedRoot(read); err != nil {
		return err
	}
	var fs syscall.Statfs_t
	if err = stat(cgroupRoot, &fs); err != nil {
		return err
	}
	if fs.Type != 0x63677270 || (fs.Flags&1 != 0) != before.readonly {
		return errors.New("P3_CGROUP2_MOUNT_EVIDENCE_CHANGED")
	}
	if before.readonly {
		// Change only the VFS flags of this existing private mount. A plain
		// cgroup2 mount can fail with EBUSY and a superblock remount could
		// affect other containers. Never remount the superblock or bind a host tree.
		if err = mount("", cgroupRoot, "", syscall.MS_REMOUNT|syscall.MS_BIND|syscall.MS_NOSUID|syscall.MS_NODEV|syscall.MS_NOEXEC, ""); err != nil {
			return fmt.Errorf("P3_PRIVATE_CGROUP_REMOUNT: %w", err)
		}
	}
	raw, err = read("/proc/self/mountinfo")
	if err != nil {
		return err
	}
	after, err := privateCgroupMountInfo(string(raw))
	if err != nil {
		return err
	}
	if before.id != after.id || before.device != after.device || after.readonly {
		return errors.New("P3_CGROUP_MOUNT_IDENTITY_CHANGED_OR_READONLY")
	}
	if err = stat(cgroupRoot, &fs); err != nil {
		return err
	}
	if fs.Type != 0x63677270 || fs.Flags&1 != 0 {
		return errors.New("P3_CGROUP2_WRITABLE_REQUIRED")
	}
	return checkUncappedRoot(read)
}
func managerCapabilities() error {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return err
	}
	return checkManagerCapabilityStatus(string(b))
}
func checkManagerCapabilityStatus(raw string) error {
	if _, err := nestedSeccompCount(raw); err != nil {
		return err
	}
	var want uint64
	for _, c := range managerCapabilityBits {
		want |= uint64(1) << c.bit
	}
	found := map[string]bool{}
	for _, line := range strings.Split(raw, "\n") {
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch key {
		case "CapEff", "CapPrm", "CapBnd":
			mask, err := strconv.ParseUint(strings.TrimSpace(val), 16, 64)
			if err != nil || mask != want {
				return fmt.Errorf("P3_MANAGER_CAPABILITY_MISMATCH: %s", key)
			}
			found[key] = true
		case "CapInh", "CapAmb":
			mask, err := strconv.ParseUint(strings.TrimSpace(val), 16, 64)
			if err != nil || mask != 0 {
				return fmt.Errorf("P3_MANAGER_CAPABILITY_MISMATCH: %s", key)
			}
			found[key] = true
		case "NoNewPrivs":
			if strings.TrimSpace(val) != "1" {
				return errors.New("P3_MANAGER_NO_NEW_PRIVS_REQUIRED")
			}
			found[key] = true
		case "Seccomp":
			if strings.TrimSpace(val) != "2" {
				return errors.New("P3_MANAGER_SECCOMP_FILTER_REQUIRED")
			}
			found[key] = true
		}
	}
	if len(found) != 7 {
		return errors.New("P3_MANAGER_CAPABILITY_EVIDENCE_MISSING")
	}
	return nil
}

type readFileFn func(string) ([]byte, error)
type readDirFn func(string) ([]os.DirEntry, error)
type mkdirFn func(string, os.FileMode) error
type writeFileFn func(string, []byte, os.FileMode) error

func bootstrapTree(root string, pid int, read readFileFn, list readDirFn, mkdir mkdirFn, write writeFileFn) error {
	if pid != 1 {
		return errors.New("P3_MANAGER_NOT_PID1")
	}
	b, err := read(filepath.Join(root, "cgroup.controllers"))
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, c := range strings.Fields(string(b)) {
		have[c] = true
	}
	for _, c := range []string{"cpu", "memory", "pids", "io"} {
		if !have[c] {
			return fmt.Errorf("P3_CONTROLLER_UNAVAILABLE: %s", c)
		}
	}
	b, err = read(filepath.Join(root, "cgroup.procs"))
	if err != nil || strings.TrimSpace(string(b)) != strconv.Itoa(pid) {
		return errors.New("P3_CGROUP_ROOT_NOT_EXCLUSIVE")
	}
	entries, err := list(root)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			return errors.New("P3_CGROUP_TREE_ALREADY_PRESENT")
		}
	}
	manager, apps := filepath.Join(root, managerGroup), filepath.Join(root, appsGroup)
	if err = mkdir(manager, 0700); err != nil {
		return err
	}
	if err = write(filepath.Join(manager, "cgroup.procs"), []byte(strconv.Itoa(pid)), 0); err != nil {
		return err
	}
	b, err = read(filepath.Join(manager, "cgroup.procs"))
	if err != nil || strings.TrimSpace(string(b)) != strconv.Itoa(pid) {
		return errors.New("P3_MANAGER_CGROUP_MOVE_UNVERIFIED")
	}
	b, err = read(filepath.Join(root, "cgroup.procs"))
	if err != nil || len(strings.Fields(string(b))) != 0 {
		return errors.New("P3_CGROUP_ROOT_NOT_EMPTY")
	}
	if err = write(filepath.Join(root, "cgroup.subtree_control"), []byte(requiredControllers), 0); err != nil {
		return err
	}
	if err = configureManagerBudget(manager, read, write); err != nil {
		return err
	}
	if err = mkdir(apps, 0700); err != nil {
		return err
	}
	if err = write(filepath.Join(apps, "cgroup.subtree_control"), []byte(requiredControllers), 0); err != nil {
		return err
	}
	for _, dir := range []string{root, apps} {
		for _, name := range []string{"cgroup.controllers", "cgroup.subtree_control"} {
			b, err = read(filepath.Join(dir, name))
			if err != nil {
				return err
			}
			have = map[string]bool{}
			for _, c := range strings.Fields(string(b)) {
				have[c] = true
			}
			for _, c := range []string{"cpu", "memory", "pids", "io"} {
				if !have[c] {
					return fmt.Errorf("P3_CONTROLLER_NOT_DELEGATED: %s", c)
				}
			}
		}
	}
	return nil
}
