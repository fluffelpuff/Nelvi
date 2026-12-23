//go:build linux && cgo && nelvi_xkb && nelvi_gtk_test

package nwc

import (
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"nelvi.host/internal/services/native-runtime/common"
)

// Launch an actual GTK3 client against the pinned upstream catalog and the
// same managed readiness handshake used by Firefox. Require an actual mapped
// SHM frame, not merely successful gtk_init_check or a socket connection.
func TestManagedGTKCompatibility(t *testing.T) {
	if os.Getenv("NELVI_GTK_PROBE_CHILD") == "1" {
		if !runGTKProbe() {
			t.Fatal("GTK Wayland initialization or rendering failed")
		}
		return
	}
	catalog, e := UpstreamCatalog()
	if e != nil {
		t.Fatal(e)
	}
	if e = checkManagedProfile(catalog); e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	listener, e := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, "wayland-0"), Net: "unix"})
	if e != nil {
		t.Fatal(e)
	}
	defer listener.Close()
	pair, e := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_CLOEXEC, 0)
	if e != nil {
		t.Fatal(e)
	}
	convert := func(fd int) *net.UnixConn {
		f := os.NewFile(uintptr(fd), "test-control")
		defer f.Close()
		c, e := net.FileConn(f)
		if e != nil {
			t.Fatal(e)
		}
		return c.(*net.UnixConn)
	}
	manager, server := convert(pair[0]), convert(pair[1])
	defer manager.Close()
	defer server.Close()
	raw, e := manager.SyscallConn()
	if e != nil {
		t.Fatal(e)
	}
	var sockErr error
	if e = raw.Control(func(fd uintptr) { sockErr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_PASSCRED, 1) }); e != nil || sockErr != nil {
		t.Fatalf("passcred: %v %v", e, sockErr)
	}
	_ = manager.SetDeadline(time.Now().Add(20 * time.Second))
	readyR, readyW, e := os.Pipe()
	if e != nil {
		t.Fatal(e)
	}
	defer readyR.Close()
	defer readyW.Close()
	_ = readyR.SetReadDeadline(time.Now().Add(5 * time.Second))
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	done := make(chan error, 1)
	go func() {
		done <- ServeManaged(ctx, listener, catalog, uint32(os.Getuid()), uint32(os.Getgid()), "us", server, readyW)
	}()
	defer func() {
		cancel()
		manager.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("managed shutdown timed out")
		}
	}()
	command := func(op byte) bool {
		t.Helper()
		if e := common.SendNWCRequest(manager, op, 0, nil); e != nil {
			t.Fatal(e)
		}
		ok, _, f, e := common.ReadNWCReply(manager, op == common.NWCRegister)
		if f != nil {
			f.Close()
		}
		if e != nil {
			t.Fatal(e)
		}
		return ok
	}
	if !command(common.NWCRegister) || !command(common.NWCLaunch) {
		t.Fatal("managed handshake rejected")
	}
	var ready [1]byte
	if _, e = io.ReadFull(readyR, ready[:]); e != nil || ready[0] != 1 {
		t.Fatalf("readiness: %v", e)
	}
	marker := filepath.Join(dir, "done")
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestManagedGTKCompatibility$", "-test.v")
	child.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + dir, "XDG_RUNTIME_DIR=" + dir, "WAYLAND_DISPLAY=wayland-0", "GDK_BACKEND=wayland", "GDK_GL=disable", "NO_AT_BRIDGE=1", "GSETTINGS_BACKEND=memory", "NELVI_GTK_PROBE_CHILD=1", "NELVI_GTK_PROBE_DONE=" + marker}
	child.Stdout = os.Stdout
	child.Stderr = os.Stderr
	if e = child.Start(); e != nil {
		t.Fatal(e)
	}
	exited := make(chan error, 1)
	go func() { exited <- child.Wait() }()
	defer func() {
		if exited != nil {
			_ = child.Process.Kill()
			<-exited
		}
	}()
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case e := <-exited:
			exited = nil
			t.Fatalf("GTK exited before frame: %v", e)
		default:
		}
		if command(common.NWCProbe) {
			if e = os.WriteFile(marker, []byte("mapped"), 0600); e != nil {
				t.Fatal(e)
			}
			select {
			case e = <-exited:
				exited = nil
				if e != nil {
					t.Fatal(e)
				}
				return
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("GTK did not map a real window")
}
