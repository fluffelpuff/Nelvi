package composepage

import (
	"errors"
	"os"
	"runtime"
	"syscall"
)

// RunSandboxed replaces this process with the given command after network access
// has been taken from it. It returns only when that failed.
func RunSandboxed(arguments []string) error {
	if len(arguments) == 0 {
		return errors.New("no command")
	}
	// The filter belongs to the thread that installs it, and exec continues this thread.
	runtime.LockOSThread()
	if err := denyNetwork(); err != nil {
		return err
	}
	return syscall.Exec(arguments[0], arguments, os.Environ())
}
