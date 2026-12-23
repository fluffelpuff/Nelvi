package composepage

import (
	"errors"
	"runtime"
	"syscall"
	"testing"
)

func TestSandboxDeniesSockets(t *testing.T) {
	result := make(chan error, 1)
	go func() {
		// The filter cannot be removed again: the thread ends with this goroutine.
		runtime.LockOSThread()
		if err := denyNetwork(); err != nil {
			result <- err
			return
		}
		descriptor, _, errno := syscall.RawSyscall(syscall.SYS_SOCKET, syscall.AF_INET, syscall.SOCK_STREAM, 0)
		if errno == 0 {
			_ = syscall.Close(int(descriptor))
			result <- errors.New("a socket could be opened")
			return
		}
		if errno != syscall.EPERM {
			result <- errno
			return
		}
		result <- nil
	}()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}
