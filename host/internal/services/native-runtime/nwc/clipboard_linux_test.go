//go:build linux

package nwc

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// Synthetic fixture only, not a production catalog or XML-conformance proof.
func selectionFixture(t *testing.T) *Catalog {
	t.Helper()
	base := keyboardCursorFixture(t)
	var specs []InterfaceSpec
	for _, p := range base.interfaces {
		specs = append(specs, *p)
	}
	arg := func(k ArgKind) Argument { return Argument{Kind: k} }
	obj := func(iface string, nullable bool) Argument {
		return Argument{Kind: ObjectArg, Interface: iface, Nullable: nullable}
	}
	newID := func(iface string) Argument { return Argument{Kind: NewIDArg, Interface: iface} }
	msg := func(name string, since uint32, d bool, args ...Argument) MessageSpec {
		return MessageSpec{Name: name, Since: since, Destructor: d, Args: args}
	}
	u, st, fd, fx := arg(UintArg), arg(StringArg), arg(FDArg), arg(FixedArg)
	nullableString := Argument{Kind: StringArg, Nullable: true}
	specs = append(specs,
		InterfaceSpec{Name: "wl_data_device_manager", Version: 3, Requests: []MessageSpec{msg("create_data_source", 1, false, newID("wl_data_source")), msg("get_data_device", 1, false, newID("wl_data_device"), obj("wl_seat", false))}},
		InterfaceSpec{Name: "wl_data_source", Version: 3, Requests: []MessageSpec{msg("offer", 1, false, st), msg("destroy", 1, true), msg("set_actions", 3, false, u)}, Events: []MessageSpec{msg("target", 1, false, nullableString), msg("send", 1, false, st, fd), msg("cancelled", 1, false), msg("dnd_drop_performed", 3, false), msg("dnd_finished", 3, false), msg("action", 3, false, u)}},
		InterfaceSpec{Name: "wl_data_device", Version: 3, Requests: []MessageSpec{msg("start_drag", 1, false, obj("wl_data_source", true), obj("wl_surface", false), obj("wl_surface", true), u), msg("set_selection", 1, false, obj("wl_data_source", true), u), msg("release", 2, true)}, Events: []MessageSpec{msg("data_offer", 1, false, newID("wl_data_offer")), msg("enter", 1, false, u, obj("wl_surface", false), fx, fx, obj("wl_data_offer", true)), msg("leave", 1, false), msg("motion", 1, false, u, fx, fx), msg("drop", 1, false), msg("selection", 1, false, obj("wl_data_offer", true))}},
		InterfaceSpec{Name: "wl_data_offer", Version: 3, Requests: []MessageSpec{msg("accept", 1, false, u, nullableString), msg("receive", 1, false, st, fd), msg("destroy", 1, true), msg("finish", 3, false), msg("set_actions", 3, false, u, u)}, Events: []MessageSpec{msg("offer", 1, false, st), msg("source_actions", 3, false, u), msg("action", 3, false, u)}})
	c, e := NewCatalog(specs)
	if e != nil {
		t.Fatal(e)
	}
	return c
}

func TestSelectionTwoClients(t *testing.T) {
	s, e := newSurfaceSession()
	if e != nil {
		t.Fatal(e)
	}
	defer s.close()
	if s.keyboard != nil {
		s.keyboard.close()
	}
	s.keyboard = &fixtureKeyboard{}
	cat := selectionFixture(t)
	type peer struct {
		c    *CoreClient
		w    *Wire
		root *surfaceResource
	}
	newPeer := func() peer {
		a, b := sockets(t)
		_ = a.SetDeadline(time.Now().Add(10 * time.Second))
		c, e := newCoreClient(b, cat, s)
		if e != nil {
			t.Fatal(e)
		}
		w, e := NewWire(a)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { w.Close() })
		c.d.objects.live[20] = Object{ID: 20, Version: 3, Interface: "wl_data_device_manager"}
		c.d.objects.live[21] = Object{ID: 21, Version: 5, Interface: "wl_seat"}
		return peer{c: c, w: w}
	}
	a, b := newPeer(), newPeer()
	// Explicit teardown before the shared session closes.
	defer a.c.Close()
	defer b.c.Close()
	send := func(p peer, id uint32, op uint16, body []byte, files ...*os.File) {
		t.Helper()
		if e := p.w.Send(Message{Object: id, Opcode: op, Body: body}, files); e != nil {
			t.Fatal(e)
		}
		if e := p.c.DispatchOne(); e != nil {
			t.Fatalf("request %d/%d: %v", id, op, e)
		}
	}
	event := func(p peer, id uint32, op uint16) Message {
		t.Helper()
		m, e := p.w.Read()
		if e != nil || m.Object != id || m.Opcode != op {
			t.Fatalf("expected %d/%d got %+v %v", id, op, m, e)
		}
		return m
	}
	mapRoot := func(p *peer) {
		// Use the real root pipeline through the admitted internal shell and SHM.
		p.c.d.objects.live[2] = Object{ID: 2, Version: 4, Interface: "wl_compositor"}
		p.c.d.objects.live[3] = Object{ID: 3, Version: 1, Interface: "wl_shm"}
		p.c.d.objects.live[7] = Object{ID: 7, Version: 3, Interface: "xdg_wm_base"}
		send(*p, 2, 0, words(5))
		send(*p, 7, 2, words(8, 5))
		send(*p, 8, 1, words(9))
		send(*p, 5, 6, nil)
		event(*p, 9, 0)
		send(*p, 8, 4, event(*p, 8, 0).Body)
		f := pool(t, words(0xff0000, 0x0000ff))
		send(*p, 3, 0, words(10, 8), f)
		send(*p, 10, 0, words(11, 0, 2, 1, 8, 1))
		send(*p, 5, 1, words(11, 0, 0))
		send(*p, 5, 6, nil)
		event(*p, 11, 0)
		p.root = p.c.surfaces[5]
		send(*p, 20, 1, words(22, 21))
	}
	mapRoot(&a)
	mapRoot(&b)
	const epoch = 91
	if e = s.beginInputLease(epoch); e != nil {
		t.Fatal(e)
	}
	if e = s.focusInput(epoch, a.root.windowID, 1); e != nil {
		t.Fatal(e)
	}
	if m := event(a, 22, 5); !bytes.Equal(m.Body, words(0)) {
		t.Fatal("expected empty selection")
	}
	event(a, 9, 0)
	event(a, 8, 0)
	send(a, 20, 0, words(23))
	send(a, 23, 0, strarg("text/plain"))
	send(a, 22, 1, words(23, 666))
	if s.selection.source != nil {
		t.Fatal("forged serial accepted")
	}
	// Register a test-only keyboard object; key events now travel through actual
	// authorization and protocol dispatch, not a fabricated selection token.
	a.c.d.objects.live[24] = Object{ID: 24, Version: 5, Interface: "wl_keyboard"}
	a.c.keyboards[24] = true
	if e = s.keyboardKey(epoch, a.root.windowID, 1, 30, true); e != nil {
		t.Fatal(e)
	}
	serial := binary.NativeEndian.Uint32(event(a, 24, 3).Body)
	send(a, 22, 1, words(23, serial))
	offerA := binary.NativeEndian.Uint32(event(a, 22, 0).Body)
	event(a, offerA, 0)
	event(a, 22, 5)
	if offerA < serverIDStart {
		t.Fatal("offer not server allocated")
	}
	if e = s.focusInput(epoch, b.root.windowID, 1); e != nil {
		t.Fatal(e)
	}
	// Focus change releases A's held key and sends leave; B receives the same
	// selection with a connection-local server object ID.
	event(a, 24, 3)
	event(a, 24, 4)
	event(a, 24, 2)
	event(a, 9, 0)
	event(a, 8, 0)
	offerB := binary.NativeEndian.Uint32(event(b, 22, 0).Body)
	event(b, offerB, 0)
	event(b, 22, 5)
	event(b, 9, 0)
	event(b, 8, 0)
	if offerB < serverIDStart {
		t.Fatal("offer not server allocated")
	}
	rd, wr, e := os.Pipe()
	if e != nil {
		t.Fatal(e)
	}
	defer rd.Close()
	send(b, offerB, 1, strarg("text/plain"), wr)
	wr.Close()
	event(a, 23, 1)
	fds, e := a.w.TakeFDs(1)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = fds[0].Write([]byte("Nelvi selection")); e != nil {
		t.Fatal(e)
	}
	fds[0].Close()
	_ = rd.SetReadDeadline(time.Now().Add(2 * time.Second))
	payload, e := io.ReadAll(rd)
	if e != nil || string(payload) != "Nelvi selection" {
		t.Fatal(string(payload), e)
	}
	// Stale A offer and unoffered MIME never forward a send event; the
	// destination sees EOF because its descriptor was released.
	for _, tc := range []struct {
		p    peer
		id   uint32
		mime string
	}{{a, offerA, "text/plain"}, {b, offerB, "text/html"}} {
		r, w, e := os.Pipe()
		if e != nil {
			t.Fatal(e)
		}
		send(tc.p, tc.id, 1, strarg(tc.mime), w)
		w.Close()
		_ = r.SetReadDeadline(time.Now().Add(time.Second))
		v, e := io.ReadAll(r)
		r.Close()
		if e != nil || len(v) != 0 {
			t.Fatal("unauthorized transfer", e)
		}
	}
	var readers, sourceWriters []*os.File
	for i := 0; i < maxSelectionTransfers; i++ {
		r, w, e := os.Pipe()
		if e != nil {
			t.Fatal(e)
		}
		readers = append(readers, r)
		defer r.Close()
		send(b, offerB, 1, strarg("text/plain"), w)
		w.Close()
		event(a, 23, 1)
		fds, e := a.w.TakeFDs(1)
		if e != nil {
			t.Fatal(e)
		}
		sourceWriters = append(sourceWriters, fds[0])
		defer fds[0].Close()
	}
	if len(s.selection.transfers) != maxSelectionTransfers {
		t.Fatal("wrong concurrent transfer count")
	}
	r5, w5, e := os.Pipe()
	if e != nil {
		t.Fatal(e)
	}
	defer r5.Close()
	send(b, offerB, 1, strarg("text/plain"), w5)
	w5.Close()
	_ = r5.SetReadDeadline(time.Now().Add(time.Second))
	v5, e := io.ReadAll(r5)
	if e != nil || len(v5) != 0 {
		t.Fatal("fifth transfer not rejected", e)
	}
	if e = s.focusInput(epoch, a.root.windowID, 1); e != nil {
		t.Fatal(e)
	}
	newOfferA := binary.NativeEndian.Uint32(event(a, 22, 0).Body)
	event(a, newOfferA, 0)
	event(a, 22, 5)
	event(a, 24, 1)
	event(a, 24, 4)
	event(a, 9, 0)
	event(a, 8, 0)
	event(b, 9, 0)
	event(b, 8, 0)
	if newOfferA == offerA {
		t.Fatal("retired offer ID reused")
	}
	for _, r := range readers {
		_ = r.SetReadDeadline(time.Now().Add(time.Second))
		v, e := io.ReadAll(r)
		if e != nil || len(v) != 0 {
			t.Fatal("focus change failed to close transfer", e)
		}
	}
	if len(s.selection.transfers) != 0 {
		t.Fatal("cancelled workers retained")
	}
	for _, w := range sourceWriters {
		w.Close()
	}
	send(b, offerB, 2, nil)
	if _, ok := b.c.d.objects.Object(offerB); ok {
		t.Fatal("server offer retained")
	}
	if e = s.endInputLease(epoch); e != nil {
		t.Fatal(e)
	}
	event(a, 24, 4)
	event(a, 24, 2)
	event(a, 9, 0)
	event(a, 8, 0)
	event(a, 23, 2)
	if s.selection.source != nil || s.selection.focus != nil {
		t.Fatal("selection survived epoch")
	}
}

func TestSelectionRelayLimits(t *testing.T) {
	for _, size := range []int{1024, maxSelectionBytes, maxSelectionBytes + 1} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			srcR, srcW, e := os.Pipe()
			if e != nil {
				t.Fatal(e)
			}
			defer srcR.Close()
			defer srcW.Close()
			destR, destW, e := os.Pipe()
			if e != nil {
				t.Fatal(e)
			}
			defer destR.Close()
			defer destW.Close()
			out, e := selectionPipe(destW)
			if e != nil {
				t.Fatal(e)
			}
			destW.Close()
			in := int(srcR.Fd())
			if e = syscall.SetNonblock(in, true); e != nil {
				t.Fatal(e)
			}
			ctx, cancel := context.WithTimeout(context.Background(), selectionTimeout)
			defer cancel()
			done := make(chan struct{})
			go func() { defer close(done); defer syscall.Close(out); relaySelection(ctx, in, out) }()
			go func() { _, _ = srcW.Write(bytes.Repeat([]byte{0x5a}, size)); srcW.Close() }()
			_ = destR.SetReadDeadline(time.Now().Add(6 * time.Second))
			v, e := io.ReadAll(destR)
			<-done
			want := size
			if size > maxSelectionBytes {
				want = 0
			}
			if e != nil || len(v) != want {
				t.Fatalf("size %d: delivered %d, want %d: %v", size, len(v), want, e)
			}
		})
	}
	f, e := os.CreateTemp(t.TempDir(), "not-pipe")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	if fd, e := selectionPipe(f); e == nil {
		syscall.Close(fd)
		t.Fatal("regular file accepted")
	}
}

func TestSelectionRelayDeadline(t *testing.T) {
	srcR, srcW, e := os.Pipe()
	if e != nil {
		t.Fatal(e)
	}
	defer srcR.Close()
	defer srcW.Close()
	dstR, dstW, e := os.Pipe()
	if e != nil {
		t.Fatal(e)
	}
	defer dstR.Close()
	defer dstW.Close()
	out, e := selectionPipe(dstW)
	if e != nil {
		t.Fatal(e)
	}
	dstW.Close()
	in := int(srcR.Fd())
	if e = syscall.SetNonblock(in, true); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), selectionTimeout)
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); defer syscall.Close(out); relaySelection(ctx, in, out) }()
	select {
	case <-done:
	case <-time.After(selectionTimeout + time.Second):
		t.Fatal("transfer timeout failed")
	}
	_ = dstR.SetReadDeadline(time.Now().Add(time.Second))
	v, e := io.ReadAll(dstR)
	if e != nil || len(v) != 0 {
		t.Fatal("deadline leaked destination", e)
	}
}
