package sandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

// directInitArg is private to the trusted manager executable. The bootstrap
// process receives its complete configuration via inherited descriptors, not
// environment variables, a guest-visible socket, or a command from a NAPP.
const directInitArg = "--nelvi-direct-init"
const directExecArg = "--nelvi-direct-exec"
const directGuestUID = 65532
const directInitLimit = 2 << 20

// directInitSpec is the fixed manager-owned guest and installer launch contract.
type directInitSpec struct {
	Root                              string
	Mapping                           Mapping
	Args                              []string
	Env                               []string
	Policy                            json.RawMessage
	Session                           string
	Graphical, PublicInternet, Worker bool
	GraphicsProtocol                  string
	ProfileKey                        string
}

func (s directInitSpec) validate() error {
	if s.GraphicsProtocol != "" && (s.GraphicsProtocol != "nelvi-ngs-v1" || !s.Graphical || s.Worker) {
		return errors.New("NWC_GRAPHICS_PROTOCOL")
	}
	if !s.Mapping.valid() || !filepath.IsAbs(s.Root) || filepath.Clean(s.Root) != s.Root || s.Root == "/" || len(s.Args) == 0 || len(s.Args) > 32768 || !filepath.IsAbs(s.Args[0]) || filepath.Clean(s.Args[0]) != s.Args[0] {
		return errors.New("NATIVE_DIRECT_INIT_SPEC")
	}
	for _, a := range append(append([]string{}, s.Args...), s.Env...) {
		if len(a) > 4096 || strings.ContainsRune(a, 0) {
			return errors.New("NATIVE_DIRECT_INIT_ARGUMENT")
		}
	}
	if s.Worker {
		if !sessionID.MatchString(s.Session) || s.Root != apkWorkerRoot || s.Graphical || s.PublicInternet || s.ProfileKey != "" || string(s.Policy) != string(apkWorkerSeccomp()) {
			return errors.New("NATIVE_DIRECT_WORKER_SPEC")
		}
	} else {
		if s.PublicInternet && !s.Graphical || (s.ProfileKey != "" && !digest.MatchString(s.ProfileKey)) || string(s.Policy) != string(sessionSeccomp(s.Graphical, s.PublicInternet)) {
			return errors.New("NATIVE_DIRECT_INIT_POLICY")
		}
		if s.Session != "" {
			if !sessionID.MatchString(s.Session) || s.Root != filepath.Join(managedRoot, "sessions", s.Session, "rootfs") {
				return errors.New("NATIVE_DIRECT_ROOT_BINDING")
			}
		} else if s.Graphical || s.PublicInternet || s.ProfileKey != "" {
			return errors.New("NATIVE_DIRECT_SESSION_REQUIRED")
		}
	}
	return nil
}

func directChildAttrs(mapping Mapping, g *directCgroup) (*syscall.SysProcAttr, error) {
	if !mapping.valid() {
		return nil, errors.New("NATIVE_DIRECT_MAPPING")
	}
	if g == nil || g.fd == nil {
		return nil, errors.New("NATIVE_DIRECT_CGROUP_REQUIRED")
	}
	if err := g.verify(); err != nil {
		return nil, err
	}
	attr := directNamespaceAttrs()
	attr.UseCgroupFD = true
	attr.CgroupFD = int(g.fd.Fd())
	return attr, nil
}

// The mount/PID namespaces are established while the trusted supervisor is
// still in the Manager user namespace. Mounting proc after entering the
// mapped user namespace can be rejected by the kernel for Docker's masked
// proc mounts. The untrusted executable enters its own user namespace only
// after the supervisor has completely detached the old root.
func directNamespaceAttrs() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		Cloneflags:   syscall.CLONE_NEWNS | syscall.CLONE_NEWPID | syscall.CLONE_NEWUTS | syscall.CLONE_NEWIPC | syscall.CLONE_NEWNET,
		Unshareflags: syscall.CLONE_NEWCGROUP,
	}
}
func directUserAttrs(mapping Mapping) *syscall.SysProcAttr {
	ids := []syscall.SysProcIDMap{{ContainerID: 0, HostID: int(mapping.Base), Size: int(mappingSize)}}
	return &syscall.SysProcAttr{
		Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET, UidMappings: ids, GidMappings: ids, GidMappingsEnableSetgroups: true,
		Credential: &syscall.Credential{Uid: 0, Gid: 0, Groups: []uint32{}},
	}
}

// Guest init always pivots away from the Manager's filesystem. Only trusted
// code runs during setup. Failure does not fall back to chroot or a shared
// namespace. In particular no application can inherit manager directory fds.
func directSetupRoot(spec directInitSpec, sysctlDir **os.File) error {
	root := spec.Root
	st, err := os.Lstat(root)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return errors.New("NATIVE_DIRECT_ROOT_INVALID")
	}
	if err = syscall.Mount("", "/", "", syscall.MS_REC|syscall.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("NATIVE_DIRECT_PROPAGATION: %w", err)
	}
	if err = syscall.Mount(root, root, "", syscall.MS_BIND, ""); err != nil {
		return fmt.Errorf("NATIVE_DIRECT_ROOT_BIND: %w", err)
	}
	flags := uintptr(syscall.MS_BIND | syscall.MS_REMOUNT | syscall.MS_NODEV | syscall.MS_NOSUID)
	if spec.Worker {
		flags |= syscall.MS_RDONLY
	}
	if err = syscall.Mount("", root, "", flags, ""); err != nil {
		return fmt.Errorf("NATIVE_DIRECT_ROOT_FLAGS: %w", err)
	}
	if err = validateDirectRootTargets(root, spec.Worker); err != nil {
		return err
	}
	if err = syscall.Mount("proc", filepath.Join(root, "proc"), "proc", syscall.MS_NOSUID|syscall.MS_NODEV|syscall.MS_NOEXEC, ""); err != nil {
		return fmt.Errorf("NATIVE_DIRECT_PROC: %w", err)
	}
	if err = syscall.Mount("tmpfs", filepath.Join(root, "tmp"), "tmpfs", syscall.MS_NOSUID|syscall.MS_NODEV|syscall.MS_NOEXEC, "mode=1777,size=16m"); err != nil {
		return fmt.Errorf("NATIVE_DIRECT_TMP: %w", err)
	}
	if err = syscall.Mount("tmpfs", filepath.Join(root, "dev"), "tmpfs", syscall.MS_NOSUID|syscall.MS_NOEXEC, "mode=755,size=64m"); err != nil {
		return fmt.Errorf("NATIVE_DIRECT_DEV: %w", err)
	}
	// Headless guests need no sysfs. Mask it instead of exposing a tree from
	// the manager or trusting the content of a revision's /sys directory.
	if !spec.Worker {
		if err = syscall.Mount("tmpfs", filepath.Join(root, "sys"), "tmpfs", syscall.MS_RDONLY|syscall.MS_NOSUID|syscall.MS_NODEV|syscall.MS_NOEXEC, "mode=0555,size=4k"); err != nil {
			return fmt.Errorf("NATIVE_DIRECT_SYS: %w", err)
		}
	}
	// Bind only standard existing character devices, never an arbitrary device
	// or a device node supplied by the app. A nodev root and a nested seccomp
	// deny all other device creation/mount operations.
	for _, d := range []struct {
		name         string
		major, minor uint64
	}{{"null", 1, 3}, {"zero", 1, 5}, {"full", 1, 7}, {"random", 1, 8}, {"urandom", 1, 9}} {
		source := filepath.Join("/dev", d.name)
		var info syscall.Stat_t
		if err = syscall.Stat(source, &info); err != nil || info.Mode&syscall.S_IFMT != syscall.S_IFCHR || uint64(info.Rdev) != (d.major<<8|d.minor) {
			return fmt.Errorf("NATIVE_DIRECT_DEVICE_IDENTITY: %s", d.name)
		}
		target := filepath.Join(root, "dev", d.name)
		f, e := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		if e = f.Close(); e != nil {
			return e
		}
		if err = syscall.Mount(source, target, "", syscall.MS_BIND, ""); err != nil {
			return fmt.Errorf("NATIVE_DIRECT_DEVICE_BIND: %s: %w", d.name, err)
		}
	}
	for _, d := range []struct{ name, target string }{{"fd", "/proc/self/fd"}, {"stdin", "/proc/self/fd/0"}, {"stdout", "/proc/self/fd/1"}, {"stderr", "/proc/self/fd/2"}} {
		if err = os.Symlink(d.target, filepath.Join(root, "dev", d.name)); err != nil {
			return err
		}
	}
	// Keep one private bootstrap-only handle to the original proc mount. The
	// mapped child uses it solely to normalize its own network namespace,
	// before dropping privileges. The visible proc/sys remains read-only.
	*sysctlDir, err = os.Open(filepath.Join(root, "proc", "sys"))
	if err != nil {
		return fmt.Errorf("NATIVE_DIRECT_NETWORK_SYSCTL_HANDLE: %w", err)
	}
	// Do not expose kernel tunables writable or host-global sensitive proc files.
	for _, name := range []string{"sys", "bus", "irq"} {
		p := filepath.Join(root, "proc", name)
		if err = syscall.Mount(p, p, "", syscall.MS_BIND, ""); err != nil {
			return err
		}
		if err = syscall.Mount("", p, "", syscall.MS_BIND|syscall.MS_REMOUNT|syscall.MS_RDONLY|syscall.MS_NOSUID|syscall.MS_NODEV|syscall.MS_NOEXEC, ""); err != nil {
			return err
		}
	}
	for _, name := range []string{"kcore", "keys", "timer_list", "sysrq-trigger", "interrupts"} {
		p := filepath.Join(root, "proc", name)
		if _, e := os.Lstat(p); os.IsNotExist(e) {
			continue
		} else if e != nil {
			return e
		}
		if err = syscall.Mount(filepath.Join(root, "dev/null"), p, "", syscall.MS_BIND, ""); err != nil {
			return err
		}
	}
	if err = directMountGuestPaths(spec); err != nil {
		return err
	}
	if err = os.Mkdir(filepath.Join(root, "dev", "shm"), 01777); err != nil {
		return err
	}
	if err = syscall.Mount("tmpfs", filepath.Join(root, "dev", "shm"), "tmpfs", syscall.MS_NOSUID|syscall.MS_NODEV|syscall.MS_NOEXEC, "mode=1777,size=64m"); err != nil {
		return err
	}
	if err = syscall.Chdir(root); err != nil {
		return err
	}
	if err = syscall.PivotRoot(".", "."); err != nil {
		return fmt.Errorf("NATIVE_DIRECT_PIVOT: %w", err)
	}
	if err = syscall.Unmount(".", syscall.MNT_DETACH); err != nil {
		return fmt.Errorf("NATIVE_DIRECT_OLD_ROOT: %w", err)
	}
	if err = syscall.Chdir("/"); err != nil {
		return err
	}
	return nil
}

func directDropIdentity(uid int, keep ...uint64) error {
	var mask uint64
	if len(keep) > 0 {
		mask = keep[0]
	}
	if mask != 0 && (uid != 0 || (mask != directWorkerCaps && mask != directAPKInstallCaps)) {
		return errors.New("NATIVE_DIRECT_CAP_POLICY")
	}
	// This bootstrap process is separate from the manager. Remove privileges
	// on every Go bootstrap thread before allowing the locked exec thread to
	// run the untrusted guest.
	for i := uintptr(0); i <= 63; i++ {
		if mask&(uint64(1)<<i) != 0 {
			continue
		}
		_, _, e := syscall.AllThreadsSyscall6(syscall.SYS_PRCTL, 24, i, 0, 0, 0, 0) // PR_CAPBSET_DROP
		if e == syscall.EINVAL {
			break
		}
		if e != 0 {
			return fmt.Errorf("NATIVE_DIRECT_CAP_DROP: %w", e)
		}
	}
	if _, _, e := syscall.AllThreadsSyscall6(syscall.SYS_PRCTL, 47, 4, 0, 0, 0, 0); e != 0 {
		return e
	} // clear ambient
	if err := syscall.Setgroups([]int{}); err != nil {
		return err
	}
	if err := syscall.Setgid(uid); err != nil {
		return err
	}
	if err := syscall.Setuid(uid); err != nil {
		return err
	}
	if uid == 0 {
		header := [2]uint32{0x20080522, 0}
		data := [6]uint32{uint32(mask), uint32(mask), 0, uint32(mask >> 32), uint32(mask >> 32), 0}
		if _, _, e := syscall.AllThreadsSyscall(syscall.SYS_CAPSET, uintptr(unsafe.Pointer(&header[0])), uintptr(unsafe.Pointer(&data[0])), 0); e != 0 {
			return e
		}
		runtime.KeepAlive(header)
		runtime.KeepAlive(data)
	}
	return nil
}

func directReadInit(f *os.File) (directInitSpec, error) {
	var s directInitSpec
	b, e := io.ReadAll(io.LimitReader(f, directInitLimit+1))
	if e != nil || len(b) > directInitLimit {
		return s, errors.New("NATIVE_DIRECT_INIT_BOUND")
	}
	if e = json.Unmarshal(b, &s); e != nil {
		return s, e
	}
	return s, s.validate()
}

// directInit is the trusted per-container PID 1. It never interprets app code
// or retains a manager filesystem directory descriptor after pivot_root.
func directInit(config, ready, gate, control, status, graphics *os.File) error {
	if os.Getpid() != 1 || os.Geteuid() != 0 {
		return errors.New("NATIVE_DIRECT_INIT_IDENTITY")
	}
	runtime.LockOSThread()
	spec, err := directReadInit(config)
	_ = config.Close()
	if err != nil {
		return err
	}
	self, err := os.Open("/proc/self/exe")
	if err != nil {
		return err
	}
	defer self.Close()
	if spec.Session != "" {
		if err = syscall.Sethostname([]byte("nelvi-" + spec.Session)); err != nil {
			return err
		}
	}
	var sysctlDir *os.File
	defer func() {
		if sysctlDir != nil {
			_ = sysctlDir.Close()
		}
	}()
	if err = directSetupRoot(spec, &sysctlDir); err != nil {
		return err
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	inputR, inputW, err := os.Pipe()
	if err != nil {
		return err
	}
	defer inputR.Close()
	defer inputW.Close()
	// The exact pre-pivot manager executable is passed by fd. No copy of an
	// app-controlled executable is used as the privileged bootstrap.
	cmd := exec.Command("/proc/self/fd/6", directExecArg)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C", "GOMAXPROCS=1"}
	cmd.ExtraFiles = []*os.File{inputR, ready, gate, self, control, status, sysctlDir, graphics}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = directUserAttrs(spec.Mapping)
	if err = cmd.Start(); err != nil {
		return fmt.Errorf("NATIVE_DIRECT_USER_CLONE: %w", err)
	}
	if err = sysctlDir.Close(); err != nil {
		return err
	}
	sysctlDir = nil
	_ = inputR.Close()
	_ = ready.Close()
	_ = gate.Close()
	_ = self.Close()
	_ = graphics.Close()
	_ = control.Close()
	if spec.PublicInternet || spec.GraphicsProtocol == "nelvi-ngs-v1" {
		_ = status.Close()
	}
	if _, err = inputW.Write(raw); err != nil {
		return err
	}
	if err = inputW.Close(); err != nil {
		return err
	}
	// The PID 1 supervisor is no longer privileged once its mapped child exists.
	if err = directDropIdentity(0); err != nil {
		return err
	}
	program, err := directCompileFilter(sessionSeccomp(false))
	if err != nil {
		return err
	}
	if err = directApplyFilter(program); err != nil {
		return err
	}
	_ = cmd.Wait()
	st, err := directCommandStatus(cmd)
	if err != nil {
		return err
	}
	if !spec.PublicInternet && spec.GraphicsProtocol == "" {
		if err = directReportExit(status, st); err != nil {
			return err
		}
	}
	if st.Signaled() {
		os.Exit(128 + int(st.Signal()))
	}
	os.Exit(st.ExitStatus())
	return nil
}

// directExec is the final mapped process in the already isolated PID/mount/
// network namespaces. No privileged mounts or setns occur in this stage.
func directExec(config, ready, gate, control, status, sysctlDir, graphics *os.File) error {
	if sysctlDir == nil {
		return errors.New("NATIVE_DIRECT_NETWORK_SYSCTL_HANDLE")
	}
	syscall.CloseOnExec(int(sysctlDir.Fd()))
	defer sysctlDir.Close()
	if os.Getpid() <= 1 || os.Getppid() != 1 || os.Geteuid() != 0 {
		return errors.New("NATIVE_DIRECT_EXEC_IDENTITY")
	}
	runtime.LockOSThread()
	_ = os.NewFile(6, "bootstrap-executable").Close()
	spec, err := directReadInit(config)
	_ = config.Close()
	if err != nil {
		return err
	}
	if spec.GraphicsProtocol == "" {
		_ = graphics.Close()
	} else {
		syscall.CloseOnExec(int(graphics.Fd()))
	}
	if !spec.PublicInternet && spec.GraphicsProtocol == "" {
		_ = control.Close()
		_ = status.Close()
	} else {
		syscall.CloseOnExec(int(control.Fd()))
		syscall.CloseOnExec(int(status.Fd()))
	}
	if err = normalizeDirectNetwork(sysctlDir, spec.Mapping); err != nil {
		return err
	}
	if err = sysctlDir.Close(); err != nil {
		return err
	}
	program, err := directCompileFilter(spec.Policy)
	if err != nil {
		return err
	}
	uid := directGuestUID
	var keep uint64
	if spec.Worker {
		uid = 0
		keep = apkWorkerCapabilityMask(spec.Args)
	}
	if err = directDropIdentity(uid, keep); err != nil {
		return err
	}
	if spec.PublicInternet || spec.GraphicsProtocol == "nelvi-ngs-v1" {
		if _, _, e := syscall.AllThreadsSyscall6(syscall.SYS_PRCTL, 4, 0, 0, 0, 0, 0); e != 0 {
			return e
		}
	}
	if err = directApplyFilter(program); err != nil {
		return fmt.Errorf("NATIVE_DIRECT_SECCOMP: %w", err)
	}
	if spec.Worker && keep == directAPKInstallCaps {
		syscall.Umask(0022)
	}
	if spec.Graphical {
		arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
		if len(spec.Args) < 3 || (spec.GraphicsProtocol == "" && (spec.Args[0] != "/bin/bash" || spec.Args[1] != "/opt/nelvi-graphics/start.sh")) || (spec.GraphicsProtocol == "nelvi-ngs-v1" && (spec.Args[0] != "/usr/bin/dbus-run-session" || spec.Args[1] != "--")) {
			return errors.New("NATIVE_DIRECT_GRAPHICS_PREFLIGHT")
		}
		if spec.GraphicsProtocol == "nelvi-ngs-v1" {
			if err = validateDirectNWCExecutable("/", arch); err != nil {
				return fmt.Errorf("NATIVE_DIRECT_NWC_ABI: %w", err)
			}
			if err = probeDirectNWCExecutable(); err != nil {
				return err
			}
		}
		if err = validateDirectSystemFiles("/", arch, spec.PublicInternet); err != nil {
			return fmt.Errorf("NATIVE_DIRECT_GRAPHICS_PREFLIGHT: %w", err)
		}
	}
	if _, err = ready.Write([]byte{1}); err != nil {
		return err
	}
	if err = ready.Close(); err != nil {
		return err
	}
	var b [1]byte
	if _, err = io.ReadFull(gate, b[:]); err != nil || b[0] != 1 {
		return errors.New("NATIVE_DIRECT_START_NOT_AUTHORIZED")
	}
	if err = gate.Close(); err != nil {
		return err
	}
	if spec.PublicInternet || spec.GraphicsProtocol == "nelvi-ngs-v1" {
		return directRunSupervised(spec, control, status, graphics)
	}
	if spec.Worker && keep == directAPKInstallCaps {
		if err = probeAPKInstallFileCapability(len(spec.Args) == len(apkOfflinePrefix("aarch64"))+2); err != nil {
			return err
		}
	}
	if err := syscall.Exec(spec.Args[0], spec.Args, spec.Env); err != nil {
		return fmt.Errorf("NATIVE_DIRECT_EXEC: %w", err)
	}
	return nil
}

// HandleDirectInit is used only by the existing Manager binary before its
// normal PID-1 service bootstrap. It exposes no network or application API.
func HandleDirectInit(args []string) bool {
	if len(args) != 2 || (args[1] != directInitArg && args[1] != directExecArg) {
		return false
	}
	config, ready, gate := os.NewFile(3, "init-config"), os.NewFile(4, "init-ready"), os.NewFile(5, "init-gate")
	var err error
	if args[1] == directInitArg {
		err = directInit(config, ready, gate, os.NewFile(6, "relay-control"), os.NewFile(7, "exit-status"), os.NewFile(8, "nwc-control"))
	} else {
		err = directExec(config, ready, gate, os.NewFile(7, "relay-control"), os.NewFile(8, "exit-status"), os.NewFile(9, "network-sysctl"), os.NewFile(10, "nwc-control"))
	}
	if err != nil {
		fallback := "NATIVE_DIRECT_INIT_BOOTSTRAP"
		if args[1] == directExecArg {
			fallback = "NATIVE_DIRECT_EXEC_BOOTSTRAP"
		}
		_ = reportDirectInitFailure(ready, fallback, err)
		fmt.Fprintln(os.Stderr, err)
		os.Exit(127)
	}
	return true
}
