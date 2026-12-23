//go:build linux

package ui

import (
	"syscall"
	"time"
	"unsafe"
)

func ttyBytesAvailable() bool {
	var f syscall.FdSet
	b := (*[128]byte)(unsafe.Pointer(&f))
	b[0] = 1
	tv := syscall.NsecToTimeval((40 * time.Millisecond).Nanoseconds())
	n, err := syscall.Select(1, &f, nil, nil, &tv)
	return err == nil && n > 0
}
