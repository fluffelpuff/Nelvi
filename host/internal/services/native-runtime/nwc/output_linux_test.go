//go:build linux

package nwc

import (
	"bytes"
	"encoding/binary"
	"os"
	"testing"

	"nelvi.host/internal/services/native-runtime/common"
	"nelvi.host/internal/services/native-runtime/nga"
)

// Synthetic signature fixture only. Production still requires verified XML.
func outputFixture(t *testing.T) *Catalog {
	t.Helper()
	base := surfaceFixture(t)
	specs := make([]InterfaceSpec, 0, len(base.interfaces))
	for _, p := range base.interfaces {
		if p.Name != "wl_output" {
			specs = append(specs, *p)
		}
	}
	m := func(name string, since uint32, d bool, k ...ArgKind) MessageSpec {
		args := make([]Argument, 0, len(k))
		for _, a := range k {
			args = append(args, Argument{Kind: a})
		}
		return MessageSpec{Name: name, Since: since, Destructor: d, Args: args}
	}
	specs = append(specs, InterfaceSpec{Name: "wl_output", Version: 3, Requests: []MessageSpec{m("release", 3, true)}, Events: []MessageSpec{m("geometry", 1, false, IntArg, IntArg, IntArg, IntArg, IntArg, StringArg, StringArg, IntArg), m("mode", 1, false, UintArg, IntArg, IntArg, IntArg), m("done", 2, false), m("scale", 2, false, IntArg)}})
	c, e := NewCatalog(specs)
	if e != nil {
		t.Fatal(e)
	}
	return c
}

func TestOutputProfileRejectsIncompleteABI(t *testing.T) {
	c := outputFixture(t)
	c.interfaces["wl_output"].Events[1].Args[0].Kind = IntArg
	if e := checkCoreProfile(c); e == nil {
		t.Fatal("wrong mode signature accepted")
	}
}

func TestOutputMembershipAndWindowGeometry(t *testing.T) {
	a, b := sockets(t)
	c, e := NewCoreClient(b, outputFixture(t))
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
			t.Fatalf("want %d/%d, got %+v %v", id, op, m, e)
		}
		return m
	}
	bind := func(global, ver, id uint32, name string) {
		send(2, 0, append(words(global), append(strarg(name), words(ver, id)...)...))
	}
	send(1, 1, words(2))
	event(2, 0)
	event(2, 0)
	if !bytes.Equal(event(2, 0).Body, append(words(4), append(strarg("wl_output"), words(3)...)...)) {
		t.Fatal("missing virtual output")
	}
	bind(1, 1, 3, "wl_shm")
	event(3, 0)
	event(3, 0)
	bind(2, 4, 4, "wl_compositor")
	bind(4, 3, 20, "wl_output")
	event(20, 0)
	if !bytes.Equal(event(20, 1).Body, words(3, common.DefaultOutputWidth, common.DefaultOutputHeight, 60000)) {
		t.Fatal("wrong mode")
	}
	if !bytes.Equal(event(20, 3).Body, words(1)) {
		t.Fatal("wrong scale")
	}
	event(20, 2)
	send(4, 0, words(5))
	c.d.objects.live[7] = Object{ID: 7, Version: 1, Interface: "xdg_wm_base"}
	send(7, 0, words(8, 5))
	send(8, 1, words(9))
	send(5, 6, nil)
	event(9, 0)
	serial := binary.NativeEndian.Uint32(event(8, 0).Body)
	send(8, 3, words(serial))
	f := pool(t, words(0xff0000, 0x00ff00, 0x0000ff))
	send(3, 0, words(10, 12), f)
	send(10, 0, words(11, 0, 3, 1, 12, 1))
	send(8, 2, words(1, 0, 1, 1))
	send(5, 1, words(11, 0, 0))
	send(5, 6, nil)
	event(11, 0)
	if !bytes.Equal(event(5, 0).Body, words(20)) {
		t.Fatal("missing enter")
	}
	id := c.surfaces[5].windowID
	check := func(rootWidth uint32, canvas common.Rect) {
		t.Helper()
		l, e := c.session.pipeline.Frame(id)
		if e != nil {
			t.Fatal(e)
		}
		defer l.Release()
		m, e := l.Metadata()
		if e != nil || m.Geometry.RootWidth != rootWidth || m.Geometry.Canvas != canvas {
			t.Fatalf("wrong geometry %+v %v", m.Geometry, e)
		}
		got := make([]byte, 12)
		if _, e = l.ReadAt(got, 0); e != nil || !bytes.Equal(got, []byte{255, 0, 0, 255, 0, 255, 0, 255, 0, 0, 255, 255}) {
			t.Fatalf("wrong pixels %v %v", got, e)
		}
	}
	check(1, common.Rect{X: -1, Width: 3, Height: 1})
	// Geometry is double buffered. Request an oversized width, clamped to pixels.
	send(8, 2, words(1, 0, 8, 1))
	check(1, common.Rect{X: -1, Width: 3, Height: 1})
	send(5, 6, nil)
	check(2, common.Rect{X: -1, Width: 3, Height: 1})
	// An output bound after mapping receives enter for the already visible surface.
	bind(4, 1, 21, "wl_output")
	event(21, 0)
	event(21, 1)
	if !bytes.Equal(event(5, 0).Body, words(21)) {
		t.Fatal("late binding enter missing")
	}
	send(20, 0, nil)
	event(1, 1)
	if c.surfaces[5].outputs[20] {
		t.Fatal("released output retained")
	}
	send(5, 1, words(0, 0, 0))
	send(5, 6, nil)
	if !bytes.Equal(event(5, 1).Body, words(21)) {
		t.Fatal("unmap leave missing")
	}
}

func TestEffectiveWindowGeometryIncludesSubsurfacesNotPopup(t *testing.T) {
	layers := []nga.Layer{{Destination: common.Rect{Width: 5, Height: 3}}, {Destination: common.Rect{X: -2, Y: -1, Width: 2, Height: 2}}}
	want := common.Rect{X: -2, Y: -1, Width: 7, Height: 4}
	g, e := effectiveWindowGeometry(common.Rect{}, layers)
	if e != nil || g != want {
		t.Fatalf("default %+v %v", g, e)
	}
	g, e = effectiveWindowGeometry(common.Rect{X: -1, Y: 1, Width: 20, Height: 4}, layers)
	if e != nil || g != (common.Rect{X: -1, Y: 1, Width: 6, Height: 2}) {
		t.Fatalf("clamped %+v %v", g, e)
	}
}
