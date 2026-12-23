//go:build darwin

package ui

import (
	"os"
	"syscall"
	"unsafe"
)

func terminalDimensions() (int, int) {
	var size struct{ row, col, xpixel, ypixel uint16 }
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, os.Stdout.Fd(), syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&size)))
	if errno != 0 {
		return 80, 25
	}
	return int(size.col), int(size.row)
}
