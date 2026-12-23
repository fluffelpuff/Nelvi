package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// Interpret the small emitted classic-BPF subset without requiring privileges.
// This also verifies argument jump offsets and upper/lower 32-bit checks.
func filterResult(t *testing.T, program []syscall.SockFilter, arch, call uint32, args ...uint64) uint32 {
	t.Helper()
	var acc uint32
	data := map[uint32]uint32{0: call, 4: arch}
	for i, arg := range args {
		data[uint32(16+i*8)] = uint32(arg)
		data[uint32(20+i*8)] = uint32(arg >> 32)
	}
	for i := 0; i < len(program); i++ {
		p := program[i]
		switch p.Code {
		case directLD:
			acc = data[p.K]
		case directAND:
			acc &= p.K
		case directJEQ:
			if acc == p.K {
				i += int(p.Jt)
			} else {
				i += int(p.Jf)
			}
		case directRET:
			return p.K
		default:
			t.Fatalf("unexpected opcode %x", p.Code)
		}
	}
	t.Fatal("filter fell through")
	return 0
}
func TestDirectFilter(t *testing.T) {
	for _, policy := range [][]byte{sessionSeccomp(false), sessionSeccomp(true), sessionSeccomp(true, true), apkWorkerSeccomp()} {
		p, e := directCompileFilter(policy)
		if e != nil {
			t.Fatal(e)
		}
		for _, name := range []string{"read", "write", "execve", "exit_group", "newfstatat"} {
			nr, ok := directSyscalls[name]
			if !ok || filterResult(t, p, directAuditArch, nr) != directAllow {
				t.Fatalf("denied %s", name)
			}
		}
		wantStat := uint32(262)
		if runtime.GOARCH == "arm64" {
			wantStat = 79
		}
		if directSyscalls["newfstatat"] != wantStat {
			t.Fatal("wrong native file-stat syscall")
		}
		for _, name := range []string{"mount", "umount2", "pivot_root", "setns", "unshare", "bpf", "mknodat", "capset"} {
			if filterResult(t, p, directAuditArch, directSyscalls[name]) != directErrno|1 {
				t.Fatalf("allowed %s", name)
			}
		}
		if filterResult(t, p, directAuditArch, directSyscalls["clone"], uint64(syscall.CLONE_NEWUSER)) != directErrno|1 {
			t.Fatal("namespace clone allowed")
		}
		if filterResult(t, p, directAuditArch, directSyscalls["clone"], uint64(syscall.SIGCHLD)) != directAllow {
			t.Fatal("ordinary clone denied")
		}
		if filterResult(t, p, directAuditArch, directSyscalls["clone3"]) != directErrno|38 {
			t.Fatal("clone3 fallback wrong")
		}
		if filterResult(t, p, 0, directSyscalls["read"]) != directKill {
			t.Fatal("foreign ABI not blocked")
		}
		if filterResult(t, p, directAuditArch, directSyscalls["ioctl"], 0, 0x5413) != directAllow {
			t.Fatal("ordinary ioctl denied")
		}
		if filterResult(t, p, directAuditArch, directSyscalls["ioctl"], 0, 0x5412) != directErrno|1 {
			t.Fatal("TIOCSTI permitted")
		}
	}
}

func TestDirectProbeExitCodes(t *testing.T) {
	for code, want := range map[int]string{
		41: "UID", 42: "GID", 43: "PROC_FD", 44: "CONTROL_VISIBLE", 45: "GATEWAY_VISIBLE",
		46: "DOCKER_SOCKET_VISIBLE", 47: "CGROUP_VISIBLE", 48: "BOOTSTRAP_FD_VISIBLE",
		49: "DEV_NULL", 50: "TMP_WRITE", 51: "TMP_READ", 55: "SYS_MASK_UNVERIFIED", 56: "SYS_MASK_UNVERIFIED", 127: "EXIT_127", 1: "EXIT_1", 0: "STATUS_UNVERIFIED",
	} {
		if got := directProbeExitCode(syscall.WaitStatus(code<<8), nil); got != "NATIVE_DIRECT_PROBE_"+want {
			t.Fatalf("exit %d: %s", code, got)
		}
	}
	if got := directProbeExitCode(syscall.WaitStatus(syscall.SIGKILL), nil); got != "NATIVE_DIRECT_PROBE_SIGNAL_9" {
		t.Fatal(got)
	}
	if got := directProbeExitCode(syscall.WaitStatus(49<<8), errors.New("unverified")); got != "NATIVE_DIRECT_PROBE_STATUS_UNVERIFIED" {
		t.Fatal(got)
	}
}
func TestDirectLimitSettings(t *testing.T) {
	l := Limits{Memory: 128 << 20, CPUQuota: 50000, CPUPeriod: 100000, Tasks: 64, ReadBPS: 1024, WriteBPS: 2048}
	m, e := directLimitSettings(l, "254:0")
	if e != nil {
		t.Fatal(e)
	}
	for k, w := range map[string]string{"memory.max": "134217728", "memory.swap.max": "0", "cpu.max": "50000 100000", "pids.max": "64", "io.max": "254:0 rbps=1024 wbps=2048"} {
		if m[k] != w {
			t.Fatalf("%s: %s", k, m[k])
		}
	}
	if _, e = directLimitSettings(l, "invalid"); e == nil {
		t.Fatal("invalid device accepted")
	}
	if _, e = directLimitSettings(Limits{Memory: -1}, "254:0"); e == nil {
		t.Fatal("invalid limits accepted")
	}
	if _, e = directChildAttrs(Mapping{Base: 65536}, nil); e == nil {
		t.Fatal("missing cgroup accepted")
	}
}

// Real namespace/rootfs/credential/seccomp execution, deliberately not a
// production cgroup test: the latter requires writable delegated cgroup v2.
// Opt in only on a disposable Linux environment as root.
func TestDirectKernelChild(t *testing.T) {
	if os.Getenv("NELVI_DIRECT_KERNEL_TEST") != "1" {
		t.Skip("requires disposable Linux with user namespaces")
	}
	if os.Geteuid() != 0 {
		t.Fatal("root required")
	}
	dir, e := os.MkdirTemp("/tmp", "nelvi-direct-test-")
	if e != nil {
		t.Fatal(e)
	}
	defer os.RemoveAll(dir)
	if e = os.Chmod(dir, 0711); e != nil {
		t.Fatal(e)
	}
	root := filepath.Join(dir, "root")
	for _, p := range []string{root, filepath.Join(root, "dev"), filepath.Join(root, "proc"), filepath.Join(root, "sys"), filepath.Join(root, "tmp"), filepath.Join(root, "bin")} {
		if e = os.Mkdir(p, 0755); e != nil {
			t.Fatal(e)
		}
	}
	manager := filepath.Join(dir, "manager")
	fixture := filepath.Join(dir, "fixture.go")
	build := func(target string, args ...string) {
		t.Helper()
		c := exec.Command("go", append([]string{"build", "-o", target}, args...)...)
		c.Env = append(os.Environ(), "CGO_ENABLED=0")
		if raw, e := c.CombinedOutput(); e != nil {
			t.Fatalf("build: %v %s", e, raw)
		}
	}
	build(manager, "../manager")
	source := `package main
import("fmt";"os";"syscall")
func main(){
 if os.Getpid()<=1||os.Getppid()!=1||os.Getuid()!=65532||os.Getgid()!=65532{panic("identity")}
 if _,e:=os.Stat("/manager-only-marker");!os.IsNotExist(e){panic("root escape")}
 if e:=syscall.Unshare(syscall.CLONE_NEWNS);e!=syscall.EPERM{panic(fmt.Sprint("unshare: ",e))}
 if e:=os.WriteFile("/tmp/user-data",[]byte("test"),0600);e!=nil{panic(e)}
 f,e:=os.Open("/dev/null");if e!=nil{panic(e)};f.Close()
 fmt.Println("NELVI_DIRECT_GUEST_PASS")
}`
	if e = os.WriteFile(fixture, []byte(source), 0600); e != nil {
		t.Fatal(e)
	}
	build(filepath.Join(root, "bin", "fixture"), fixture)
	out, e := os.Create(filepath.Join(dir, "output"))
	if e != nil {
		t.Fatal(e)
	}
	defer out.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	spec := directInitSpec{Root: root, Mapping: Mapping{Base: 65536}, Args: []string{"/bin/fixture"}, Env: []string{"PATH=/bin", "HOME=/tmp"}, Policy: sessionSeccomp(false)}
	p, e := launchDirectInit(ctx, manager, spec, directNamespaceAttrs(), out)
	if e != nil {
		raw, _ := os.ReadFile(out.Name())
		t.Fatalf("create: %v\n%s", e, raw)
	}
	defer p.killAndWait(ctx)
	if e = verifyDirectCredentials(p.guestPID, spec.Mapping.Base+directGuestUID); e != nil {
		t.Fatal(e)
	}
	for _, ns := range sessionNamespaces {
		a, e := os.Readlink(fmt.Sprintf("/proc/%d/ns/%s", p.guestPID, ns))
		if e != nil {
			t.Fatal(e)
		}
		b, e := os.Readlink("/proc/self/ns/" + ns)
		if e != nil || a == b {
			t.Fatalf("shared %s", ns)
		}
	}
	if e = p.start(ctx); e != nil {
		t.Fatal(e)
	}
	if e = p.wait(ctx); e != nil {
		raw, _ := os.ReadFile(out.Name())
		t.Fatalf("wait: %v\n%s", e, raw)
	}
	raw, e := os.ReadFile(out.Name())
	if e != nil || !strings.Contains(string(raw), "NELVI_DIRECT_GUEST_PASS") {
		t.Fatalf("missing fixture output: %s", raw)
	}
	if _, e = os.Stat(filepath.Join(root, "tmp", "user-data")); !os.IsNotExist(e) {
		t.Fatal("guest temporary data escaped mount")
	}
}

func TestDirectFilterKernel(t *testing.T) {
	if os.Getenv("NELVI_DIRECT_FILTER_CHILD") == "1" {
		// Use a deliberately distinct errno for a harmless call to distinguish the
		// new filter from any inherited container filter.
		raw := seccompProfile(allow(commonSyscalls+" "+fileSyscalls+" "+processSyscalls), fields{"names": []string{"socket"}, "action": "SCMP_ACT_ERRNO", "errnoRet": 13})
		p, e := directCompileFilter(raw)
		if e != nil {
			fmt.Fprintln(os.Stderr, e)
			os.Exit(1)
		}
		if e = directApplyFilter(p); e != nil {
			if e == syscall.ENOTSUP {
				fmt.Println("NELVI_DIRECT_FILTER_STATIC_REQUIRED")
				os.Exit(77)
			}
			fmt.Fprintln(os.Stderr, e)
			os.Exit(2)
		}
		if info, e := os.Stat("/dev/null"); e != nil || info.Mode()&os.ModeCharDevice == 0 {
			fmt.Fprintf(os.Stderr, "stat device: %v\n", e)
			os.Exit(4)
		}
		fd, e := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
		if e != syscall.EACCES {
			if e == nil {
				syscall.Close(fd)
			}
			fmt.Fprintf(os.Stderr, "socket result %v\n", e)
			os.Exit(3)
		}
		fmt.Println("NELVI_DIRECT_FILTER_KERNEL_PASS")
		os.Exit(0)
	}
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	cmd := exec.Command(exe, "-test.run=^TestDirectFilterKernel$")
	cmd.Env = append(os.Environ(), "NELVI_DIRECT_FILTER_CHILD=1")
	raw, e := cmd.CombinedOutput()
	if strings.Contains(string(raw), "NELVI_DIRECT_FILTER_STATIC_REQUIRED") {
		t.Skip("kernel filter test requires CGO_ENABLED=0, as used by the runtime build")
	}
	if e != nil || !strings.Contains(string(raw), "NELVI_DIRECT_FILTER_KERNEL_PASS") {
		t.Fatalf("kernel filter: %v\n%s", e, raw)
	}
}

func TestDirectCredentialEvidence(t *testing.T) {
	const uid = uint32(131068)
	raw := "Uid:\t131068\t131068\t131068\t131068\nGid:\t131068\t131068\t131068\t131068\nGroups:\t\nCapInh:\t0000000000000000\nCapPrm:\t0000000000000000\nCapEff:\t0000000000000000\nCapBnd:\t0000000000000000\nCapAmb:\t0000000000000000\nNoNewPrivs:\t1\nSeccomp:\t2\n"
	if err := checkDirectCredentials(raw, uid); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		strings.Replace(raw, "Uid:\t131068", "Uid:\t0", 1),
		strings.Replace(raw, "Gid:\t131068", "Gid:\t0", 1),
		strings.Replace(raw, "Groups:\t\n", "", 1),
		strings.Replace(raw, "Groups:\t\n", "Groups:\t0\n", 1),
		strings.Replace(raw, "CapBnd:\t0000000000000000", "CapBnd:\t0000000000000001", 1),
		strings.Replace(raw, "NoNewPrivs:\t1", "NoNewPrivs:\t0", 1),
		raw + "Uid:\t131068\n",
	} {
		if err := checkDirectCredentials(bad, uid); err == nil {
			t.Fatalf("invalid credential evidence accepted: %q", bad)
		}
	}
}

func TestDirectInitRejectsUnimplementedPolicy(t *testing.T) {
	s := directInitSpec{Root: "/tmp/probe-root", Mapping: Mapping{Base: 65536}, Args: []string{"/bin/true"}, Policy: sessionSeccomp(false)}
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	for _, policy := range [][]byte{sessionSeccomp(true), sessionSeccomp(true, true), apkWorkerSeccomp()} {
		s.Policy = policy
		if err := s.validate(); err == nil {
			t.Fatal("unimplemented role accepted")
		}
	}
}

func TestDirectProductionRoleContract(t *testing.T) {
	r, p, w := workerFixture(t)
	spec := directInitSpec{Root: apkWorkerRoot, Session: r.Session, Mapping: r.Mapping, Args: []string{"/sbin/apk", "--version"}, Policy: apkWorkerSeccomp(), Worker: true}
	if err := spec.validate(); err != nil {
		t.Fatal(err)
	}
	mounts, err := spec.mounts()
	if err != nil || len(mounts) != 3 || mounts[0].source != filepath.Join(p.directory, "input") || mounts[1].source != w.target || mounts[1].readonly || !mounts[2].readonly {
		t.Fatal(mounts, err)
	}
	for _, change := range []func(*directInitSpec){func(s *directInitSpec) { s.Graphical = true }, func(s *directInitSpec) { s.Root = "/tmp/foreign" }, func(s *directInitSpec) { s.Policy = sessionSeccomp(false) }, func(s *directInitSpec) { s.Session = "../../other" }} {
		bad := spec
		change(&bad)
		if bad.validate() == nil {
			t.Fatal("foreign worker role accepted")
		}
	}
	guest := directInitSpec{Root: filepath.Join(managedRoot, "sessions", r.Session, "rootfs"), Session: r.Session, Mapping: r.Mapping, Args: []string{"/bin/bash"}, Graphical: true, PublicInternet: true, Policy: sessionSeccomp(true, true)}
	if err := guest.validate(); err != nil {
		t.Fatal(err)
	}
	guest.Root = "/tmp/foreign"
	if guest.validate() == nil {
		t.Fatal("foreign guest root accepted")
	}
}
func TestDirectMountTargetRejectsSymlink(t *testing.T) {
	root := t.TempDir()
	foreign := t.TempDir()
	if err := os.Symlink(foreign, filepath.Join(root, "etc")); err != nil {
		t.Fatal(err)
	}
	if directEnsureTarget(root, "/etc/resolv.conf", false) == nil {
		t.Fatal("symlink traversal accepted")
	}
	if _, err := os.Stat(filepath.Join(foreign, "resolv.conf")); !os.IsNotExist(err) {
		t.Fatal("foreign path modified")
	}
	if err := directEnsureTarget(root, "/opt/graphics", true); err != nil {
		t.Fatal(err)
	}
}
func TestDirectDevicePolicy(t *testing.T) {
	p := directDeviceProgram()
	run := func(access, major, minor uint32) int32 {
		var regs [16]int32
		for i := 0; i < len(p); i++ {
			ins := p[i]
			r := ins.Reg & 15
			switch ins.Code {
			case 0x61:
				regs[r] = int32(map[int16]uint32{0: access, 4: major, 8: minor}[ins.Off])
			case 0x57:
				regs[r] &= ins.Imm
			case 0x55:
				if regs[r] != ins.Imm {
					i += int(ins.Off)
				}
			case 0x15:
				if regs[r] == ins.Imm {
					i += int(ins.Off)
				}
			case 0xb7:
				regs[r] = ins.Imm
			case 0x95:
				return regs[0]
			default:
				t.Fatalf("unknown instruction %x", ins.Code)
			}
		}
		t.Fatal("fell through")
		return -1
	}
	for _, c := range []struct {
		access, major, minor uint32
		want                 int32
	}{{0x20002, 1, 3, 1}, {0x40002, 1, 9, 1}, {0x60002, 5, 0, 1}, {0x10002, 1, 3, 0}, {0x20001, 1, 3, 0}, {0x20002, 8, 0, 0}, {0x20002, 1, 4, 0}, {0x80002, 1, 3, 0}} {
		if got := run(c.access, c.major, c.minor); got != c.want {
			t.Fatal(c, got)
		}
	}
}

// Exercise the real mount target helper with the manager's restrictive umask,
// including a file mount, existing private dirs and symlink rejection.
func TestDirectMountTargetsWithManagerUmask(t *testing.T) {
	root := t.TempDir()
	old := syscall.Umask(0077)
	defer syscall.Umask(old)
	for _, dest := range []struct {
		path string
		dir  bool
	}{
		{"/opt/nelvi-graphics", true}, {"/etc/resolv.conf", false}, {"/home/nelvi", true},
	} {
		if err := directEnsureTarget(root, dest.path, dest.dir); err != nil {
			t.Fatal(err)
		}
	}
	for name, mode := range map[string]os.FileMode{
		"opt": 0755, "opt/nelvi-graphics": 0755, "etc": 0755, "etc/resolv.conf": 0644, "home": 0755, "home/nelvi": 0755,
	} {
		st, e := os.Lstat(filepath.Join(root, name))
		if e != nil || st.Mode().Perm() != mode {
			t.Fatalf("%s: %v, %v; want %04o", name, st, e, mode)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "private"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := directEnsureTarget(root, "/private/placeholder", true); err != nil {
		t.Fatal(err)
	}
	if st, e := os.Stat(filepath.Join(root, "private")); e != nil || st.Mode().Perm() != 0700 {
		t.Fatal("existing private directory changed", st, e)
	}
	if err := os.Symlink(filepath.Join(root, "private"), filepath.Join(root, "bad")); err != nil {
		t.Fatal(err)
	}
	if directEnsureTarget(root, "/bad/escape", true) == nil {
		t.Fatal("symlink traversal accepted")
	}
	if _, e := os.Stat(filepath.Join(root, "private/escape")); !os.IsNotExist(e) {
		t.Fatal("created through symlink", e)
	}
	if err := os.Mkdir(filepath.Join(root, "manager-private"), 0755); err != nil {
		t.Fatal(err)
	}
	if st, e := os.Stat(filepath.Join(root, "manager-private")); e != nil || st.Mode().Perm() != 0700 {
		t.Fatal("manager umask changed", st, e)
	}
}

func TestDirectSystemFilesActualIdentity(t *testing.T) {
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	if root := os.Getenv("NELVI_TEST_DIRECT_SYSTEM_ROOT"); root != "" {
		if os.Geteuid() != directGuestUID || os.Getegid() != directGuestUID {
			t.Fatal("incorrect guest identity")
		}
		if err := validateDirectSystemFiles(root, arch, os.Getenv("NELVI_TEST_DIRECT_SYSTEM_INET") == "1"); err != nil {
			t.Fatal(err)
		}
		return
	}
	if os.Geteuid() != 0 {
		t.Skip("actual UID test requires root to launch the unprivileged subprocess")
	}
	root, e := os.MkdirTemp("", "nelvi-guest-mounts-")
	if e != nil {
		t.Fatal(e)
	}
	defer os.RemoveAll(root)
	if e = os.Chmod(root, 0755); e != nil {
		t.Fatal(e)
	}
	old := syscall.Umask(0077)
	defer syscall.Umask(old)
	if e = directEnsureTarget(root, "/opt/nelvi-graphics", true); e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"start.sh", "sway.conf", "wayvnc.conf"} {
		raw, e := os.ReadFile(filepath.Join("..", "graphics", name))
		if e != nil {
			t.Fatal(e)
		}
		p := filepath.Join(root, "opt/nelvi-graphics", name)
		if e = os.WriteFile(p, raw, 0600); e != nil {
			t.Fatal(e)
		}
		if e = os.Chmod(p, 0444); e != nil {
			t.Fatal(e)
		}
	}
	if e = os.Chmod(filepath.Join(root, "opt/nelvi-graphics"), 0555); e != nil {
		t.Fatal(e)
	}
	if e = directEnsureTarget(root, "/etc/resolv.conf", false); e != nil {
		t.Fatal(e)
	}
	resolv := filepath.Join(root, "etc/resolv.conf")
	if e = os.WriteFile(resolv, []byte("nameserver 127.0.0.1\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.Chmod(resolv, 0444); e != nil {
		t.Fatal(e)
	}
	relay := filepath.Join(root, "opt/nelvi-native-relay")
	if e = os.WriteFile(relay, testStaticRelay(arch), 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.Chmod(relay, 0555); e != nil {
		t.Fatal(e)
	}
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	raw, e := os.ReadFile(exe)
	if e != nil {
		t.Fatal(e)
	}
	dst := filepath.Join(root, "test-bin")
	if e = os.WriteFile(dst, raw, 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.Chmod(dst, 0755); e != nil {
		t.Fatal(e)
	}
	run := func(inet bool) ([]byte, error) {
		cmd := exec.Command(dst, "-test.run=^TestDirectSystemFilesActualIdentity$")
		cmd.Env = append(os.Environ(), "NELVI_TEST_DIRECT_SYSTEM_ROOT="+root, fmt.Sprintf("NELVI_TEST_DIRECT_SYSTEM_INET=%d", map[bool]int{true: 1, false: 0}[inet]))
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: directGuestUID, Gid: directGuestUID, Groups: []uint32{}}}
		return cmd.CombinedOutput()
	}
	for _, inet := range []bool{false, true} {
		if raw, e := run(inet); e != nil {
			t.Fatalf("actual guest access (inet=%t): %v: %s", inet, e, raw)
		}
	}
	for _, tc := range []struct {
		path      string
		bad, good os.FileMode
		inet      bool
		want      string
	}{
		{"opt", 0700, 0755, false, "start.sh"},
		{"opt/nelvi-graphics", 0500, 0555, false, "start.sh"},
		{"opt/nelvi-graphics/start.sh", 0400, 0444, false, "start.sh"},
		{"opt/nelvi-graphics/sway.conf", 0400, 0444, false, "sway.conf"},
		{"opt/nelvi-graphics/wayvnc.conf", 0644, 0444, false, "wayvnc.conf"},
		{"etc/resolv.conf", 0400, 0444, true, "resolv.conf"},
		{"opt/nelvi-native-relay", 0444, 0555, true, "nelvi-native-relay"},
	} {
		p := filepath.Join(root, tc.path)
		if e = os.Chmod(p, tc.bad); e != nil {
			t.Fatal(e)
		}
		if raw, e := run(tc.inet); e == nil || !strings.Contains(string(raw), tc.want) {
			t.Fatalf("accepted %s mode %04o: %v: %s", tc.path, tc.bad, e, raw)
		}
		if e = os.Chmod(p, tc.good); e != nil {
			t.Fatal(e)
		}
	}
	if e = os.Remove(resolv); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink("../opt/nelvi-graphics/sway.conf", resolv); e != nil {
		t.Fatal(e)
	}
	if raw, e := run(true); e == nil || !strings.Contains(string(raw), "resolv.conf") {
		t.Fatalf("accepted symlink system file: %v: %s", e, raw)
	}
	if raw, e := run(false); e != nil {
		t.Fatalf("offline graphics should not require Internet assets: %v: %s", e, raw)
	}
}

func TestNativeAppContainerUnlimitedKernelSettings(t *testing.T) {
	l := Limits{Memory: 1024 << 20, CPUQuota: 100000, CPUPeriod: 100000, Tasks: 256, ReadBPS: 1024, WriteBPS: 2048}.appLimits()
	got, err := directLimitSettings(l, "254:0")
	if err != nil || got["memory.max"] != "max" || got["memory.swap.max"] != "max" || got["cpu.max"] != "max 100000" || got["pids.max"] != "256" || got["io.max"] != "254:0 rbps=1024 wbps=2048" {
		t.Fatalf("%v %v", got, err)
	}
	got, err = directLimitSettings(Limits{}, "254:0")
	if err != nil || got["pids.max"] != "max" || got["io.max"] != "254:0 rbps=max wbps=max" {
		t.Fatalf("%v %v", got, err)
	}
}

func TestNativeAppNestedSeccomp(t *testing.T) {
	for _, policy := range [][]byte{sessionSeccomp(false), sessionSeccomp(true), sessionSeccomp(true, true)} {
		p, err := directCompileFilter(policy)
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			op, flags uint64
			want      uint32
		}{
			{1, 0, directAllow}, {1, 1, directAllow}, {1, 5, directErrno | 22}, {1, 4, directErrno | 1}, {1, 8, directErrno | 1}, {1, 9, directErrno | 1}, {1, 13, directErrno | 1}, {1, 0x100000005, directErrno | 1}, {2, 0, directAllow},
		} {
			if got := filterResult(t, p, directAuditArch, directSyscalls["seccomp"], tc.op, tc.flags); got != tc.want {
				t.Fatalf("seccomp(%d,%#x): %#x want %#x", tc.op, tc.flags, got, tc.want)
			}
		}
	}
}

// Exercise Firefox's optional-flag retry on Linux and verify the inherited
// denial survives installation of an additional filter.
func TestNativeAppNestedSeccompKernel(t *testing.T) {
	if os.Getenv("NELVI_NESTED_FILTER_CHILD") == "1" {
		p, err := directCompileFilter(sessionSeccomp(true, true))
		if err != nil {
			t.Fatal(err)
		}
		if err = directApplyFilter(p); err == syscall.ENOTSUP {
			os.Exit(77)
		} else if err != nil {
			t.Fatal(err)
		}
		program := []syscall.SockFilter{{Code: directRET, K: directAllow}}
		f := syscall.SockFprog{Len: uint16(len(program)), Filter: &program[0]}
		nr := uintptr(directSyscalls["seccomp"])
		if _, _, errno := syscall.RawSyscall(nr, 1, 5, uintptr(unsafe.Pointer(&f))); errno != syscall.EINVAL {
			t.Fatalf("optional flags: %v", errno)
		}
		if ret, _, errno := syscall.RawSyscall(nr, 1, 1, uintptr(unsafe.Pointer(&f))); errno != 0 || ret != 0 {
			t.Fatalf("nested TSYNC: %d %v", ret, errno)
		}
		runtime.KeepAlive(program)
		if _, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW, 0); err != syscall.EPERM {
			t.Fatalf("outer network denial not retained: %v", err)
		}
		fmt.Println("NELVI_NESTED_FILTER_PASS")
		os.Exit(0)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestNativeAppNestedSeccompKernel$")
	cmd.Env = append(os.Environ(), "NELVI_NESTED_FILTER_CHILD=1")
	raw, err := cmd.CombinedOutput()
	if e, ok := err.(*exec.ExitError); ok && e.ExitCode() == 77 {
		t.Skip("requires CGO_ENABLED=0")
	}
	if err != nil || !strings.Contains(string(raw), "NELVI_NESTED_FILTER_PASS") {
		t.Fatalf("nested kernel filter: %v\n%s", err, raw)
	}
}

func TestNWCReleaseELFImports(t *testing.T) {
	for _, arch := range []string{"x86_64", "aarch64"} {
		good := []string{"libxkbcommon.so.0", "libc.musl-" + arch + ".so.1"}
		if err := validateNWCImports(arch, good); err != nil {
			t.Fatal(arch, err)
		}
		for _, bad := range [][]string{nil, good[:1], append(append([]string(nil), good...), "libvpx.so.11"), append(append([]string(nil), good...), "libopus.so.0"), append(append([]string(nil), good...), "libgcc_s.so.1"), append(append([]string(nil), good...), good[0]), {"libxkbcommon.so.0", "libc.so.6"}} {
			if validateNWCImports(arch, bad) == nil {
				t.Fatal("unexpected import admitted", arch, bad)
			}
		}
	}
	if validateNWCImports("unknown", nil) == nil {
		t.Fatal("unknown arch accepted")
	}
}
func TestNWCLoaderFailureUsesBoundedReadinessDiagnostic(t *testing.T) {
	for _, code := range []string{"NATIVE_DIRECT_NWC_ABI", "NATIVE_DIRECT_NWC_LOADER", "NATIVE_DIRECT_NWC_CONTROL"} {
		var b strings.Builder
		if err := reportDirectInitFailure(&b, "NATIVE_DIRECT_EXEC_BOOTSTRAP", fmt.Errorf("%s: %w", code, syscall.ENOENT)); err != nil {
			t.Fatal(err)
		}
		err := readDirectInitReady(strings.NewReader(b.String()))
		if err == nil || !strings.Contains(strings.Join(sessionStartDiagnosticCodes(err), ","), code) || !errors.Is(err, syscall.ENOENT) {
			t.Fatal(code, err, sessionStartDiagnosticCodes(err))
		}
	}
}
