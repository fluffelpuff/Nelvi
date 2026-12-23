//go:build linux

package nwc

import (
	"bytes"
	"encoding/binary"
	"errors"
	"nelvi.host/internal/services/native-runtime/common"
	"os"
	"testing"
	"time"
)

func windowActionFixture(t *testing.T) *Catalog {
	t.Helper()
	base := pointerFixture(t)
	var specs []InterfaceSpec
	u, i := Argument{Kind: UintArg}, Argument{Kind: IntArg}
	seat := Argument{Kind: ObjectArg, Interface: "wl_seat"}
	out := Argument{Kind: ObjectArg, Interface: "wl_output", Nullable: true}
	msg := func(name string, args ...Argument) MessageSpec { return MessageSpec{Name: name, Since: 1, Args: args} }
	for _, p := range base.interfaces {
		q := *p
		if q.Name == "xdg_toplevel" {
			q.Requests = append(append([]MessageSpec(nil), q.Requests...), msg("show_window_menu", seat, u, i, i), msg("move", seat, u), msg("resize", seat, u, u), msg("set_minimized"), msg("set_maximized"), msg("unset_maximized"), msg("set_fullscreen", out), msg("unset_fullscreen"))
		}
		specs = append(specs, q)
	}
	// The fixture only needs a valid object type for the nullable fullscreen output.
	if base.interfaces["wl_output"] == nil {
		specs = append(specs, InterfaceSpec{Name: "wl_output", Version: 1})
	}
	cat, e := NewCatalog(specs)
	if e != nil {
		t.Fatal(e)
	}
	return cat
}

func TestWindowActionsOverSocket(t *testing.T) {
	a, b := sockets(t)
	_ = a.SetDeadline(time.Now().Add(10 * time.Second))
	c, e := NewCoreClient(b, windowActionFixture(t))
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	wire, e := NewWire(a)
	if e != nil {
		t.Fatal(e)
	}
	defer wire.Close()
	send := func(id uint32, op uint16, body []byte, files ...*os.File) {
		t.Helper()
		if e := wire.Send(Message{Object: id, Opcode: op, Body: body}, files); e != nil {
			t.Fatal(e)
		}
		if e := c.DispatchOne(); e != nil {
			t.Fatalf("request %d/%d: %v", id, op, e)
		}
	}
	event := func(id uint32, op uint16) []byte {
		t.Helper()
		m, e := wire.Read()
		if e != nil || m.Object != id || m.Opcode != op {
			t.Fatalf("wanted %d/%d got %+v %v", id, op, m, e)
		}
		return m.Body
	}
	expect := func(id uint32, op uint16, want []byte) {
		t.Helper()
		if got := event(id, op); !bytes.Equal(got, want) {
			t.Fatalf("event %d/%d: %v != %v", id, op, got, want)
		}
	}
	for id, o := range map[uint32]Object{2: {ID: 2, Version: 4, Interface: "wl_compositor"}, 3: {ID: 3, Version: 1, Interface: "wl_shm"}, 7: {ID: 7, Version: 3, Interface: "xdg_wm_base"}, 30: {ID: 30, Version: 5, Interface: "wl_seat"}} {
		c.d.objects.live[id] = o
	}
	send(30, 0, words(31))
	send(30, 1, words(32))
	send(2, 0, words(5))
	send(7, 2, words(8, 5))
	send(8, 1, words(9))
	send(5, 6, nil)
	event(9, 0)
	send(8, 4, event(8, 0))
	f := pool(t, words(0xff0000, 0x0000ff, 0xff0000, 0x0000ff, 0xff0000, 0x0000ff, 0xff0000, 0x0000ff))
	send(3, 0, words(10, 32), f)
	send(10, 0, words(11, 0, 2, 2, 8, 1))
	send(10, 0, words(12, 0, 3, 2, 12, 1))
	send(10, 0, words(13, 0, 4, 2, 16, 1))
	send(5, 1, words(11, 0, 0))
	send(5, 6, nil)
	event(11, 0)
	root := c.surfaces[5]
	s := c.session
	wid := root.windowID
	const ep = 77
	check := func(rev uint64, want windowPresentation) {
		t.Helper()
		got, e := s.presentation(ep, wid, rev)
		if e != nil || got != want {
			t.Fatalf("presentation %+v want %+v (%v)", got, want, e)
		}
	}
	// Confirm configure states, using actual commit and optional buffer replacement.
	ack := func(body []byte, buffer uint32) {
		t.Helper()
		expect(9, 0, body)
		send(8, 4, event(8, 0))
		if buffer != 0 {
			send(5, 1, words(buffer, 0, 0))
		}
		send(5, 6, nil)
		if buffer != 0 {
			event(buffer, 0)
		}
	}
	if e = s.beginInputLease(ep); e != nil {
		t.Fatal(e)
	}
	if e = s.focusInput(ep, wid, 1); e != nil {
		t.Fatal(e)
	}
	ack(words(0, 0, 4, stateActivated), 0)
	check(1, windowPresentation{Activated: true})
	if !root.shellState.committed.activated {
		t.Fatal("activation not committed")
	}
	press := func(rev uint64) uint32 {
		t.Helper()
		if e := s.pointerMotion(ep, wid, rev, 128, 128); e != nil {
			t.Fatal(e)
		}
		event(31, 0)
		event(31, 5)
		if e := s.pointerButton(ep, wid, rev, 272, true); e != nil {
			t.Fatal(e)
		}
		serial := binary.NativeEndian.Uint32(event(31, 3))
		event(31, 5)
		return serial
	}
	consumeGrab := func() { t.Helper(); event(31, 3); event(31, 5); event(31, 1); event(31, 5) }
	// Move is an actual pointer-driven operation, not a frame resize.
	send(9, 6, words(30, 1234))
	if s.seat.shellGrab != nil {
		t.Fatal("forged move")
	}
	serial := press(1)
	send(9, 6, words(30, serial))
	consumeGrab()
	if e = s.pointerMotion(ep+1, wid, 1, 128+256, 128); !errors.Is(e, ErrInput) {
		t.Fatal("foreign motion")
	}
	if e = s.pointerMotion(ep, wid, 1, 128+10*256, 128+20*256); e != nil {
		t.Fatal(e)
	}
	check(1, windowPresentation{X: 10, Y: 20, Activated: true})
	if e = s.pointerButton(ep, wid, 1, 272, false); e != nil {
		t.Fatal(e)
	}
	send(9, 6, words(30, serial))
	if s.seat.shellGrab != nil {
		t.Fatal("reused serial")
	}
	// Left-edge resize anchors the opposite edge to the actual committed width.
	serial = press(1)
	send(9, 7, words(30, serial, 4))
	consumeGrab()
	ack(words(2, 2, 8, stateResizing, stateActivated), 0)
	if !root.shellState.committed.resizing {
		t.Fatal("resize state missing")
	}
	if e = s.pointerMotion(ep, wid, 1, 128-256, 128); e != nil {
		t.Fatal(e)
	}
	ack(words(3, 2, 8, stateResizing, stateActivated), 12)
	check(2, windowPresentation{X: 9, Y: 20, Activated: true, Resizing: true})
	if e = s.pointerButton(ep, wid, 1, 272, false); !errors.Is(e, ErrInput) {
		t.Fatal("stale geometry ended resize")
	}
	if e = s.pointerButton(ep, wid, 2, 272, false); e != nil {
		t.Fatal(e)
	}
	ack(words(3, 2, 4, stateActivated), 0)
	if root.shellState.committed.resizing {
		t.Fatal("resize state retained")
	}
	// A window menu request is single-use, scoped to the current lease and geometry.
	serial = press(2)
	send(9, 5, words(30, serial, 100, 100))
	m, e := s.takeWindowMenu(ep, wid, 2)
	if e != nil || m.X != 2 || m.Y != 1 {
		t.Fatalf("menu %+v %v", m, e)
	}
	if _, e = s.takeWindowMenu(ep, wid, 2); !errors.Is(e, ErrInput) {
		t.Fatal("menu replay")
	}
	if e = s.pointerButton(ep, wid, 2, 272, false); e != nil {
		t.Fatal(e)
	}
	event(31, 3)
	event(31, 5)
	// Minimize retains the exact mapped frame, but removes input authority.
	send(9, 8, nil)
	event(31, 1)
	event(31, 5)
	ack(words(3, 2, 0), 0)
	check(2, windowPresentation{X: 9, Y: 20, Minimized: true})
	if root.outputVisible() {
		t.Fatal("minimized output visible")
	}
	if l, e := s.pipeline.Frame(wid); e != nil {
		t.Fatal("minimize unmapped")
	} else {
		l.Release()
	}
	if e = s.focusInput(ep, wid, 2); !errors.Is(e, ErrInput) {
		t.Fatal("minimized focus")
	}
	if e = s.restoreWindow(ep, wid, 2); e != nil {
		t.Fatal(e)
	}
	if !root.outputVisible() {
		t.Fatal("restored output not visible")
	}
	check(2, windowPresentation{X: 9, Y: 20})
	// Fullscreen layered on maximized restores to maximized, then normal size
	// and position. Client may choose the actual buffer size independently.
	send(9, 9, nil)
	ack(words(common.DefaultOutputWidth, common.DefaultOutputHeight, 4, stateMaximized), 13)
	check(3, windowPresentation{Maximized: true})
	if e = s.setWindowMode(ep, wid, 3, true, true); e != nil {
		t.Fatal(e)
	}
	ack(words(common.DefaultOutputWidth, common.DefaultOutputHeight, 4, stateFullscreen), 0)
	check(3, windowPresentation{Fullscreen: true})
	if e = s.restoreWindow(ep, wid, 3); e != nil {
		t.Fatal(e)
	}
	ack(words(common.DefaultOutputWidth, common.DefaultOutputHeight, 4, stateMaximized), 0)
	if e = s.restoreWindow(ep, wid, 3); e != nil {
		t.Fatal(e)
	}
	ack(words(3, 2, 0), 12)
	check(4, windowPresentation{X: 9, Y: 20})
	if e = s.focusInput(ep, wid, 4); e != nil {
		t.Fatal(e)
	}
	ack(words(3, 2, 4, stateActivated), 0)
	// Touch move uses the same exclusive interaction and is fenced on blur.
	if e = s.touchDown(ep, wid, 4, 4, 128, 128); e != nil {
		t.Fatal(e)
	}
	ts := binary.NativeEndian.Uint32(event(32, 0))
	event(32, 3)
	send(9, 6, words(30, ts))
	event(32, 4)
	if e = s.touchMotion(ep, wid, 4, 4, 128+256, 128+256); e != nil {
		t.Fatal(e)
	}
	check(4, windowPresentation{X: 10, Y: 21, Activated: true})
	if e = s.blurInput(ep, wid, 4); e != nil {
		t.Fatal(e)
	}
	ack(words(3, 2, 0), 0)
	if s.seat.shellGrab != nil {
		t.Fatal("blur retained interaction")
	}
	if e = s.touchUp(ep, wid, 4, 4); !errors.Is(e, ErrInput) {
		t.Fatal("retired touch accepted")
	}
	if e = s.focusInput(ep, wid, 4); e != nil {
		t.Fatal(e)
	}
	ack(words(3, 2, 4, stateActivated), 0)
	var firstSerial []byte
	for j := 0; j < maxOutstandingConfigures; j++ {
		if e = s.resizeWindow(ep, wid, 4, 3, 2, 120); e != nil {
			t.Fatal(e)
		}
		expect(9, 0, words(3, 2, 4, stateActivated))
		serial := event(8, 0)
		if j == 0 {
			firstSerial = serial
		}
	}
	if e = s.blurInput(ep, wid, 4); e != nil {
		t.Fatal(e)
	}
	if !root.shellState.deferred || len(root.shellState.order) != maxOutstandingConfigures {
		t.Fatal("lost deferred deactivation")
	}
	send(8, 4, firstSerial)
	expect(9, 0, words(3, 2, 0))
	last := event(8, 0)
	if root.shellState.deferred || len(root.shellState.order) != maxOutstandingConfigures {
		t.Fatal("queue did not stay bounded")
	}
	send(8, 4, last)
	send(5, 6, nil)
	if root.shellState.committed.activated {
		t.Fatal("deactivation not committed")
	}
	if e = s.endInputLease(ep); e != nil {
		t.Fatal(e)
	}
	if _, e = s.presentation(ep, wid, 4); !errors.Is(e, ErrInput) {
		t.Fatal("retired epoch")
	}
}
