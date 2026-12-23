// Package sandbox is the local, trusted P3 OCI construction layer. It does not
// admit applications, accept manifests, or expose a transport. P4 must supply
// verified immutable revisions; P5 owns session admission and recovery.
package sandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"nelvi.host/internal/services/native-runtime/common"
	"path"
	"regexp"
	"strings"
)

const mappingSize = uint64(65536)
const managedRoot = "/var/lib/nelvi/native"

var sessionID = regexp.MustCompile(`^session-[a-f0-9]{24}$`)
var appID = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[._-][a-z0-9]+)*$`)
var digest = regexp.MustCompile(`^[a-f0-9]{64}$`)
var deviceID = regexp.MustCompile(`^[1-9][0-9]*:[0-9]+$`)

// Limits are supplied by the trusted manager, never by an application manifest.
// There are deliberately no product defaults.
type Limits struct{ Memory, CPUQuota, CPUPeriod, Tasks, ReadBPS, WriteBPS int64 }
type Mapping struct{ Base uint32 }
type Request struct {
	Session, App, Revision string
	Mapping                Mapping
	Limits                 Limits
	Args                   []string
	Graphical              bool
	GraphicsProtocol       string
	PersistentProfile      bool
	PublicInternet         bool
	Provider               *ProviderIdentity
	// Seccomp is a manager-selected release policy, not an application input.
	Seccomp json.RawMessage
}

func (m Mapping) valid() bool { return m.Base >= 65536 && uint64(m.Base)+mappingSize <= 1<<32-1 }
func (m Mapping) Overlaps(other Mapping) bool {
	return uint64(m.Base) < uint64(other.Base)+mappingSize && uint64(other.Base) < uint64(m.Base)+mappingSize
}

// checkMapping compares the proposed allocation with the authoritative set
// provided by the manager under its allocation lock. It is not an allocator.
func checkMapping(m Mapping, reserved []Mapping) error {
	if !m.valid() {
		return errors.New("P3_INVALID_MAPPING")
	}
	for _, other := range reserved {
		if !other.valid() || m.Overlaps(other) {
			return errors.New("P3_MAPPING_CONFLICT")
		}
	}
	return nil
}
func (l Limits) valid() bool {
	return l.Memory >= 0 && l.CPUQuota >= 0 && (l.CPUQuota == 0 && l.CPUPeriod == 0 || l.CPUPeriod >= 1000 && l.CPUPeriod <= 1000000) && l.Tasks >= 0 && l.ReadBPS >= 0 && l.WriteBPS >= 0
}
func (l Limits) workerValid() bool {
	return l.valid() && l.Memory > 0 && l.CPUQuota > 0 && l.Tasks > 0 && l.ReadBPS > 0 && l.WriteBPS > 0
}

// Discard caller CPU and memory hints; the trusted manager selects the allocation.
func (l Limits) appLimits() Limits {
	l.Memory, l.CPUQuota, l.CPUPeriod = 0, 0, 0
	return l
}

func (r Request) validate() error {
	if r.GraphicsProtocol != "" && (r.GraphicsProtocol != "nelvi-ngs-v1" || !r.Graphical || r.Provider == nil) {
		return errors.New("NWC_GRAPHICS_PROTOCOL")
	}
	if !sessionID.MatchString(r.Session) || !appID.MatchString(r.App) || !digest.MatchString(r.Revision) || !r.Mapping.valid() || !r.Limits.valid() {
		return errors.New("P3_INVALID_SESSION_SPEC")
	}
	if r.PublicInternet && (!r.Graphical || r.Provider == nil) {
		return errors.New("P6_GATEWAY_BINDING_INVALID")
	}
	if r.PersistentProfile && r.Provider == nil {
		return errors.New("P8_PROFILE_BINDING_INVALID")
	}
	if len(r.Args) == 0 || !strings.HasPrefix(r.Args[0], "/") || path.Clean(r.Args[0]) != r.Args[0] {
		return errors.New("P3_INVALID_EXECUTABLE")
	}
	for _, a := range r.Args {
		if strings.ContainsRune(a, 0) {
			return errors.New("P3_INVALID_ARGUMENT")
		}
	}
	// Only the manager-owned release policy is accepted.
	if string(r.Seccomp) != string(sessionSeccomp(r.Graphical, r.PublicInternet)) {
		return errors.New("P3_MANAGER_SECCOMP_REQUIRED")
	}
	return nil
}

type fields = map[string]any

func mount(dest, typ, source string, options ...string) fields {
	return fields{"destination": dest, "type": typ, "source": source, "options": options}
}

// config builds an OCI bundle exclusively from manager-owned inputs. There is
// no API for caller-selected mounts, namespace paths, hooks or capabilities.
func config(r Request, backing string) ([]byte, error) {
	if err := r.validate(); err != nil {
		return nil, err
	}
	if !deviceID.MatchString(backing) {
		return nil, errors.New("P3_INVALID_BACKING_DEVICE")
	}
	var major, minor int64
	if _, err := fmt.Sscanf(backing, "%d:%d", &major, &minor); err != nil {
		return nil, err
	}
	ns := []fields{}
	for _, n := range []string{"pid", "network", "ipc", "uts", "mount", "user", "cgroup"} {
		ns = append(ns, fields{"type": n})
	}
	mapping := []fields{{"containerID": 0, "hostID": r.Mapping.Base, "size": mappingSize}}
	caps := fields{}
	for _, n := range []string{"bounding", "effective", "inheritable", "permitted", "ambient"} {
		caps[n] = []string{}
	}
	// Only the standard minimal character devices needed by runc/guest are
	// allowed. No application-selected device or mknod permission is granted.
	devices := []fields{{"allow": false, "access": "rwm"}}
	for _, d := range [][2]int{{1, 3}, {1, 5}, {1, 7}, {1, 8}, {1, 9}, {5, 0}, {5, 1}, {5, 2}} {
		devices = append(devices, fields{"allow": true, "type": "c", "major": d[0], "minor": d[1], "access": "rw"})
	}
	rate := func(n int64) []fields { return []fields{{"major": major, "minor": minor, "rate": n}} }
	resources := fields{"devices": devices}
	if r.Limits.Memory > 0 {
		resources["memory"] = fields{"limit": r.Limits.Memory, "swap": r.Limits.Memory}
	}
	if r.Limits.CPUQuota > 0 {
		resources["cpu"] = fields{"quota": r.Limits.CPUQuota, "period": r.Limits.CPUPeriod}
	}
	if r.Limits.Tasks > 0 {
		resources["pids"] = fields{"limit": r.Limits.Tasks}
	}
	io := fields{}
	if r.Limits.ReadBPS > 0 {
		io["throttleReadBpsDevice"] = rate(r.Limits.ReadBPS)
	}
	if r.Limits.WriteBPS > 0 {
		io["throttleWriteBpsDevice"] = rate(r.Limits.WriteBPS)
	}
	if len(io) > 0 {
		resources["blockIO"] = io
	}
	args := r.Args
	home := nativeAppHome(r)
	mounts := []fields{mount("/dev", "tmpfs", "tmpfs", "nosuid", "strictatime", "mode=755", "size=65536k"), mount("/proc", "proc", "proc", "nosuid", "noexec", "nodev"), mount("/sys", "sysfs", "sysfs", "ro", "nosuid", "noexec", "nodev"), mount("/tmp", "tmpfs", "tmpfs", "nosuid", "nodev", "noexec", "mode=1777", "size=16m")}
	if r.PersistentProfile {
		// The source is derived solely from the canonical provider identity.
		mounts = append(mounts, mount("/home/nelvi", "bind", profileMountPath(r.Provider), "bind", "rw", "nosuid", "nodev", "noexec"))
	}
	if r.Graphical {
		args = append([]string{"/bin/bash", "/opt/nelvi-graphics/start.sh"}, r.Args...)
		if r.GraphicsProtocol == "nelvi-ngs-v1" {
			args = append([]string{"/usr/bin/dbus-run-session", "--"}, r.Args...)
		}
		mounts = append(mounts, mount("/opt/nelvi-graphics", "bind", "/opt/nelvi-graphics", "bind", "ro", "nosuid", "nodev", "noexec"))
		// Only this session's mapped socket directory is writable. Never mount
		// the shared manager directory or a physical-host path into a guest.
		mounts = append(mounts, mount("/tmp/nelvi-wayland", "bind", path.Join(managedRoot, "sessions", r.Session, "graphics"), "bind", "rw", "nosuid", "nodev", "noexec"))
		if r.GraphicsProtocol == "nelvi-ngs-v1" {
			mounts = append(mounts, mount("/opt/nelvi-nwc", "bind", "/usr/local/bin/nelvi-nwc", "bind", "ro", "nosuid", "nodev"))
		}
	}
	env := []string{"PATH=/bin:/usr/bin", "HOME=" + home}
	if r.GraphicsProtocol == "nelvi-ngs-v1" {
		env = append(env, "XDG_RUNTIME_DIR=/tmp/nelvi-wayland", "WAYLAND_DISPLAY=wayland-0", "GDK_BACKEND=wayland", "MOZ_ENABLE_WAYLAND=1")
		if len(r.Args) > 0 && r.Args[0] == "/usr/bin/firefox" {
			// GTK can draw a fallback system titlebar inside a Wayland surface.
			// Firefox client mode uses its empty GTK header with tabs in titlebar.
			env = append(env, "GTK_CSD=1", "MOZ_GTK_TITLEBAR_DECORATION=client", "GTK_THEME=NelviNative")
		}
	}
	if r.PublicInternet {
		mounts = append(mounts, mount("/opt/nelvi-native-relay", "bind", "/usr/local/bin/nelvi-native-relay", "bind", "ro", "nosuid", "nodev"))
		mounts = append(mounts, mount("/etc/resolv.conf", "bind", "/opt/nelvi-resolv.conf", "bind", "ro", "nosuid", "nodev", "noexec"))
	}
	return json.MarshalIndent(fields{
		"ociVersion": "1.0.2", "hostname": "nelvi-" + r.Session, "root": fields{"path": "rootfs", "readonly": false},
		"process": fields{"terminal": false, "user": fields{"uid": 65532, "gid": 65532}, "args": args, "env": env, "cwd": "/", "noNewPrivileges": true, "capabilities": caps},
		"mounts":  mounts,
		"linux":   fields{"uidMappings": mapping, "gidMappings": mapping, "namespaces": ns, "rootfsPropagation": "private", "cgroupsPath": "/nelvi-native-apps/" + r.Session, "maskedPaths": []string{"/proc/kcore", "/proc/keys", "/proc/timer_list", "/proc/sysrq-trigger", "/proc/interrupts"}, "readonlyPaths": []string{"/proc/sys", "/proc/bus", "/proc/irq"}, "seccomp": r.Seccomp, "resources": resources},
	}, "", "  ")
}

// managerCapabilityBits is the explicit DEV manager contract, not an app
// capability set or a proven production minimum. Keep host and guest checks
// derived from the same declaration.
var managerCapabilityBits = []struct {
	name string
	bit  uint
}{
	{"CHOWN", 0}, {"DAC_OVERRIDE", 1}, {"KILL", 5}, {"SETGID", 6},
	{"SETUID", 7}, {"SETPCAP", 8}, {"SYS_CHROOT", 18}, {"SYS_ADMIN", 21}, {"MKNOD", 27},
}

func ManagerCapabilities() []string {
	out := make([]string, 0, len(managerCapabilityBits))
	for _, c := range managerCapabilityBits {
		out = append(out, c.name)
	}
	return out
}

// The native ABI is used on both supported 64-bit platforms. Do not opt in to
// compatibility ABIs: their syscall numbers and argument layouts differ.
// All profiles are release-owned and default to EPERM; unknown calls never
// acquire authority just because a new kernel or package introduces them.
const commonSyscalls = `read write close readv writev pread64 pwrite64 preadv preadv2 pwritev pwritev2 lseek
 fstat newfstatat statx open openat openat2 access faccessat faccessat2 readlink readlinkat getdents getdents64 stat lstat
 mmap mprotect munmap mremap brk madvise mincore msync mlock mlock2 munlock mlockall munlockall
 rt_sigaction rt_sigprocmask rt_sigreturn sigaltstack rt_sigtimedwait rt_sigsuspend rt_sigpending
 arch_prctl set_tid_address set_robust_list get_robust_list rseq futex futex_waitv membarrier
 getpid getppid gettid getuid geteuid getgid getegid getgroups getresuid getresgid getcpu
 getcwd uname getrandom clock_gettime clock_getres clock_nanosleep getitimer setitimer nanosleep gettimeofday times getrusage sysinfo
 prlimit64 getrlimit setrlimit sched_getaffinity sched_yield sched_getparam sched_getscheduler sched_get_priority_min sched_get_priority_max sched_setaffinity
 fcntl dup dup2 dup3 close_range execve execveat exit exit_group restart_syscall`
const fileSyscalls = `ftruncate truncate fallocate flock fsync fdatasync syncfs mkdir mkdirat rmdir unlink unlinkat rename renameat renameat2
 link linkat symlink symlinkat chmod fchmod fchmodat fchmodat2 umask chdir fchdir statfs fstatfs utime utimes futimesat utimensat
 getxattr lgetxattr fgetxattr listxattr llistxattr flistxattr setxattr lsetxattr fsetxattr removexattr lremovexattr fremovexattr
 fadvise64 readahead copy_file_range sendfile inotify_init inotify_init1 inotify_add_watch inotify_rm_watch`
const processSyscalls = `pipe pipe2 wait4 waitid kill tgkill tkill setpgid setsid getpgid getsid getpgrp getpriority setpriority
 fork vfork poll ppoll select pselect6 epoll_create epoll_create1 epoll_ctl epoll_wait epoll_pwait epoll_pwait2
 eventfd eventfd2 timerfd_create timerfd_settime timerfd_gettime signalfd signalfd4 memfd_create capget sched_getattr`
const connectionSyscalls = `bind listen accept accept4 connect getsockname getpeername sendto recvfrom sendmsg recvmsg sendmmsg recvmmsg shutdown getsockopt setsockopt`
const installSyscalls = `chroot fchown chown lchown fchownat setuid setgid setreuid setregid setresuid setresgid setgroups`

// Namespace creation, CLONE_PTRACE, CLONE_UNTRACED and CLONE_PARENT are never
// available to a guest or APK script. clone3's pointer arguments cannot be
// inspected by seccomp, so return ENOSYS to make libc use guarded clone.
const forbiddenCloneFlags uint64 = 0x7e82a000

func allow(names string, args ...fields) fields {
	rule := fields{"names": strings.Fields(names), "action": "SCMP_ACT_ALLOW"}
	if len(args) != 0 {
		rule["args"] = args
	}
	return rule
}
func equalArg(index int, value uint64) fields {
	return fields{"index": index, "value": value, "op": "SCMP_CMP_EQ"}
}
func maskedArg(index int, mask, value uint64) fields {
	return fields{"index": index, "value": mask, "valueTwo": value, "op": "SCMP_CMP_MASKED_EQ"}
}
func seccompProfile(rules ...fields) json.RawMessage {
	b, err := json.Marshal(fields{"defaultAction": "SCMP_ACT_ERRNO", "defaultErrnoRet": 1, "syscalls": rules})
	if err != nil {
		panic(err)
	}
	return b
}
func restrictedProcessRules() []fields {
	return []fields{
		allow("clone", maskedArg(0, forbiddenCloneFlags, 0)),
		{"names": []string{"clone3"}, "action": "SCMP_ACT_ERRNO", "errnoRet": 38},
	}
}
func unixSocketRules() []fields {
	// No raw, packet, netlink, or foreign-family sockets. The socket type
	// mask permits SOCK_NONBLOCK and SOCK_CLOEXEC, not a different base type.
	var rules []fields
	for _, typ := range []uint64{1, 2, 5} { // stream, datagram, seqpacket
		rules = append(rules, allow("socket socketpair", equalArg(0, 1), maskedArg(1, 15, typ), equalArg(2, 0)))
	}
	return rules
}
func safeIoctlRules() []fields {
	// Only ordinary descriptor/terminal queries and flags. No TIOCSTI,
	// TIOCLINUX, device administration or arbitrary driver ioctl. Compare the
	// low 32 bits because the kernel truncates the ioctl request to unsigned int.
	var rules []fields
	for _, cmd := range []uint64{0x5401, 0x5402, 0x5403, 0x5404, 0x540f, 0x5413, 0x5414, 0x541b, 0x5421, 0x5450, 0x5451} {
		rules = append(rules, allow("ioctl", maskedArg(1, 0xffffffff, cmd)))
	}
	return rules
}
func guestPrctlRules() []fields {
	var rules []fields
	// Name, dumpability, capability reads, timer slack, no-new-privileges,
	// seccomp and anonymous VMA naming. Additional filters cannot remove
	// the inherited manager or guest filter.
	for _, op := range []uint64{3, 4, 15, 16, 21, 23, 29, 30, 38, 39, 0x53564d41} {
		rules = append(rules, allow("prctl", equalArg(0, op)))
	}
	return append(rules, allow("prctl", equalArg(0, 22), equalArg(1, 2)))
}
func unprivilegedRules() []fields {
	rules := []fields{allow(commonSyscalls + " " + fileSyscalls + " " + processSyscalls)}
	rules = append(rules, restrictedProcessRules()...)
	rules = append(rules, safeIoctlRules()...)
	rules = append(rules, guestPrctlRules()...)
	// A guest may further restrict itself; user notification and other filter
	// flags remain forbidden. Existing filters cannot be removed.
	return append(rules, allow("seccomp", equalArg(0, 1), maskedArg(1, ^uint64(1), 0)), allow("seccomp", equalArg(0, 2), equalArg(1, 0)))
}

// sessionSeccomp selects the canonical application policy. Headless guests
// have no sockets. Graphical guests need local Wayland/RFB Unix sockets;
// only a session with the existing publicInternet scope receives TCP/IPv4
// for the relay in its independently verified disconnected namespace.
func sessionSeccomp(graphical bool, publicInternet ...bool) json.RawMessage {
	rules := unprivilegedRules()
	// Firefox and other browsers may request TSYNC | SPEC_ALLOW (5) when
	// installing their own filter. EPERM is fatal to Firefox. Report the
	// unsupported optional speculation opt-out as EINVAL, as older kernels do,
	// so it retries with TSYNC (1). Do not grant the speculation opt-out or
	// NEW_LISTENER, and do not weaken the inherited filter or namespace rules.
	rules = append(rules, fields{"names": []string{"seccomp"}, "action": "SCMP_ACT_ERRNO", "errnoRet": 22,
		"args": []fields{equalArg(0, 1), equalArg(1, 5)}})
	if graphical {
		rules = append(rules, allow(connectionSyscalls))
		rules = append(rules, unixSocketRules()...)
		if len(publicInternet) == 1 && publicInternet[0] {
			for _, protocol := range []uint64{0, 17} {
				rules = append(rules, allow("socket", equalArg(0, 2), maskedArg(1, 15, 2), equalArg(2, protocol)))
			}
			for _, protocol := range []uint64{0, 6} {
				rules = append(rules, allow("socket", equalArg(0, 2), maskedArg(1, 15, 1), equalArg(2, protocol)))
			}
		}
	}
	return seccompProfile(rules...)
}

// APK scripts use a separate root, constrained capabilities and no sockets.
func apkWorkerSeccomp() json.RawMessage {
	return seccompProfile(append(unprivilegedRules(), allow(installSyscalls))...)
}

// ManagerSeccomp is the outer Docker filter inherited by the manager and its children.
// It must cover the guest/worker calls as well as trusted direct construction.
// Mounts, namespace changes, capabilities and cgroup device BPF belong only to
// the manager; the nested OCI filters never allow them. No host administration,
// kernel module loading, perf, io_uring, keyring or arbitrary BPF commands.
func ManagerSeccomp() json.RawMessage {
	return managerSeccomp(true)
}

// Used only to attest the exact preceding DEV policy for owned retirement.
// A new candidate or guest never runs with this alternative profile.
func ManagerPreDiskQuotaSeccomp() json.RawMessage { return managerSeccomp(false) }

func managerSeccomp(diskQuota bool) json.RawMessage {
	rules := []fields{allow(commonSyscalls + " " + fileSyscalls + " " + processSyscalls + " " + connectionSyscalls + " " + installSyscalls + `
 ioctl prctl seccomp clone clone3 unshare setns mount umount2 pivot_root mknod mknodat capset setfsuid setfsgid
 pidfd_open pidfd_send_signal pidfd_getfd process_vm_readv process_vm_writev
 open_tree move_mount fsopen fsconfig fsmount mount_setattr
 sched_setparam sched_setscheduler personality splice tee vmsplice sethostname setdomainname`)}
	rules = append(rules, unixSocketRules()...)
	// quotactl_fd(fd, QCMD(..., PRJQUOTA), id, ...) only. The manager
	// cannot enable/disable quotas or change user/group quota policy.
	if diskQuota {
		rules = append(rules, allow("quotactl_fd", equalArg(1, 0x80000702)), allow("quotactl_fd", equalArg(1, 0x80000802)))
	}
	for _, family := range []uint64{2, 10} { // isolated namespace IPv4/IPv6; ip probes interfaces
		rules = append(rules, allow("socket", equalArg(0, family), maskedArg(1, 15, 1)), allow("socket", equalArg(0, family), maskedArg(1, 15, 2)))
	}
	// Manager-only netlink for direct construction and private child network rules.
	rules = append(rules, allow("socket", equalArg(0, 16), equalArg(2, 0)))
	for _, typ := range []uint64{2, 3} {
		rules = append(rules, allow("socket", equalArg(0, 16), maskedArg(1, 15, typ), equalArg(2, 12)))
	}
	// OCI cgroup-v2 device policy uses these BPF commands. The manager does
	// not need maps, pinning, tracing, BTF, or arbitrary BPF object access.
	for _, cmd := range []uint64{5, 8, 9, 13, 15, 16, 28, 29} {
		rules = append(rules, allow("bpf", equalArg(0, cmd)))
	}
	return seccompProfile(rules...)
}

// GatewaySeccomp permits only the existing Unix-socket transport and its
// durable evidence operations, not network interfaces or sandbox construction.
func GatewaySeccomp() json.RawMessage {
	rules := append(unprivilegedRules(), allow(connectionSyscalls), allow("fchown chown lchown fchownat"))
	return seccompProfile(append(rules, unixSocketRules()...)...)
}

func nativeAppHome(r Request) string {
	if r.Graphical && !r.PersistentProfile {
		return "/tmp/home"
	}
	return "/home/nelvi"
}

// DisplaySize is the bounded graphical display geometry shared with the host.
type DisplaySize struct{ Width, Height int }

func (s DisplaySize) valid() bool {
	return s.Width >= 320 && s.Height >= 240 && common.ValidPhysicalSize(s.Width, s.Height)
}
