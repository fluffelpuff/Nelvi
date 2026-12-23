//go:build linux

package nwc

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Test-only minimal catalog mirroring the core v1 signatures. It is not a
// pinned upstream XML artifact and is never part of a production listener.
func coreFixture(t *testing.T) *Catalog {
	t.Helper()
	a := func(k ArgKind) Argument { return Argument{Kind: k} }
	n := func(s string) Argument { return Argument{Kind: NewIDArg, Interface: s} }
	m := func(s string, d bool, args ...Argument) MessageSpec {
		return MessageSpec{Name: s, Since: 1, Destructor: d, Args: args}
	}
	c, e := NewCatalog([]InterfaceSpec{
		{Name: "wl_display", Version: 1, Requests: []MessageSpec{m("sync", false, n("wl_callback")), m("get_registry", false, n("wl_registry"))}, Events: []MessageSpec{m("error", false, a(ObjectArg), a(UintArg), a(StringArg)), m("delete_id", false, a(UintArg))}},
		{Name: "wl_registry", Version: 1, Requests: []MessageSpec{m("bind", false, a(UintArg), a(NewIDArg))}, Events: []MessageSpec{m("global", false, a(UintArg), a(StringArg), a(UintArg)), m("global_remove", false, a(UintArg))}},
		{Name: "wl_callback", Version: 1, Events: []MessageSpec{m("done", true, a(UintArg))}},
		{Name: "wl_shm", Version: 1, Requests: []MessageSpec{m("create_pool", false, n("wl_shm_pool"), a(FDArg), a(IntArg))}, Events: []MessageSpec{m("format", false, a(UintArg))}},
		{Name: "wl_shm_pool", Version: 1, Requests: []MessageSpec{m("create_buffer", false, n("wl_buffer"), a(IntArg), a(IntArg), a(IntArg), a(IntArg), a(UintArg)), m("destroy", true), m("resize", false, a(IntArg))}},
		{Name: "wl_buffer", Version: 1, Requests: []MessageSpec{m("destroy", true)}, Events: []MessageSpec{m("release", false)}},
	})
	if e != nil {
		t.Fatal(e)
	}
	return c
}
func TestCoreWireResourceLifecycle(t *testing.T) {
	a, b := sockets(t)
	catalog := coreFixture(t)
	done := make(chan error, 1)
	go func() { done <- ServeCoreConnection(b, catalog) }()
	w, e := NewWire(a)
	if e != nil {
		t.Fatal(e)
	}
	defer w.Close()
	send := func(id uint32, op uint16, body []byte, files ...*os.File) {
		t.Helper()
		if e := w.Send(Message{Object: id, Opcode: op, Body: body}, files); e != nil {
			t.Fatal(e)
		}
	}
	expect := func(id uint32, op uint16, body []byte) {
		t.Helper()
		m, e := w.Read()
		if e != nil || m.Object != id || m.Opcode != op || !bytes.Equal(m.Body, body) {
			t.Fatalf("event got %+v %v, want %d/%d %x", m, e, id, op, body)
		}
	}
	send(1, 1, words(2))
	expect(2, 0, append(words(1), append(strarg("wl_shm"), words(1)...)...))
	send(1, 0, words(3))
	expect(3, 0, words(1))
	expect(1, 1, words(3))
	send(2, 0, bindarg("wl_shm", 1, 3))
	expect(3, 0, words(0))
	expect(3, 0, words(1))
	f := pool(t, make([]byte, 64))
	send(3, 0, words(4, 16), f)
	send(4, 2, words(64))
	send(4, 0, words(5, 0, 2, 2, 8, 1))
	send(4, 1, nil)
	expect(1, 1, words(4))
	send(5, 0, nil)
	expect(1, 1, words(5))
	send(1, 0, words(4))
	expect(4, 0, words(2))
	expect(1, 1, words(4))
	_ = w.Close()
	if e := <-done; !errors.Is(e, io.EOF) {
		t.Fatalf("disconnect: %v", e)
	}
}
func TestCoreRejectsUnadvertisedGlobalAndUnknownObject(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		t.Run(map[bool]string{false: "foreign-global", true: "unknown-object"}[foreign], func(t *testing.T) {
			a, b := sockets(t)
			catalog := coreFixture(t)
			done := make(chan error, 1)
			go func() { done <- ServeCoreConnection(b, catalog) }()
			w, _ := NewWire(a)
			defer w.Close()
			if foreign {
				if e := w.Send(Message{Object: 99, Opcode: 0}, nil); e != nil {
					t.Fatal(e)
				}
			} else {
				if e := w.Send(Message{Object: 1, Opcode: 1, Body: words(2)}, nil); e != nil {
					t.Fatal(e)
				}
				if _, e := w.Read(); e != nil {
					t.Fatal(e)
				}
				body := append(words(77), append(strarg("wl_shm"), words(1, 3)...)...)
				if e := w.Send(Message{Object: 2, Opcode: 0, Body: body}, nil); e != nil {
					t.Fatal(e)
				}
			}
			m, e := w.Read()
			if e != nil || m.Object != 1 || m.Opcode != 0 {
				t.Fatal(m, e)
			}
			if _, e = w.Read(); e == nil {
				t.Fatal("fatal protocol error left connection open")
			}
			if e = <-done; e == nil {
				t.Fatal("invalid request accepted")
			}
		})
	}
}
func TestCoreRejectsWrongSignature(t *testing.T) {
	c := coreFixture(t)
	c.interfaces["wl_shm"].Requests[0].Args[1].Kind = UintArg
	if e := checkCoreProfile(c); e == nil {
		t.Fatal("invalid ABI accepted")
	}
}

func TestCoreListenerClientIsolationAndCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addr := &net.UnixAddr{Name: filepath.Join(t.TempDir(), "core.sock"), Net: "unix"}
	l, e := net.ListenUnix("unix", addr)
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	catalog := coreFixture(t)
	done := make(chan error, 1)
	go func() { done <- ServeCoreListener(ctx, l, catalog, uint32(os.Getuid()), uint32(os.Getgid())) }()
	dial := func() *Wire {
		t.Helper()
		c, e := net.DialUnix("unix", nil, addr)
		if e != nil {
			t.Fatal(e)
		}
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		w, e := NewWire(c)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { _ = w.Close() })
		return w
	}
	a, b := dial(), dial()
	for _, w := range []*Wire{a, b} {
		if e := w.Send(Message{Object: 1, Opcode: 0, Body: words(2)}, nil); e != nil {
			t.Fatal(e)
		}
		for _, id := range []uint32{2, 1} {
			m, e := w.Read()
			if e != nil || m.Object != id {
				t.Fatal(m, e)
			}
		}
	}
	cancel()
	select {
	case e := <-done:
		if !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("listener did not close idle clients")
	}
	for _, w := range []*Wire{a, b} {
		if _, e := w.Read(); e == nil {
			t.Fatal("client left open")
		}
	}
}
