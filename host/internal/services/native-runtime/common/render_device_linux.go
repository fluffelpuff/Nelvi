//go:build linux

package common

import (
	"errors"
	"os"
	"syscall"
)

var ErrRenderNode = errors.New("NGA_DEVICE_DENIED")

// RenderNodeIdentity is the exact inode and device tuple from the manager's
// existing trusted deployment proof. This type is not an authorization or an
// app/session request and must never be populated from browser input.
type RenderNodeIdentity struct{ Device, Inode, Rdev uint64 }

func (r RenderNodeIdentity) Valid() bool {
	major := (r.Rdev>>8)&0xfff | (r.Rdev>>32)&0xfffff000
	minor := r.Rdev&0xff | (r.Rdev>>12)&0xffffff00
	return r.Inode != 0 && major == 226 && minor >= 128 && minor <= 255
}

// VerifyRenderFD rechecks an already open read/write render-node descriptor.
// This is an identity check only, not host/sysfs proof or permission to open a
// device. In particular it never accepts DRM card/control nodes or any path.
func VerifyRenderFD(fd int, expected RenderNodeIdentity) error {
	var st syscall.Stat_t
	if fd < 0 || !expected.Valid() || syscall.Fstat(fd, &st) != nil || st.Mode&syscall.S_IFMT != syscall.S_IFCHR || uint64(st.Dev) != expected.Device || st.Ino != expected.Inode || uint64(st.Rdev) != expected.Rdev {
		return ErrRenderNode
	}
	flags, _, e := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFL, 0)
	if e != 0 || flags&syscall.O_ACCMODE != syscall.O_RDWR {
		return ErrRenderNode
	}
	return nil
}
func VerifyRenderFile(file *os.File, expected RenderNodeIdentity) error {
	if file == nil {
		return ErrRenderNode
	}
	raw, e := file.SyscallConn()
	if e != nil {
		return ErrRenderNode
	}
	check := ErrRenderNode
	if e = raw.Control(func(fd uintptr) { check = VerifyRenderFD(int(fd), expected) }); e != nil {
		return ErrRenderNode
	}
	return check
}
