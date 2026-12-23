package composepage

import (
	"errors"
	"runtime"
	"syscall"
	"unsafe"
)

const hasMemoryLimit = true

const (
	prSetSeccomp      = 22
	prSetNoNewPrivs   = 38
	seccompModeFilter = 2
	seccompAllow      = 0x7fff0000
	seccompErrno      = 0x00050000
	sysIOURingSetup   = 425 // the same number on every architecture
)

// denyNetwork installs a seccomp filter that fails the creation of sockets. The
// Core container may not create network namespaces, a filter needs no privilege.
func denyNetwork() error {
	arch, ok := map[string]uint32{"amd64": 0xc000003e, "arm64": 0xc00000b7}[runtime.GOARCH]
	if !ok {
		return errors.New("no system call filter for this architecture")
	}
	load := func(offset uint32) syscall.SockFilter {
		return syscall.SockFilter{Code: syscall.BPF_LD | syscall.BPF_W | syscall.BPF_ABS, K: offset}
	}
	deny := syscall.SockFilter{Code: syscall.BPF_RET | syscall.BPF_K, K: seccompErrno | uint32(syscall.EPERM)}
	jump := func(code uint16, value uint32, yes, no uint8) syscall.SockFilter {
		return syscall.SockFilter{Code: syscall.BPF_JMP | code | syscall.BPF_K, Jt: yes, Jf: no, K: value}
	}
	filter := []syscall.SockFilter{
		load(4),                           // seccomp_data.arch
		jump(syscall.BPF_JEQ, arch, 1, 0), // another architecture has other numbers
		deny,
		load(0),                                 // seccomp_data.nr
		jump(syscall.BPF_JGE, 0x40000000, 3, 0), // x32 numbers
		jump(syscall.BPF_JEQ, uint32(syscall.SYS_SOCKET), 2, 0),
		jump(syscall.BPF_JEQ, sysIOURingSetup, 1, 0),
		{Code: syscall.BPF_RET | syscall.BPF_K, K: seccompAllow},
		deny,
	}
	program := syscall.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]}
	if _, _, errno := syscall.RawSyscall6(syscall.SYS_PRCTL, prSetNoNewPrivs, 1, 0, 0, 0, 0); errno != 0 {
		return errno
	}
	_, _, errno := syscall.RawSyscall(syscall.SYS_PRCTL, prSetSeccomp, seccompModeFilter, uintptr(unsafe.Pointer(&program)))
	runtime.KeepAlive(filter)
	if errno != 0 {
		return errno
	}
	return nil
}
