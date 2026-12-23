package sandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"syscall"
	"unsafe"
)

// Compile the existing manager-owned policy to classic BPF. Only the exact
// supported comparisons are accepted. Missing syscalls for a target ABI are
// omitted, never granted by a broad fallback. The architecture check rejects
// compatibility and x32 ABIs; the latter also miss all native syscall numbers.
type directFilter struct {
	DefaultAction string `json:"defaultAction"`
	DefaultErrno  uint32 `json:"defaultErrnoRet"`
	Syscalls      []struct {
		Names  []string `json:"names"`
		Action string   `json:"action"`
		Errno  uint32   `json:"errnoRet"`
		Args   []struct {
			Index    int    `json:"index"`
			Op       string `json:"op"`
			Value    uint64 `json:"value"`
			ValueTwo uint64 `json:"valueTwo"`
		} `json:"args"`
	} `json:"syscalls"`
}

const (
	directLD    = 0x20
	directJEQ   = 0x15
	directAND   = 0x54
	directRET   = 0x06
	directAllow = 0x7fff0000
	directErrno = 0x00050000
	directKill  = 0x80000000
)

func directCompileFilter(raw []byte) ([]syscall.SockFilter, error) {
	var p directFilter
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if p.DefaultAction != "SCMP_ACT_ERRNO" || p.DefaultErrno == 0 || p.DefaultErrno > 4095 || len(p.Syscalls) == 0 {
		return nil, errors.New("NATIVE_DIRECT_SECCOMP_DEFAULT")
	}
	stmt := func(code uint16, k uint32) syscall.SockFilter { return syscall.SockFilter{Code: code, K: k} }
	jump := func(k uint32, jt, jf uint8) syscall.SockFilter {
		return syscall.SockFilter{Code: directJEQ, K: k, Jt: jt, Jf: jf}
	}
	out := []syscall.SockFilter{stmt(directLD, 4), jump(directAuditArch, 1, 0), stmt(directRET, directKill)}
	for _, rule := range p.Syscalls {
		var action uint32
		switch rule.Action {
		case "SCMP_ACT_ALLOW":
			action = directAllow
		case "SCMP_ACT_ERRNO":
			if rule.Errno == 0 || rule.Errno > 4095 {
				return nil, errors.New("NATIVE_DIRECT_SECCOMP_ERRNO")
			}
			action = directErrno | rule.Errno
		default:
			return nil, errors.New("NATIVE_DIRECT_SECCOMP_ACTION")
		}
		if len(rule.Names) == 0 || len(rule.Args) > 6 {
			return nil, errors.New("NATIVE_DIRECT_SECCOMP_RULE")
		}
		for _, name := range rule.Names {
			number, ok := directSyscalls[name]
			if !ok {
				continue
			}
			block := []syscall.SockFilter{stmt(directLD, 0), jump(number, 0, 0)}
			misses := []int{1}
			for _, a := range rule.Args {
				if a.Index < 0 || a.Index > 5 {
					return nil, errors.New("NATIVE_DIRECT_SECCOMP_ARGUMENT")
				}
				mask, val := ^uint64(0), a.Value
				switch a.Op {
				case "SCMP_CMP_EQ":
				case "SCMP_CMP_MASKED_EQ":
					mask, val = a.Value, a.ValueTwo
				default:
					return nil, errors.New("NATIVE_DIRECT_SECCOMP_COMPARISON")
				}
				if val&^mask != 0 {
					return nil, errors.New("NATIVE_DIRECT_SECCOMP_MASK")
				}
				for i := 0; i < 2; i++ {
					m, v := uint32(mask>>uint(32*i)), uint32(val>>uint(32*i))
					if m == 0 {
						continue
					}
					block = append(block, stmt(directLD, uint32(16+a.Index*8+i*4)))
					if m != ^uint32(0) {
						block = append(block, stmt(directAND, m))
					}
					misses = append(misses, len(block))
					block = append(block, jump(v, 0, 0))
				}
			}
			block = append(block, stmt(directRET, action))
			for _, i := range misses {
				delta := len(block) - i - 1
				if delta > 255 {
					return nil, errors.New("NATIVE_DIRECT_SECCOMP_JUMP")
				}
				block[i].Jf = uint8(delta)
			}
			out = append(out, block...)
		}
	}
	out = append(out, stmt(directRET, directErrno|p.DefaultErrno))
	if len(out) > 4096 {
		return nil, fmt.Errorf("NATIVE_DIRECT_SECCOMP_SIZE: %d", len(out))
	}
	return out, nil
}

// Called only on the locked bootstrap thread immediately before exec. The
// untrusted program never runs until this filter and no-new-privileges apply.
func directApplyFilter(program []syscall.SockFilter) error {
	if len(program) == 0 || len(program) > 4096 {
		return errors.New("NATIVE_DIRECT_SECCOMP_PROGRAM")
	}
	if _, _, e := syscall.AllThreadsSyscall6(syscall.SYS_PRCTL, 38, 1, 0, 0, 0, 0); e != 0 {
		return e
	}
	p := syscall.SockFprog{Len: uint16(len(program)), Filter: &program[0]}
	if ret, _, e := syscall.RawSyscall(uintptr(directSyscalls["seccomp"]), 1, 1, uintptr(unsafe.Pointer(&p))); e != 0 {
		return e
	} else if ret != 0 {
		return fmt.Errorf("NATIVE_DIRECT_SECCOMP_TSYNC: %d", ret)
	}
	return nil
}
