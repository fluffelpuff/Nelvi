//go:build linux

package nwc

import (
	"encoding/binary"
	"errors"
	"os"
	"testing"
	"time"

	"nelvi.host/internal/services/native-runtime/common"
)

func pointerFixture(t *testing.T) *Catalog {
	t.Helper()
	base := popupFixture(t)
	var specs []InterfaceSpec
	for _, p := range base.interfaces {
		if p.Name != "wl_seat" {
			specs = append(specs, *p)
		}
	}
	m := func(name string, since uint32, d bool, args ...Argument) MessageSpec {
		return MessageSpec{Name: name, Since: since, Destructor: d, Args: args}
	}
	u, f := Argument{Kind: UintArg}, Argument{Kind: FixedArg}
	surf := Argument{Kind: ObjectArg, Interface: "wl_surface"}
	i := Argument{Kind: IntArg}
	specs = append(specs, InterfaceSpec{Name: "wl_seat", Version: 5, Requests: []MessageSpec{m("get_pointer", 1, false, Argument{Kind: NewIDArg, Interface: "wl_pointer"}), m("get_touch", 1, false, Argument{Kind: NewIDArg, Interface: "wl_touch"})}}, InterfaceSpec{Name: "wl_pointer", Version: 5, Requests: []MessageSpec{m("release", 3, true)}, Events: []MessageSpec{m("enter", 1, false, u, surf, f, f), m("leave", 1, false, u, surf), m("motion", 1, false, u, f, f), m("button", 1, false, u, u, u, u), m("axis", 1, false, u, u, f), m("frame", 5, false), m("axis_source", 5, false, u)}}, InterfaceSpec{Name: "wl_touch", Version: 5, Requests: []MessageSpec{m("release", 3, true)}, Events: []MessageSpec{m("down", 1, false, u, u, surf, i, f, f), m("up", 1, false, u, u, i), m("motion", 1, false, u, i, f, f), m("frame", 1, false), m("cancel", 1, false)}})
	c, e := NewCatalog(specs)
	if e != nil {
		t.Fatal(e)
	}
	return c
}

func TestPointerDispatchAndPopupGrab(t *testing.T) {
	a, b := sockets(t)
	_ = a.SetDeadline(time.Now().Add(5 * time.Second))
	c, e := NewCoreClient(b, pointerFixture(t))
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
	event(2, 0) // no seat or XDG global
	bind(1, 1, 3, "wl_shm")
	event(3, 0)
	event(3, 0)
	bind(2, 4, 4, "wl_compositor")
	c.d.objects.live[7] = Object{ID: 7, Version: 3, Interface: "xdg_wm_base"}
	c.d.objects.live[30] = Object{ID: 30, Version: 5, Interface: "wl_seat"}
	send(30, 0, words(31))
	send(30, 1, words(32))
	send(4, 0, words(5))
	send(7, 2, words(8, 5))
	send(8, 1, words(9))
	send(5, 6, nil)
	event(9, 0)
	send(8, 4, event(8, 0).Body)
	f := pool(t, words(0xff0000, 0xff0000, 0x0000ff))
	send(3, 0, words(10, 12), f)
	send(10, 0, words(11, 0, 2, 1, 8, 1))
	send(10, 0, words(12, 8, 1, 1, 4, 1))
	send(5, 1, words(11, 0, 0))
	send(5, 6, nil)
	event(11, 0)
	root := c.surfaces[5]
	wid := root.windowID
	const epoch = 17
	if e = c.session.pointerMotion(epoch, wid, 1, 0, 0); !errors.Is(e, ErrInput) {
		t.Fatal("input admitted without lease", e)
	}
	if e = c.session.beginInputLease(epoch); e != nil {
		t.Fatal(e)
	}
	if e = c.session.beginInputLease(18); !errors.Is(e, ErrInput) {
		t.Fatal("parallel lease", e)
	}
	if e = c.session.focusInput(epoch, wid, 1); e != nil {
		t.Fatal(e)
	}
	event(9, 0)
	event(8, 0)
	if e = c.session.touchDown(epoch, wid, 1, 7, 128, 64); e != nil {
		t.Fatal(e)
	}
	dn := event(32, 0)
	event(32, 3)
	if binary.NativeEndian.Uint32(dn.Body[8:]) != 5 || binary.NativeEndian.Uint32(dn.Body[12:]) != 7 {
		t.Fatal("wrong touch target")
	}
	if e = c.session.touchDown(epoch, wid, 1, 7, 128, 64); !errors.Is(e, ErrInput) {
		t.Fatal("duplicate touch accepted", e)
	}
	if e = c.session.touchMotion(epoch, wid, 1, 7, 512, 256); e != nil {
		t.Fatal(e)
	}
	event(32, 2)
	event(32, 3)
	// Late binding must not produce an orphaned motion or up on a new resource.
	send(30, 1, words(33))
	if e = c.session.touchUp(epoch, wid, 1, 7); e != nil {
		t.Fatal(e)
	}
	event(32, 1)
	event(32, 3)
	if e = c.session.touchUp(epoch, wid, 1, 7); !errors.Is(e, ErrInput) {
		t.Fatal("unknown contact accepted", e)
	}
	send(33, 0, nil)
	event(1, 1)
	for j := uint32(0); j < maxSeatTouches; j++ {
		if e = c.session.touchDown(epoch, wid, 1, j, 64, 64); e != nil {
			t.Fatal(e)
		}
		event(32, 0)
		event(32, 3)
	}
	if e = c.session.touchDown(epoch, wid, 1, maxSeatTouches, 64, 64); !errors.Is(e, ErrInput) {
		t.Fatal("touch count exceeded", e)
	}
	if e = c.session.touchCancel(epoch, wid, 1); e != nil {
		t.Fatal(e)
	}
	event(32, 4)
	if e = c.session.pointerButton(epoch, wid, 1, 272, true); !errors.Is(e, ErrInput) {
		t.Fatal("button before position", e)
	}
	if e = c.session.pointerMotion(18, wid, 1, 0, 0); !errors.Is(e, ErrInput) {
		t.Fatal("stale epoch", e)
	}
	if e = c.session.pointerMotion(epoch, wid+1, 1, 0, 0); !errors.Is(e, ErrInput) {
		t.Fatal("foreign window", e)
	}
	if e = c.session.pointerMotion(epoch, wid, 2, 0, 0); !errors.Is(e, ErrInput) {
		t.Fatal("stale revision", e)
	}
	if e = c.session.pointerMotion(epoch, wid, 1, 128, 64); e != nil {
		t.Fatal(e)
	}
	ent := event(31, 0)
	event(31, 5)
	if binary.NativeEndian.Uint32(ent.Body[4:]) != 5 {
		t.Fatal("wrong pointer target")
	}
	if e = c.session.pointerAxis(epoch, wid, 1, -256, 512); e != nil {
		t.Fatal(e)
	}
	event(31, 6)
	event(31, 4)
	event(31, 4)
	event(31, 5)
	if e = c.session.pointerButton(epoch, wid, 1, 273, true); e != nil {
		t.Fatal(e)
	}
	event(31, 3)
	event(31, 5)
	if e = c.session.pointerButton(epoch, wid, 1, 273, false); e != nil {
		t.Fatal(e)
	}
	serial := binary.NativeEndian.Uint32(event(31, 3).Body)
	event(31, 5)
	// The grabbed popup extends one logical pixel to the left of the root.
	send(7, 1, words(20))
	send(20, 1, words(1, 1))
	send(20, 2, words(0, 0, 1, 1))
	send(20, 3, words(3))
	send(20, 4, words(3))
	send(4, 0, words(21))
	send(7, 2, words(22, 21))
	send(22, 2, words(23, 8, 20))
	send(23, 1, words(30, serial))
	if c.session.seat.grab != c.popups[23] || c.session.seat.pressSerial != 0 {
		t.Fatal("grab not installed or serial not consumed")
	}
	send(21, 6, nil)
	event(23, 0)
	send(22, 4, event(22, 0).Body)
	send(21, 1, words(12, 0, 0))
	send(21, 6, nil)
	event(12, 0)
	event(31, 1)
	event(31, 5)
	if c.session.seat.grab != c.popups[23] || c.session.seat.revision != 2 {
		t.Fatal("grab lost on canvas expansion")
	}
	if e = c.session.pointerMotion(epoch, wid, 1, -128, 0); !errors.Is(e, ErrInput) {
		t.Fatal("old geometry accepted", e)
	}
	if e = c.session.pointerMotion(epoch, wid, 2, -128, 128); e != nil {
		t.Fatal(e)
	}
	ent = event(31, 0)
	event(31, 5)
	if binary.NativeEndian.Uint32(ent.Body[4:]) != 21 || binary.NativeEndian.Uint32(ent.Body[8:]) != 128 {
		t.Fatal("negative canvas position not mapped to popup-local coordinates")
	}
	if e = c.session.pointerMotion(epoch, wid, 2, 128, 128); e != nil {
		t.Fatal(e)
	}
	event(31, 1)
	event(31, 5)
	event(31, 0)
	event(31, 5)
	// The outside click is consumed by dismissal, not delivered to the root.
	if e = c.session.pointerButton(epoch, wid, 2, 272, true); e != nil {
		t.Fatal(e)
	}
	event(31, 1)
	event(31, 5)
	event(23, 1)
	if !c.popups[23].dismissed || c.session.seat.grab != nil {
		t.Fatal("outside click did not dismiss")
	}
	l, e := c.session.pipeline.Frame(wid)
	if e != nil {
		t.Fatal(e)
	}
	meta, e := l.Metadata()
	_ = l.Release()
	if e != nil || meta.Geometry.Revision != 3 {
		t.Fatal("dismissal did not publish updated frame", meta, e)
	}
	// This is the private manager boundary, so an explicit new focus operation
	// must synchronize the changed descriptor before accepting more input.
	if e = c.session.focusInput(epoch, wid, 3); e != nil {
		t.Fatal(e)
	}
	if e = c.session.pointerMotion(epoch, wid, 3, 64, 64); e != nil {
		t.Fatal(e)
	}
	event(31, 0)
	event(31, 5)
	if e = c.session.pointerButton(epoch, wid, 3, 272, true); e != nil {
		t.Fatal(e)
	}
	event(31, 3)
	event(31, 5)
	if e = c.session.touchDown(epoch, wid, 3, 44, 64, 64); e != nil {
		t.Fatal(e)
	}
	event(32, 0)
	event(32, 3)
	if e = c.session.endInputLease(epoch); e != nil {
		t.Fatal(e)
	}
	rel := event(31, 3)
	event(31, 5)
	event(32, 4)
	event(31, 1)
	event(31, 5)
	if binary.NativeEndian.Uint32(rel.Body[12:]) != 0 || c.session.seat.epoch != 0 {
		t.Fatal("held button not released")
	}
	if e = c.session.pointerMotion(epoch, wid, 3, 0, 0); !errors.Is(e, ErrInput) {
		t.Fatal("revoked input accepted", e)
	}
}

func TestHitRegionAndStack(t *testing.T) {
	// Surface regions are evaluated in local coordinates and are half-open,
	// with later additions able to restore a previously subtracted rectangle.
	reg := surfaceRegion{set: true, ops: []regionOp{{rect: common.Rect{Width: 3, Height: 2}}, {rect: common.Rect{X: 1, Width: 2, Height: 2}, subtract: true}, {rect: common.Rect{X: 2, Width: 1, Height: 1}}}}
	for _, v := range []struct {
		x, y int64
		want bool
	}{{0, 0, true}, {255, 255, true}, {256, 0, false}, {512, 0, true}, {767, 255, true}, {768, 0, false}, {512, 256, false}, {-1, 0, false}} {
		if reg.containsFixed(v.x, v.y) != v.want {
			t.Fatal(v)
		}
	}
	root := &surfaceResource{id: 1, role: &Toplevel{}, windowID: 1}
	child := &surfaceResource{id: 2, source: &common.Lease{}, current: surfaceState{input: surfaceRegion{set: true}}}
	child.sub = &subsurfaceResource{child: child, parent: root}
	root.stack = []childPlacement{{}, {child: child}}
	root.hits = []surfaceHit{{root, common.Rect{Width: 2, Height: 2}}, {child, common.Rect{X: -1, Width: 2, Height: 2}}}
	c := &CoreClient{surfaces: map[uint32]*surfaceResource{1: root, 2: child}}
	if h, ok := c.hit(root, 0, 0); !ok || h.surface != root {
		t.Fatal("empty child input region should fall through")
	}
	child.current.input = surfaceRegion{}
	if h, ok := c.hit(root, -128, 0); !ok || h.surface != child {
		t.Fatal("negative child overflow not hittable")
	}
	if h, ok := c.hit(root, 0, 0); !ok || h.surface != child {
		t.Fatal("topmost child not selected")
	}
	delete(c.surfaces, 2)
	if h, ok := c.hit(root, 0, 0); !ok || h.surface != root {
		t.Fatal("retired object selected")
	}
}

func TestGrabSerialOwnershipAndNesting(t *testing.T) {
	root := &surfaceResource{id: 1, role: &Toplevel{}, windowID: 1}
	parent := &surfaceResource{id: 2, source: &common.Lease{}}
	pop := &popupResource{surface: parent, parent: root, root: root}
	parent.popup = pop
	child := &surfaceResource{id: 3}
	nested := &popupResource{surface: child, parent: parent, root: root}
	child.popup = nested
	c := &CoreClient{surfaces: map[uint32]*surfaceResource{1: root, 2: parent, 3: child}}
	other := &CoreClient{}
	p := inputSeat{epoch: 3, client: c, root: root}
	// First map is not yet committed. Only a genuine serial issued to the root
	// can authorize this grab; no same-number event on another client can do so.
	parent.source = nil
	p.recordInputSerial(c, root, 7)
	if p.grabPopup(other, pop, 7) || p.grabPopup(c, pop, 8) || p.grabPopup(c, nested, 7) {
		t.Fatal("invalid grab authorized")
	}
	p.pressTime = time.Now().Add(-6 * time.Second)
	if p.grabPopup(c, pop, 7) {
		t.Fatal("expired event authorized")
	}
	p.recordInputSerial(c, root, 9)
	if !p.grabPopup(c, pop, 9) || p.grabPopup(c, pop, 9) {
		t.Fatal("grant missing or serial replayed")
	}
	parent.source = &common.Lease{}
	pop.configured = true
	p.recordInputSerial(c, parent, 10)
	if !p.grabPopup(c, nested, 10) || p.grab != nested || !nested.grabbed {
		t.Fatal("nested grab denied")
	}
}
