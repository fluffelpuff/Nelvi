//go:build linux

package nwc

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"

	"nelvi.host/internal/services/native-runtime/common"
)

// This fixture deliberately includes only the root-shell ABI under test.
// It is not generated upstream XML and xdg_wm_base must never be advertised.
func surfaceFixture(t *testing.T) *Catalog {
	t.Helper()
	base := coreFixture(t)
	specs := []InterfaceSpec{}
	for _, p := range base.interfaces {
		specs = append(specs, *p)
	}
	a := func(k ArgKind) Argument { return Argument{Kind: k} }
	n := func(s string) Argument { return Argument{Kind: NewIDArg, Interface: s} }
	o := func(s string, nullable bool) Argument {
		return Argument{Kind: ObjectArg, Interface: s, Nullable: nullable}
	}
	m := func(s string, since uint32, d bool, args ...Argument) MessageSpec {
		return MessageSpec{Name: s, Since: since, Destructor: d, Args: args}
	}
	i := a(IntArg)
	u := a(UintArg)
	str := a(StringArg)
	arr := a(ArrayArg)
	specs = append(specs,
		InterfaceSpec{Name: "wl_output", Version: 1},
		InterfaceSpec{Name: "wl_compositor", Version: 4, Requests: []MessageSpec{m("create_surface", 1, false, n("wl_surface")), m("create_region", 1, false, n("wl_region"))}},
		InterfaceSpec{Name: "wl_surface", Version: 4, Requests: []MessageSpec{m("destroy", 1, true), m("attach", 1, false, o("wl_buffer", true), i, i), m("damage", 1, false, i, i, i, i), m("frame", 1, false, n("wl_callback")), m("set_opaque_region", 1, false, o("wl_region", true)), m("set_input_region", 1, false, o("wl_region", true)), m("commit", 1, false), m("set_buffer_transform", 2, false, i), m("set_buffer_scale", 3, false, i), m("damage_buffer", 4, false, i, i, i, i)}, Events: []MessageSpec{m("enter", 1, false, o("wl_output", false)), m("leave", 1, false, o("wl_output", false))}},
		InterfaceSpec{Name: "wl_region", Version: 1, Requests: []MessageSpec{m("destroy", 1, true), m("add", 1, false, i, i, i, i), m("subtract", 1, false, i, i, i, i)}},
		InterfaceSpec{Name: "xdg_wm_base", Version: 1, Requests: []MessageSpec{m("get_xdg_surface", 1, false, n("xdg_surface"), o("wl_surface", false))}},
		InterfaceSpec{Name: "xdg_surface", Version: 1, Requests: []MessageSpec{m("destroy", 1, true), m("get_toplevel", 1, false, n("xdg_toplevel")), m("set_window_geometry", 1, false, i, i, i, i), m("ack_configure", 1, false, u)}, Events: []MessageSpec{m("configure", 1, false, u)}},
		InterfaceSpec{Name: "xdg_toplevel", Version: 1, Requests: []MessageSpec{m("destroy", 1, true), m("set_title", 1, false, str), m("set_app_id", 1, false, str), m("set_min_size", 1, false, i, i), m("set_max_size", 1, false, i, i)}, Events: []MessageSpec{m("configure", 1, false, i, i, arr), m("close", 1, false)}})
	c, e := NewCatalog(specs)
	if e != nil {
		t.Fatal(e)
	}
	return c
}
func TestSurfaceDispatchRootCommit(t *testing.T) {
	a, b := sockets(t)
	c, e := NewCoreClient(b, surfaceFixture(t))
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
	send(1, 1, words(2))
	event(2, 0)
	event(2, 0)
	send(2, 0, bindarg("wl_shm", 1, 3))
	event(3, 0)
	event(3, 0)
	bind := append(words(2), append(strarg("wl_compositor"), words(4, 4)...)...)
	send(2, 0, bind)
	send(4, 0, words(5))
	send(4, 1, words(6))
	send(6, 1, words(0, 0, 2, 2))
	send(5, 5, words(6))
	send(6, 2, words(0, 0, 1, 1))
	send(6, 0, nil)
	event(1, 1)
	if len(c.surfaces[5].pending.input.ops) != 1 {
		t.Fatal("region snapshot mutated")
	}
	// The shell object is seeded ONLY in this fixture. Registry rejects it.
	c.d.objects.live[7] = Object{ID: 7, Version: 1, Interface: "xdg_wm_base"}
	send(7, 0, words(8, 5))
	send(8, 1, words(9))
	send(5, 6, nil)
	event(9, 0)
	serial := binary.NativeEndian.Uint32(event(8, 0).Body)
	send(8, 3, words(serial))
	pix := make([]byte, 24)
	for i := 0; i < 6; i++ {
		binary.NativeEndian.PutUint32(pix[i*4:], uint32(i+1))
	}
	f := pool(t, pix)
	send(3, 0, words(10, 24), f)
	send(10, 0, words(11, 0, 2, 3, 8, 1))
	send(10, 1, nil)
	event(1, 1)
	send(5, 1, words(11, 0, 0))
	send(5, 7, words(1))
	send(5, 3, words(12))
	send(5, 6, nil)
	event(11, 0)
	event(12, 0)
	event(1, 1)
	id := c.surfaces[5].windowID
	if id == 0 {
		t.Fatal("no composed window")
	}
	l, e := c.session.pipeline.Frame(id)
	if e != nil {
		t.Fatal(e)
	}
	defer l.Release()
	got := make([]byte, 24)
	_, e = l.ReadAt(got, 0)
	if e != nil {
		t.Fatal(e)
	}
	want := []byte{}
	for _, n := range []byte{5, 3, 1, 6, 4, 2} {
		want = append(want, 0, 0, n, 255)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("pixels %v != %v", got, want)
	}
	send(5, 1, words(0, 0, 0))
	send(5, 6, nil)
	if _, e = c.session.pipeline.Frame(id); e == nil {
		t.Fatal("unmapped frame still addressable")
	}
	send(5, 6, nil)
	event(9, 0)
	serial = binary.NativeEndian.Uint32(event(8, 0).Body)
	send(8, 3, words(serial))
	send(5, 1, words(11, 0, 0))
	send(5, 6, nil)
	event(11, 0)
	if c.surfaces[5].windowID <= id {
		t.Fatal("window reused")
	}
	send(9, 0, nil)
	event(1, 1)
	send(8, 0, nil)
	event(1, 1)
	send(5, 0, nil)
	event(1, 1)
	send(11, 0, nil)
	event(1, 1)
	if c.session.live != 0 {
		t.Fatal("surface leak")
	}
	_ = l.Release()
	if c.session.pipeline.Used() != 0 {
		t.Fatal("pixel leak")
	}
}
func TestSurfaceRolelessCommitAndGlobalIsolation(t *testing.T) {
	a, b := sockets(t)
	c, e := NewCoreClient(b, surfaceFixture(t))
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	w, _ := NewWire(a)
	defer w.Close()
	send := func(id uint32, op uint16, body []byte, files ...*os.File) {
		t.Helper()
		if e := w.Send(Message{Object: id, Opcode: op, Body: body}, files); e != nil {
			t.Fatal(e)
		}
		if e := c.DispatchOne(); e != nil {
			t.Fatal(e)
		}
	}
	read := func() {
		t.Helper()
		if _, e := w.Read(); e != nil {
			t.Fatal(e)
		}
	}
	send(1, 1, words(2))
	read()
	read()
	send(2, 0, bindarg("wl_shm", 1, 3))
	read()
	read()
	send(2, 0, append(words(2), append(strarg("wl_compositor"), words(4, 4)...)...))
	send(4, 0, words(5))
	f := pool(t, make([]byte, 4))
	send(3, 0, words(6, 4), f)
	send(6, 0, words(7, 0, 1, 1, 4, 1))
	send(5, 1, words(7, 0, 0))
	send(5, 6, nil)
	read()
	if c.surfaces[5].source == nil || c.surfaces[5].windowID != 0 || c.session.pipeline.Used() != 4 {
		t.Fatal("roleless buffer not retained correctly")
	}
	send(5, 0, nil)
	read()
	if c.session.pipeline.Used() != 0 {
		t.Fatal("buffer leak")
	}
	if e = w.Send(Message{Object: 2, Opcode: 0, Body: append(words(3), append(strarg("xdg_wm_base"), words(1, 8)...)...)}, nil); e != nil {
		t.Fatal(e)
	}
	if e = c.DispatchOne(); e == nil {
		t.Fatal("unadvertised shell bound")
	}
}
func TestSharedSurfaceLimit(t *testing.T) {
	s, e := newSurfaceSession()
	if e != nil {
		t.Fatal(e)
	}
	defer s.pipeline.Close()
	v := make([]*surfaceResource, 0, common.MaxSurfaces)
	for i := 0; i < common.MaxSurfaces; i++ {
		r, e := newSurfaceResource(uint32(i+1), s)
		if e != nil {
			t.Fatal(e)
		}
		v = append(v, r)
	}
	if _, e := newSurfaceResource(1000, s); e == nil {
		t.Fatal("session limit bypass")
	}
	for _, r := range v {
		r.close()
	}
	if s.live != 0 {
		t.Fatal("surface count leak")
	}
}

func TestSceneCanvasPreservesRootWithinEnvelope(t *testing.T) {
	g := common.Geometry{RootWidth: 3840, RootHeight: 2160, Scale: 240, Revision: 1}
	fitted, e := fitSceneCanvas(g, -300, -200, 4100, 2400)
	if e != nil || fitted.Scale != 120 || fitted.Canvas != (common.Rect{Width: 3840, Height: 2160}) {
		t.Fatal(fitted, e)
	}
	g.RootWidth, g.RootHeight, g.Scale = 1280, 720, 180
	fitted, e = fitSceneCanvas(g, -900, -800, 2100, 1800)
	if e != nil || fitted.Scale != 180 {
		t.Fatal(fitted, e)
	}
	if _, _, _, e = fitted.PhysicalSize(); e != nil {
		t.Fatal(e)
	}
	g.RootWidth = 3841
	if _, e = fitSceneCanvas(g, 0, 0, 3841, 720); !errors.Is(e, errPresentationLimit) {
		t.Fatal(e)
	}
	if _, e = fitSceneCanvas(g, 1, 0, 3841, 720); !errors.Is(e, common.ErrGeometry) {
		t.Fatal(e)
	}
}

func TestSurfaceCommitRecoversAfterBudgetRejection(t *testing.T) {
	a, b := sockets(t)
	_ = a.SetDeadline(time.Now().Add(5 * time.Second))
	c, e := NewCoreClient(b, surfaceFixture(t))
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
	c.d.objects.live[3] = Object{ID: 3, Version: 1, Interface: "wl_shm"}
	c.d.objects.live[4] = Object{ID: 4, Version: 4, Interface: "wl_compositor"}
	c.d.objects.live[7] = Object{ID: 7, Version: 1, Interface: "xdg_wm_base"}
	send(4, 0, words(5))
	send(7, 0, words(8, 5))
	send(8, 1, words(9))
	send(5, 6, nil)
	event(9, 0)
	send(8, 3, words(binary.NativeEndian.Uint32(event(8, 0).Body)))
	f := pool(t, words(0xff112233))
	send(3, 0, words(10, 4), f)
	send(10, 0, words(11, 0, 1, 1, 4, 1))
	send(5, 1, words(11, 0, 0))
	send(5, 6, nil)
	event(11, 0)
	s := c.surfaces[5]
	p := c.session.pipeline
	id := s.windowID
	old, e := p.Frame(id)
	if e != nil {
		t.Fatal(e)
	}
	defer old.Release()
	before, e := old.Metadata()
	if e != nil {
		t.Fatal(e)
	}
	free, e := p.budget.ReserveExternal(common.GraphicsBudget - p.Used())
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if free != nil {
			free()
		}
	}()
	send(5, 1, words(11, 0, 0))
	send(5, 3, words(12))
	send(5, 6, nil)
	event(11, 0)
	event(12, 0)
	event(1, 1)
	if !s.awaitingReplacement || s.windowID != id {
		t.Fatal("rejected attachment lost window or replacement fence")
	}
	current, e := p.Frame(id)
	if e != nil {
		t.Fatal(e)
	}
	after, e := current.Metadata()
	current.Release()
	if e != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("committed image changed", before, after, e)
	}
	send(5, 3, words(13))
	send(5, 6, nil)
	event(13, 0)
	event(1, 1)
	free()
	free = nil
	send(5, 1, words(11, 0, 0))
	send(5, 6, nil)
	event(11, 0)
	if s.awaitingReplacement || s.windowID != id {
		t.Fatal("valid replacement failed")
	}
}
