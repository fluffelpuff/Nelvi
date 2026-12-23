//go:build linux

package main

import (
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// A real Bash command must be attached to an actual Linux PTY. These tests
// exercise the same kernel interfaces used by the isolated runtime.
func TestBashPTYAndResize(t *testing.T) {
	master, slave, err := openPTY(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	if err := setSize(master.Fd(), 120, 34); err != nil {
		t.Fatal(err)
	}
	var size winsize
	if err := ioctl(master.Fd(), syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&size))); err != nil {
		t.Fatal(err)
	}
	if size.Col != 120 || size.Row != 34 {
		t.Fatalf("wrong PTY size: %+v", size)
	}
	cmd := exec.Command("/bin/bash", "-c", "printf 'nelvi-pty-ok\\n'")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		slave.Close()
		t.Fatal(err)
	}
	slave.Close()
	buf := make([]byte, 256)
	done := make(chan string, 1)
	go func() { n, _ := master.Read(buf); done <- string(buf[:n]) }()
	select {
	case output := <-done:
		if !strings.Contains(output, "nelvi-pty-ok") {
			t.Fatalf("unexpected Bash PTY output: %q", output)
		}
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("Bash PTY timed out")
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}
