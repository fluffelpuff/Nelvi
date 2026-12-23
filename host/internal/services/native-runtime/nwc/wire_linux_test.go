//go:build linux

package nwc

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func sockets(t *testing.T) (*net.UnixConn, *net.UnixConn) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "w.sock")
	addr := &net.UnixAddr{Name: path, Net: "unix"}
	l, e := net.ListenUnix("unix", addr)
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	client, e := net.DialUnix("unix", nil, addr)
	if e != nil {
		t.Fatal(e)
	}
	server, e := l.AcceptUnix()
	if e != nil {
		_ = client.Close()
		t.Fatal(e)
	}
	deadline := time.Now().Add(5 * time.Second)
	_ = client.SetDeadline(deadline)
	_ = server.SetDeadline(deadline)
	t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
	return client, server
}
func TestWaylandWireFragmentationAndFDOrder(t *testing.T) {
	a, b := sockets(t)
	w, e := NewWire(b)
	if e != nil {
		t.Fatal(e)
	}
	defer w.Close()
	f := pool(t, []byte{11})
	g := pool(t, []byte{22})
	m := append(words(1, 12<<16|2), words(7)...)
	n := words(9, 8<<16|3)
	if _, e = a.Write(m[:3]); e != nil {
		t.Fatal(e)
	}
	// Ancillary rights may arrive in the middle of a message and may belong to
	// subsequent messages; exact byte boundaries cannot be used to assign FDs.
	if _, _, e = a.WriteMsgUnix(append(m[3:], n...), syscall.UnixRights(int(f.Fd()), int(g.Fd())), nil); e != nil {
		t.Fatal(e)
	}
	r, e := w.Read()
	if e != nil || r.Object != 1 || r.Opcode != 2 || binary.NativeEndian.Uint32(r.Body) != 7 {
		t.Fatal(r, e)
	}
	files, e := w.TakeFDs(1)
	if e != nil {
		t.Fatal(e)
	}
	defer files[0].Close()
	v := make([]byte, 1)
	if _, e = files[0].ReadAt(v, 0); e != nil || v[0] != 11 {
		t.Fatal(v, e)
	}
	flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, files[0].Fd(), syscall.F_GETFD, 0)
	if errno != 0 || flags&syscall.FD_CLOEXEC == 0 {
		t.Fatal("received FD lacks CLOEXEC", errno)
	}
	r, e = w.Read()
	if e != nil || r.Object != 9 || r.Opcode != 3 {
		t.Fatal(r, e)
	}
	files2, e := w.TakeFDs(1)
	if e != nil {
		t.Fatal(e)
	}
	defer files2[0].Close()
	if _, e = files2[0].ReadAt(v, 0); e != nil || v[0] != 22 {
		t.Fatal(v, e)
	}
}
func TestWaylandWireRejectsInvalidHeaderAndAncillaryFlood(t *testing.T) {
	for _, count := range []int{1, 65, 180} {
		t.Run(string(rune('a'+count%26)), func(t *testing.T) {
			a, b := sockets(t)
			w, _ := NewWire(b)
			defer w.Close()
			f := pool(t, []byte{0})
			fds := make([]int, count)
			for i := range fds {
				fds[i] = int(f.Fd())
			}
			h := words(1, 8<<16)
			if count == 1 {
				h = words(1, 7<<16)
			}
			if _, _, e := a.WriteMsgUnix(h, syscall.UnixRights(fds...), nil); e != nil {
				t.Fatal(e)
			}
			if _, e := w.Read(); !errors.Is(e, ErrWire) {
				t.Fatal(e)
			}
			if len(w.fds) != 0 || !w.closed {
				t.Fatal("failed wire retained descriptors")
			}
		})
	}
}
func TestDispatcherActualUnixFDToImageAndIDRetirement(t *testing.T) {
	a, b := sockets(t)
	client, _ := NewWire(a)
	defer client.Close()
	server, _ := NewWire(b)
	d, e := NewDispatcher(server, fixtureCatalog(t))
	if e != nil {
		t.Fatal(e)
	}
	defer d.Close()
	pipeline, _ := NewSoftwarePipeline()
	defer pipeline.Close()
	surface, _ := NewToplevel(pipeline, 1)
	defer surface.Close()
	// The test-only handler drives the real SHM/pipeline state via a synthetic
	// catalog, not via a claimed Firefox-compatible Wayland shell.
	var p *SHMPool
	var buf *PoolBuffer
	var imageID uint64
	handler := func(r *Request) error {
		switch r.Method {
		case "get_registry", "bind":
			return nil
		case "create":
			f, e := r.TakeFD(0)
			if e != nil {
				return e
			}
			p, e = NewSHMPool(f, int32(r.Values[1].Word))
			if e != nil {
				return e
			}
			buf, e = p.CreateBuffer(r.Constructors[0].ID, 0, 1, 1, 4, XRGB8888)
			if e != nil {
				return e
			}
			_, e = surface.Commit(context.Background())
			if e != nil {
				return e
			}
			if e = surface.Configure(7); e != nil {
				return e
			}
			if e = surface.AckConfigure(7); e != nil {
				return e
			}
			if e = surface.Attach(buf); e != nil {
				return e
			}
			out, e := surface.Commit(context.Background())
			imageID = out.WindowID
			return e
		case "destroy":
			buf.Destroy()
			return nil
		default:
			return ErrProtocol
		}
	}
	send := func(m Message, files ...*os.File) {
		t.Helper()
		if e := client.Send(m, files); e != nil {
			t.Fatal(e)
		}
		if e := d.DispatchOne(handler); e != nil {
			t.Fatal(e)
		}
	}
	send(Message{Object: 1, Body: words(2)})
	send(Message{Object: 2, Body: bindarg("fixture_pool", 1, 3)})
	pixel := words(0x00123456)
	f := pool(t, pixel)
	send(Message{Object: 3, Body: words(4, 4)}, f)
	defer p.Destroy()
	defer buf.Destroy()
	frame, e := pipeline.Frame(imageID)
	if e != nil {
		t.Fatal(e)
	}
	defer frame.Release()
	out := make([]byte, 4)
	if _, e = frame.ReadAt(out, 0); e != nil || out[0] != 0x12 || out[1] != 0x34 || out[2] != 0x56 || out[3] != 255 {
		t.Fatal(out, e)
	}
	send(Message{Object: 4})
	ret, e := client.Read()
	if e != nil || ret.Object != 1 || ret.Opcode != 1 || binary.NativeEndian.Uint32(ret.Body) != 4 {
		t.Fatal(ret, e)
	}
	if _, ok := d.objects.Object(4); ok {
		t.Fatal("deleted ID still live")
	}
}
func TestDispatcherClosesUnclaimedDescriptorsOnHandlerError(t *testing.T) {
	a, b := sockets(t)
	client, _ := NewWire(a)
	defer client.Close()
	server, _ := NewWire(b)
	d, _ := NewDispatcher(server, fixtureCatalog(t))
	defer d.Close()
	pass := func(*Request) error { return nil }
	for _, m := range []Message{{Object: 1, Body: words(2)}, {Object: 2, Body: bindarg("fixture_pool", 1, 3)}} {
		if e := client.Send(m, nil); e != nil {
			t.Fatal(e)
		}
		if e := d.DispatchOne(pass); e != nil {
			t.Fatal(e)
		}
	}
	f := pool(t, []byte{0})
	if e := client.Send(Message{Object: 3, Body: words(1, 4)}, []*os.File{f}); e != nil {
		t.Fatal(e)
	}
	var owned *os.File
	e := d.DispatchOne(func(r *Request) error { owned = r.files[0]; return ErrProtocol })
	if !errors.Is(e, ErrProtocol) {
		t.Fatal(e)
	}
	if _, e = owned.Stat(); !errors.Is(e, os.ErrClosed) {
		t.Fatal("unclaimed FD not closed", e)
	}
}

func TestWaylandWireLateFDsPreserveByteAndFDOrder(t *testing.T) {
	a, b := sockets(t)
	w, err := NewWire(b)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	f := pool(t, []byte{11})
	g := pool(t, []byte{22})
	h := pool(t, []byte{33})
	defer f.Close()
	defer g.Close()
	defer h.Close()
	first := words(1, 12<<16|2, 7)
	second := words(9, 12<<16|3, 8)
	third := words(10, 12<<16|4, 9)
	if _, err := a.Write(first); err != nil {
		t.Fatal(err)
	}
	msg, err := w.Read()
	if err != nil || msg.Object != 1 || binary.NativeEndian.Uint32(msg.Body) != 7 {
		t.Fatal(msg, err)
	}
	if len(w.fds) != 0 {
		t.Fatal("unexpected early FD")
	}
	// Both FDs for the already complete first message arrive with later
	// bytes, one on each recvmsg; a third belongs to a later request.
	if _, _, err = a.WriteMsgUnix(second[:3], syscall.UnixRights(int(f.Fd())), nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err = a.WriteMsgUnix(append(append([]byte{}, second[3:]...), third[:5]...), syscall.UnixRights(int(g.Fd()), int(h.Fd())), nil); err != nil {
		t.Fatal(err)
	}
	check := func(n int, want ...byte) {
		t.Helper()
		fds, e := w.TakeFDs(n)
		if e != nil {
			t.Fatal(e)
		}
		for i, fd := range fds {
			defer fd.Close()
			var got [1]byte
			if _, e = fd.ReadAt(got[:], 0); e != nil || got[0] != want[i] {
				t.Fatal(got, e)
			}
			flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, fd.Fd(), syscall.F_GETFD, 0)
			if errno != 0 || flags&syscall.FD_CLOEXEC == 0 {
				t.Fatal("FD not CLOEXEC", errno)
			}
		}
	}
	check(2, 11, 22)
	msg, err = w.Read()
	if err != nil || msg.Object != 9 || msg.Opcode != 3 || binary.NativeEndian.Uint32(msg.Body) != 8 {
		t.Fatal(msg, err)
	}
	check(1, 33)
	if _, err = a.Write(third[5:]); err != nil {
		t.Fatal(err)
	}
	msg, err = w.Read()
	if err != nil || msg.Object != 10 || msg.Opcode != 4 || binary.NativeEndian.Uint32(msg.Body) != 9 {
		t.Fatal(msg, err)
	}
	check(0)
	if len(w.ahead) != 0 || len(w.fds) != 0 {
		t.Fatal("retained read-ahead or FDs")
	}
}

func TestWaylandWireLateFDLimitAndCleanup(t *testing.T) {
	for _, eof := range []bool{false, true} {
		t.Run(map[bool]string{false: "limit", true: "EOF"}[eof], func(t *testing.T) {
			a, b := sockets(t)
			w, _ := NewWire(b)
			defer w.Close()
			f := pool(t, []byte{11})
			defer f.Close()
			// One queued FD is insufficient for the current two-FD message.
			if _, _, err := a.WriteMsgUnix(words(1, 8<<16), syscall.UnixRights(int(f.Fd())), nil); err != nil {
				t.Fatal(err)
			}
			if _, err := w.Read(); err != nil {
				t.Fatal(err)
			}
			queued := w.fds[0]
			done := make(chan error, 1)
			go func() {
				if eof {
					done <- a.Close()
					return
				}
				_, err := a.Write(make([]byte, maxWaylandReadAhead))
				done <- err
			}()
			_, err := w.TakeFDs(2)
			if eof && !errors.Is(err, io.EOF) || !eof && !errors.Is(err, ErrWire) {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if !w.closed || len(w.fds) != 0 || w.ahead != nil || w.aheadStart != 0 {
				t.Fatal("failed receive retained state")
			}
			if _, err := queued.Stat(); !errors.Is(err, os.ErrClosed) {
				t.Fatal("FD leak", err)
			}
		})
	}
}
