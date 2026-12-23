//go:build linux

package nwc

import (
	"bytes"
	"encoding/binary"
	"nelvi.host/internal/services/native-runtime/common"
	"os"
	"testing"
)

func TestPositionerConstraints(t *testing.T) {
	p := popupPositioner{width: 3, height: 2, anchorRect: common.Rect{X: 7, Y: 2, Width: 1, Height: 1}, anchor: 4, gravity: 4}
	bounds := common.Rect{Width: 10, Height: 10}
	if _, e := p.place(10, 10, bounds); e == nil {
		t.Fatal("unconstrained overflow accepted")
	}
	p.adjust = 4
	r, e := p.place(10, 10, bounds)
	if e != nil || r.X != 4 {
		t.Fatalf("flip %+v %v", r, e)
	}
	p.adjust = 1
	r, e = p.place(10, 10, bounds)
	if e != nil || r.X != 7 {
		t.Fatalf("slide %+v %v", r, e)
	}
	p.adjust = 16
	r, e = p.place(10, 10, bounds)
	if e != nil || r.X != 8 || r.Width != 2 {
		t.Fatalf("resize %+v %v", r, e)
	}
	p.adjust = 0
	p.offsetX = 50
	if _, e = p.place(10, 10, common.Rect{Width: 100, Height: 100}); e == nil {
		t.Fatal("detached popup accepted")
	}
	p.offsetX = 0
	p.anchorRect.X = -1
	if _, e = p.place(10, 10, bounds); e == nil {
		t.Fatal("invalid anchor")
	}
}

// Synthetic subset, never advertised as a production global.
func popupFixture(t *testing.T) *Catalog {
	t.Helper()
	base := subsurfaceFixture(t)
	specs := []InterfaceSpec{}
	a := func(k ArgKind) Argument { return Argument{Kind: k} }
	n := func(s string) Argument { return Argument{Kind: NewIDArg, Interface: s} }
	o := func(s string, nullable bool) Argument {
		return Argument{Kind: ObjectArg, Interface: s, Nullable: nullable}
	}
	m := func(s string, since uint32, d bool, args ...Argument) MessageSpec {
		return MessageSpec{Name: s, Since: since, Destructor: d, Args: args}
	}
	i, u := a(IntArg), a(UintArg)
	for _, p := range base.interfaces {
		q := *p
		switch q.Name {
		case "xdg_wm_base":
			q.Version = 3
			q.Requests = []MessageSpec{m("destroy", 1, true), m("create_positioner", 1, false, n("xdg_positioner")), m("get_xdg_surface", 1, false, n("xdg_surface"), o("wl_surface", false)), m("pong", 1, false, u)}
		case "xdg_surface":
			q.Version = 3
			q.Requests = []MessageSpec{m("destroy", 1, true), m("get_toplevel", 1, false, n("xdg_toplevel")), m("get_popup", 1, false, n("xdg_popup"), o("xdg_surface", true), o("xdg_positioner", false)), m("set_window_geometry", 1, false, i, i, i, i), m("ack_configure", 1, false, u)}
		case "xdg_toplevel":
			q.Version = 3
		}
		specs = append(specs, q)
	}
	specs = append(specs, InterfaceSpec{Name: "wl_seat", Version: 1}, InterfaceSpec{Name: "xdg_positioner", Version: 3, Requests: []MessageSpec{m("destroy", 1, true), m("set_size", 1, false, i, i), m("set_anchor_rect", 1, false, i, i, i, i), m("set_anchor", 1, false, u), m("set_gravity", 1, false, u), m("set_constraint_adjustment", 1, false, u), m("set_offset", 1, false, i, i), m("set_reactive", 3, false), m("set_parent_size", 3, false, i, i), m("set_parent_configure", 3, false, u)}}, InterfaceSpec{Name: "xdg_popup", Version: 3, Requests: []MessageSpec{m("destroy", 1, true), m("grab", 1, false, o("wl_seat", false), u), m("reposition", 3, false, o("xdg_positioner", false), u)}, Events: []MessageSpec{m("configure", 1, false, i, i, i, i), m("popup_done", 1, false), m("repositioned", 3, false, u)}})
	c, e := NewCatalog(specs)
	if e != nil {
		t.Fatal(e)
	}
	return c
}
func TestPopupDispatchComposition(t *testing.T) {
	a, b := sockets(t)
	c, e := NewCoreClient(b, popupFixture(t))
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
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
			t.Fatalf("%d/%d: %v", id, op, e)
		}
	}
	event := func(id uint32, op uint16) Message {
		t.Helper()
		m, e := w.Read()
		if e != nil || m.Object != id || m.Opcode != op {
			t.Fatalf("want %d/%d got %+v %v", id, op, m, e)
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
	send(4, 0, words(5))
	send(7, 2, words(8, 5))
	send(8, 1, words(9))
	send(5, 6, nil)
	event(9, 0)
	send(8, 4, event(8, 0).Body)
	f := pool(t, words(0xff0000, 0xff0000, 0x0000ff, 0xffff00))
	send(3, 0, words(10, 16), f)
	send(10, 0, words(11, 0, 2, 1, 8, 1))
	send(10, 0, words(12, 8, 1, 1, 4, 1))
	send(10, 0, words(13, 12, 1, 1, 4, 1))
	send(5, 1, words(11, 0, 0))
	send(5, 6, nil)
	event(11, 0)
	rootID := c.surfaces[5].windowID
	red, blue, yellow := []byte{255, 0, 0, 255}, []byte{0, 0, 255, 255}, []byte{255, 255, 0, 255}
	check := func(x int32, colors ...[]byte) {
		t.Helper()
		l, e := c.session.pipeline.Frame(rootID)
		if e != nil {
			t.Fatal(e)
		}
		defer l.Release()
		m, e := l.Metadata()
		if e != nil || m.Geometry.Canvas != (common.Rect{X: x, Width: uint32(len(colors)), Height: 1}) {
			t.Fatalf("geometry %+v %v", m.Geometry, e)
		}
		got := make([]byte, len(colors)*4)
		if _, e = l.ReadAt(got, 0); e != nil {
			t.Fatal(e)
		}
		if !bytes.Equal(got, bytes.Join(colors, nil)) {
			t.Fatalf("pixels %v", got)
		}
	}
	positioner := func(id, anchor, gravity uint32) {
		send(7, 1, words(id))
		send(id, 1, words(1, 1))
		send(id, 2, words(0, 0, 1, 1))
		send(id, 3, words(anchor))
		send(id, 4, words(gravity))
	}
	create := func(surface, shell, popup, parent, pos uint32) {
		send(4, 0, words(surface))
		send(7, 2, words(shell, surface))
		send(shell, 2, words(popup, parent, pos))
		send(surface, 6, nil)
		event(popup, 0)
		send(shell, 4, event(shell, 0).Body)
	}
	positioner(20, 3, 3)
	create(21, 22, 23, 8, 20)
	send(20, 0, nil)
	event(1, 1)
	send(21, 1, words(12, 0, 0))
	send(21, 6, nil)
	event(12, 0)
	check(-1, blue, red, red)
	positioner(24, 3, 3)
	create(25, 26, 27, 22, 24)
	send(25, 1, words(13, 0, 0))
	send(25, 6, nil)
	event(13, 0)
	check(-2, yellow, blue, red, red)
	send(27, 0, nil)
	event(1, 1)
	check(-1, blue, red, red)
	positioner(28, 4, 4)
	send(28, 6, words(1, 0))
	send(23, 2, words(28, 42))
	if binary.NativeEndian.Uint32(event(23, 2).Body) != 42 {
		t.Fatal("wrong token")
	}
	event(23, 0)
	ack := event(22, 0).Body
	check(-1, blue, red, red)
	send(22, 4, ack)
	check(-1, blue, red, red)
	send(21, 6, nil)
	check(0, red, red, blue)
	send(5, 1, words(0, 0, 0))
	send(5, 6, nil)
	event(23, 1)
	if _, e = c.session.pipeline.Frame(rootID); e == nil {
		t.Fatal("root still mapped")
	}
	if c.surfaces[21].source != nil || !c.popups[23].dismissed {
		t.Fatal("popup retained")
	}
	if e = c.Close(); e != nil {
		t.Fatal(e)
	}
	if c.session.pipeline.Used() != 0 {
		t.Fatal("leaked pixels")
	}
}

func TestPopupConfigureSerialConsumption(t *testing.T) {
	p := popupResource{pending: []popupConfigure{{1, common.Rect{Width: 1, Height: 1}}, {2, common.Rect{X: 1, Width: 1, Height: 1}}, {3, common.Rect{X: 2, Width: 1, Height: 1}}}}
	if e := p.ack(2); e != nil {
		t.Fatal(e)
	}
	if p.acked.X != 1 || p.current.Width != 0 || len(p.pending) != 1 {
		t.Fatal("ack advanced committed placement or retained old serial")
	}
	if e := p.ack(1); e == nil {
		t.Fatal("old serial accepted")
	}
	if e := p.ack(2); e == nil {
		t.Fatal("duplicate accepted")
	}
	if e := p.ack(3); e != nil {
		t.Fatal(e)
	}
}
