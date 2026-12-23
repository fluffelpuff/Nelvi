//go:build linux

package nwc

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"testing"
	"time"
)

// Deliberately synthetic engine to isolate the Wayland event/authority and FD
// path. This is not a keymap implementation or an XKB conformance test.
type fixtureKeyboard struct{ shift bool }

func (*fixtureKeyboard) keymap() []byte      { return []byte("transport-fixture\x00") }
func (*fixtureKeyboard) valid(k uint32) bool { return k == 30 || k == 42 }
func (k *fixtureKeyboard) update(v uint32, down bool) {
	if v == 42 {
		k.shift = down
	}
}
func (k *fixtureKeyboard) modifiers() [4]uint32 {
	if k.shift {
		return [4]uint32{1, 0, 0, 0}
	}
	return [4]uint32{}
}
func (*fixtureKeyboard) close() {}
func keyboardCursorFixture(t *testing.T) *Catalog {
	t.Helper()
	base := pointerFixture(t)
	var specs []InterfaceSpec
	u := Argument{Kind: UintArg}
	i := Argument{Kind: IntArg}
	surface := Argument{Kind: ObjectArg, Interface: "wl_surface"}
	m := func(name string, since uint32, d bool, args ...Argument) MessageSpec {
		return MessageSpec{Name: name, Since: since, Destructor: d, Args: args}
	}
	for _, p := range base.interfaces {
		q := *p
		switch q.Name {
		case "wl_seat":
			q.Requests = append(append([]MessageSpec(nil), q.Requests...), m("get_keyboard", 1, false, Argument{Kind: NewIDArg, Interface: "wl_keyboard"}))
		case "wl_pointer":
			q.Requests = append(append([]MessageSpec(nil), q.Requests...), m("set_cursor", 1, false, u, Argument{Kind: ObjectArg, Interface: "wl_surface", Nullable: true}, i, i))
		}
		specs = append(specs, q)
	}
	specs = append(specs, InterfaceSpec{Name: "wl_keyboard", Version: 5, Requests: []MessageSpec{m("release", 3, true)}, Events: []MessageSpec{m("keymap", 1, false, u, Argument{Kind: FDArg}, u), m("enter", 1, false, u, surface, Argument{Kind: ArrayArg}), m("leave", 1, false, u, surface), m("key", 1, false, u, u, u, u), m("modifiers", 1, false, u, u, u, u, u), m("repeat_info", 4, false, i, i)}})
	specs = append(specs, InterfaceSpec{Name: "wp_cursor_shape_manager_v1", Version: 1, Requests: []MessageSpec{m("destroy", 1, true), m("get_pointer", 1, false, Argument{Kind: NewIDArg, Interface: "wp_cursor_shape_device_v1"}, Argument{Kind: ObjectArg, Interface: "wl_pointer"})}}, InterfaceSpec{Name: "wp_cursor_shape_device_v1", Version: 1, Requests: []MessageSpec{m("destroy", 1, true), m("set_shape", 1, false, u, u)}})
	c, e := NewCatalog(specs)
	if e != nil {
		t.Fatal(e)
	}
	return c
}
func TestKeyboardCursorTransport(t *testing.T) {
	a, b := sockets(t)
	_ = a.SetDeadline(time.Now().Add(5 * time.Second))
	c, e := NewCoreClient(b, keyboardCursorFixture(t))
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if c.session.keyboard != nil {
		c.session.keyboard.close()
	}
	k := &fixtureKeyboard{}
	c.session.keyboard = k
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
		if e := c.DispatchOne(); e != nil {
			t.Fatalf("request %d/%d: %v", id, op, e)
		}
	}
	event := func(id uint32, op uint16) Message {
		t.Helper()
		m, e := w.Read()
		if e != nil || m.Object != id || m.Opcode != op {
			t.Fatalf("expected %d/%d got %+v %v", id, op, m, e)
		}
		return m
	}
	bind := func(global, version, id uint32, name string) {
		send(2, 0, append(words(global), append(strarg(name), words(version, id)...)...))
	}
	send(1, 1, words(2))
	event(2, 0)
	event(2, 0)
	event(2, 0)
	bind(1, 1, 3, "wl_shm")
	event(3, 0)
	event(3, 0)
	bind(2, 4, 4, "wl_compositor")
	c.d.objects.live[7] = Object{ID: 7, Version: 3, Interface: "xdg_wm_base"}
	c.d.objects.live[30] = Object{ID: 30, Version: 5, Interface: "wl_seat"}
	send(30, 0, words(31))
	send(30, 2, words(32))
	km := event(32, 0)
	fds, e := w.TakeFDs(1)
	if e != nil {
		t.Fatal(e)
	}
	data, e := io.ReadAll(fds[0])
	if e != nil || string(data) != string(k.keymap()) || binary.NativeEndian.Uint32(km.Body[4:]) != uint32(len(data)) {
		t.Fatalf("keymap FD %q %v", data, e)
	}
	if _, e = fds[0].WriteAt([]byte("X"), 0); e == nil {
		t.Fatal("keymap writable")
	}
	_ = fds[0].Close()
	event(32, 5)
	send(4, 0, words(5))
	send(7, 2, words(8, 5))
	send(8, 1, words(9))
	send(5, 6, nil)
	event(9, 0)
	send(8, 4, event(8, 0).Body)
	f := pool(t, words(0xff0000, 0x0000ff, 0x00ff00, 0x0000ff))
	send(3, 0, words(10, 16), f)
	send(10, 0, words(11, 0, 2, 1, 8, 1))
	send(10, 0, words(12, 8, 2, 1, 8, 1))
	send(5, 1, words(11, 0, 0))
	send(5, 6, nil)
	event(11, 0)
	wid := c.surfaces[5].windowID
	const ep = 17
	if e = c.session.beginInputLease(ep); e != nil {
		t.Fatal(e)
	}
	if e = c.session.focusInput(ep, wid, 1); e != nil {
		t.Fatal(e)
	}
	event(32, 1)
	event(32, 4)
	event(9, 0)
	event(8, 0)
	if e = c.session.keyboardKey(ep+1, wid, 1, 42, true); !errors.Is(e, ErrInput) {
		t.Fatal("foreign keyboard epoch", e)
	}
	if e = c.session.keyboardKey(ep, wid, 1, 42, true); e != nil {
		t.Fatal(e)
	}
	event(32, 3)
	mod := event(32, 4)
	if binary.NativeEndian.Uint32(mod.Body[4:]) != 1 {
		t.Fatal("missing shift")
	}
	if e = c.session.keyboardKey(ep, wid, 1, 42, true); !errors.Is(e, ErrInput) {
		t.Fatal("duplicate key accepted", e)
	}
	if e = c.session.pointerMotion(ep, wid, 1, 64, 64); e != nil {
		t.Fatal(e)
	}
	en := event(31, 0)
	event(31, 5)
	serial := binary.NativeEndian.Uint32(en.Body)
	send(4, 0, words(13))
	send(31, 1, words(serial+1, 13, 1, 0))
	if c.surfaces[13].cursorRole {
		t.Fatal("stale serial assigned cursor role")
	}
	send(31, 1, words(serial, 13, 1, 0))
	send(13, 1, words(12, 0, 0))
	send(13, 6, nil)
	event(12, 0)
	l, hx, hy, hidden, shape, e := c.session.cursorFrame(ep, wid, 1)
	if e != nil || l == nil || hidden || shape != 0 || hx != 1 || hy != 0 {
		t.Fatalf("cursor %v %d %d %v", l, hx, hy, e)
	}
	pixels := make([]byte, 8)
	if _, e = l.ReadAt(pixels, 0); e != nil || string(pixels) != string([]byte{0, 255, 0, 255, 0, 0, 255, 255}) {
		t.Fatalf("cursor pixels %v %v", pixels, e)
	}
	_ = l.Release()
	send(31, 1, words(serial, 0, 0, 0))
	l, _, _, hidden, shape, e = c.session.cursorFrame(ep, wid, 1)
	if e != nil || l != nil || !hidden || shape != 0 {
		t.Fatal("cursor not hidden", e)
	}
	c.d.objects.live[40] = Object{ID: 40, Version: 1, Interface: "wp_cursor_shape_manager_v1"}
	send(40, 1, words(41, 31))
	send(41, 1, words(serial+1, 4))
	l, _, _, hidden, shape, e = c.session.cursorFrame(ep, wid, 1)
	if e != nil || l != nil || !hidden || shape != 0 {
		t.Fatal("stale shape serial changed cursor", e)
	}
	send(41, 1, words(serial, 4))
	l, _, _, hidden, shape, e = c.session.cursorFrame(ep, wid, 1)
	if e != nil || l != nil || hidden || shape != 4 {
		t.Fatal("standard cursor not selected", e)
	}
	if e = c.session.endInputLease(ep); e != nil {
		t.Fatal(e)
	}
	up := event(32, 3)
	if binary.NativeEndian.Uint32(up.Body[12:]) != 0 || k.shift {
		t.Fatal("held key not released")
	}
	event(32, 4)
	event(32, 2)
	event(31, 1)
	event(31, 5)
	if e = c.session.keyboardKey(ep, wid, 1, 30, true); !errors.Is(e, ErrInput) {
		t.Fatal("retired lease", e)
	}
}
