//go:build linux

package main

import (
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestHostServeParallelChild(t *testing.T) {
	if os.Getenv("NELVI_TEST_HOST_SERVE") != "1" {
		return
	}
	if err := hostServe([]string{os.Getenv("NELVI_TEST_HOST_SOCKET"), "10.1.1.2", "1.1.1.1", "127.0.0.0/8"}); err != nil {
		t.Fatal(err)
	}
}

func TestHostServeAcceptsParallelAuthorizedHandshakes(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires mapped non-root child credentials")
	}
	dir, err := os.MkdirTemp("", "nelvi-host-egress-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if err = os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	childDir := filepath.Join(dir, "socket")
	if err = os.Mkdir(childDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Chown(childDir, 65532, 65532); err != nil {
		t.Fatal(err)
	}
	// Keep the test executable root-owned and non-writable by the agent.
	data, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "agent-test")
	if err = os.WriteFile(exe, data, 0755); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(childDir, "egress.sock")
	cmd := exec.Command(exe, "-test.run=^TestHostServeParallelChild$")
	cmd.Env = append(os.Environ(), "NELVI_TEST_HOST_SERVE=1", "NELVI_TEST_HOST_SOCKET="+socket)
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65532, Gid: 65532, NoSetGroups: true}}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	end := time.Now().Add(5 * time.Second)
	for time.Now().Before(end) {
		if st, e := os.Stat(socket); e == nil && st.Mode().Perm() == 0660 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	var clients []net.Conn
	open := func() net.Conn {
		t.Helper()
		c, e := net.DialTimeout("unix", socket, time.Second)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { c.Close() })
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		if _, e = c.Write([]byte{5, 1, 0}); e != nil {
			t.Fatal(e)
		}
		var b [2]byte
		if _, e = io.ReadFull(c, b[:]); e != nil || b != [2]byte{5, 0} {
			t.Fatalf("handshake denied: %v %v", b, e)
		}
		return c
	}
	for i := 0; i < 24; i++ {
		clients = append(clients, open())
	}
	// Complete additional protocol-rejected requests without making external connections.
	for i := 0; i < 150; i++ {
		c := open()
		if _, e := c.Write([]byte{5, 3, 0, 1}); e != nil {
			t.Fatal(e)
		}
		var reply [10]byte
		if _, e := io.ReadFull(c, reply[:]); e != nil || reply[1] != 7 {
			t.Fatalf("unexpected protocol reply: %v %v", reply, e)
		}
		c.Close()
	}
	if err = cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("agent did not stop")
	}
	for _, c := range clients {
		if _, e := c.Read(make([]byte, 1)); e == nil {
			t.Fatal("agent stream survived shutdown")
		}
	}
}
