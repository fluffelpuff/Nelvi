package main

import (
	"context"
	"io"
	"nelvi/internal/networkgateway"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeEgressSlotFencesRemoteReplacement(t *testing.T) {
	dir := t.TempDir()
	locks := make([]*os.File, 8)
	for slot := range locks {
		lock, err := lockBridgeSlot(dir, slot)
		if err != nil {
			t.Fatal(err)
		}
		locks[slot] = lock
		defer lock.Close()
		if duplicate, err := lockBridgeSlot(dir, slot); err == nil {
			duplicate.Close()
			t.Fatalf("duplicate slot %d", slot)
		}
	}
	if invalid, err := lockBridgeSlot(dir, 8); err == nil {
		invalid.Close()
		t.Fatal("ninth slot accepted")
	}
	if err := locks[0].Close(); err != nil {
		t.Fatal(err)
	}
	replacement, err := lockBridgeSlot(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	replacement.Close()
	if err := os.Symlink(filepath.Join(dir, "other"), filepath.Join(dir, "egress-worker-0.lock.tmp")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "egress-worker-0.lock.tmp"), filepath.Join(dir, "egress-worker-0.lock")); err != nil {
		t.Fatal(err)
	}
	if lock, err := lockBridgeSlot(dir, 0); err == nil {
		lock.Close()
		t.Fatal("symlink accepted")
	}
}

func TestNativeEgressBridgeEOFClosesSocket(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	in, out := io.Pipe()
	defer in.Close()
	done := make(chan error, 1)
	go func() { done <- bridgeIO(a, in, io.Discard) }()
	_ = out.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("bridge survived controller EOF")
	}
	_ = b.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := b.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("socket was not closed: %v", err)
	}
}

func TestNativeEgressPrivateSocketRelay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "egress.sock")
	workers, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer workers.Close()
	apps, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer apps.Close()
	done := make(chan error, 1)
	go func() { done <- serve(apps, workers) }()
	worker, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	_ = worker.SetDeadline(time.Now().Add(time.Second))
	app, err := net.Dial("tcp4", apps.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	_ = app.SetDeadline(time.Now().Add(time.Second))
	if _, err = app.Write([]byte("request")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 7)
	if _, err = io.ReadFull(worker, buf); err != nil || string(buf) != "request" {
		t.Fatalf("request %q %v", buf, err)
	}
	if _, err = worker.Write([]byte("reply")); err != nil {
		t.Fatal(err)
	}
	buf = make([]byte, 5)
	if _, err = io.ReadFull(app, buf); err != nil || string(buf) != "reply" {
		t.Fatalf("reply %q %v", buf, err)
	}
	_ = worker.Close()
	if _, err = app.Read(buf); err == nil {
		t.Fatal("app not disconnected")
	}
	_ = apps.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("listener did not stop")
	}
}

func TestNativeEgressPrivateSocketUsesGatewayPolicy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "egress.sock")
	workers, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer workers.Close()
	apps, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer apps.Close()
	serveDone := make(chan error, 1)
	go func() { serveDone <- serve(apps, workers) }()
	policy, err := networkgateway.NewNativePublicEgress(netip.MustParseAddrPort("1.1.1.1:53"), []netip.Prefix{netip.MustParsePrefix("8.8.8.8/32")})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := networkgateway.NewNativeEgressLease(context.Background(), policy)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	worker, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	done := make(chan error, 1)
	go func() { done <- lease.ServeSOCKS(worker) }()
	app, err := net.Dial("tcp4", apps.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	_ = app.SetDeadline(time.Now().Add(time.Second))
	if _, err = app.Write([]byte{5, 1, 0}); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 2)
	if _, err = io.ReadFull(app, buf); err != nil || buf[0] != 5 || buf[1] != 0 {
		t.Fatalf("bad SOCKS greeting %v %v", buf, err)
	}
	// This must be denied before any network dial, even through the real socket relay.
	if _, err = app.Write([]byte{5, 1, 0, 1, 127, 0, 0, 1, 0, 80}); err != nil {
		t.Fatal(err)
	}
	buf = make([]byte, 10)
	if _, err = io.ReadFull(app, buf); err != nil || buf[1] != 2 {
		t.Fatalf("blocked target not rejected %v %v", buf, err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("private target accepted")
		}
	case <-time.After(time.Second):
		t.Fatal("gateway not closed")
	}
	_ = apps.Close()
	select {
	case <-serveDone:
	case <-time.After(time.Second):
		t.Fatal("listener did not stop")
	}
}
