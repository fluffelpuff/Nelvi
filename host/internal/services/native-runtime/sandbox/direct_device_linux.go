package sandbox

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

// cgroup-v2 device policy is an additional kernel boundary, not a substitute
// for the private /dev mount, nodev binds or the nested seccomp filter. The
// fixed allowlist is identical to the existing manager-owned OCI contract.
type directDeviceInsn struct {
	Code, Reg uint8
	Off       int16
	Imm       int32
}

func directDeviceProgram() []directDeviceInsn {
	// ctx: access_type, major, minor (u32). Deny mknod, block devices and
	// unknown accesses. Only read/write of the fixed char devices are allowed.
	p := []directDeviceInsn{{0x61, 0x12, 0, 0}, {0x57, 2, 0, 0xffff}, {0x55, 2, 0, 2},
		{0x61, 0x12, 0, 0}, {0x57, 2, 0, -393219}, {0x55, 2, 0, 0},
		{0x61, 0x12, 4, 0}, {0x61, 0x13, 8, 0}}
	// Device type test uses load from offset zero; major/minor loads use the
	// memory offset field (not the immediate field).
	p[6].Off, p[6].Imm = 4, 0
	p[7].Off, p[7].Imm = 8, 0
	var accepts []int
	for _, d := range [][2]int32{{1, 3}, {1, 5}, {1, 7}, {1, 8}, {1, 9}, {5, 0}, {5, 1}, {5, 2}} {
		p = append(p, directDeviceInsn{0x55, 2, 1, d[0]}, directDeviceInsn{0x15, 3, 0, d[1]})
		accepts = append(accepts, len(p)-1)
	}
	deny := len(p)
	p = append(p, directDeviceInsn{0xb7, 0, 0, 0}, directDeviceInsn{0x95, 0, 0, 0})
	allow := len(p)
	p = append(p, directDeviceInsn{0xb7, 0, 0, 1}, directDeviceInsn{0x95, 0, 0, 0})
	for _, i := range []int{2, 5} {
		p[i].Off = int16(deny - i - 1)
	}
	for _, i := range accepts {
		p[i].Off = int16(allow - i - 1)
	}
	return p
}

func directBPF(cmd uintptr, attr unsafe.Pointer, size uintptr) (uintptr, error) {
	num, ok := directSyscalls["bpf"]
	if !ok {
		return 0, errors.New("NATIVE_DIRECT_DEVICE_ABI")
	}
	result, _, e := syscall.Syscall(uintptr(num), cmd, uintptr(attr), size)
	if e != 0 {
		return 0, e
	}
	return result, nil
}

func (g *directCgroup) attachDevicePolicy() error {
	if g.fd == nil {
		return errors.New("NATIVE_DIRECT_DEVICE_CGROUP")
	}
	if e := g.verify(); e != nil {
		return e
	}
	program := directDeviceProgram()
	license := []byte("GPL\x00")
	var pin runtime.Pinner
	pin.Pin(&program[0])
	pin.Pin(&license[0])
	defer pin.Unpin()
	// The kernel accepts zero-filled trailing union bpf_attr fields. No
	// maps, pinned paths, arbitrary program input or caller-controlled BPF.
	load := struct {
		Type, Count          uint32
		Insns, License       uint64
		LogLevel, LogSize    uint32
		LogBuffer            uint64
		KernelVersion, Flags uint32
		Name                 [16]byte
	}{Type: 15, Count: uint32(len(program)), Insns: uint64(uintptr(unsafe.Pointer(&program[0]))), License: uint64(uintptr(unsafe.Pointer(&license[0])))}
	copy(load.Name[:], "nelvi_devices")
	fd, e := directBPF(5, unsafe.Pointer(&load), unsafe.Sizeof(load))
	runtime.KeepAlive(program)
	runtime.KeepAlive(license)
	if e != nil {
		return fmt.Errorf("NATIVE_DIRECT_DEVICE_LOAD: %w", e)
	}
	defer syscall.Close(int(fd))
	attach := struct{ Target, Program, Type, Flags uint32 }{uint32(g.fd.Fd()), uint32(fd), 6, 2}
	if _, e = directBPF(8, unsafe.Pointer(&attach), unsafe.Sizeof(attach)); e != nil {
		return fmt.Errorf("NATIVE_DIRECT_DEVICE_ATTACH: %w", e)
	}
	// Independently read the program ID and verify exactly one attached local
	// policy. Inherited ancestor restrictions remain effective as well.
	var info [16]uint32
	pin.Pin(&info[0])
	queryInfo := struct {
		FD, Length uint32
		Info       uint64
	}{uint32(fd), uint32(unsafe.Sizeof(info)), uint64(uintptr(unsafe.Pointer(&info[0])))}
	if _, e = directBPF(15, unsafe.Pointer(&queryInfo), unsafe.Sizeof(queryInfo)); e != nil || info[0] != 15 || info[1] == 0 {
		return errors.Join(errors.New("NATIVE_DIRECT_DEVICE_INFO"), e)
	}
	var ids [2]uint32
	pin.Pin(&ids[0])
	query := struct {
		Target, Type, QueryFlags, AttachFlags uint32
		IDs                                   uint64
		Count, Padding                        uint32
	}{Target: uint32(g.fd.Fd()), Type: 6, IDs: uint64(uintptr(unsafe.Pointer(&ids[0]))), Count: uint32(len(ids))}
	if _, e = directBPF(16, unsafe.Pointer(&query), unsafe.Sizeof(query)); e != nil || query.Count != 1 || ids[0] != info[1] {
		return errors.Join(errors.New("NATIVE_DIRECT_DEVICE_VERIFY"), e)
	}
	runtime.KeepAlive(info)
	runtime.KeepAlive(ids)
	return g.verify()
}
