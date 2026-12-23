//go:build linux

package nwc

import (
	"bytes"
	"os"
	"testing"

	"nelvi.host/internal/services/native-runtime/common"
	"nelvi.host/internal/services/native-runtime/nga"
)

func viewportFixture(t *testing.T) *Catalog {
	t.Helper()
	base := surfaceFixture(t)
	var specs []InterfaceSpec
	for _, p := range base.interfaces {
		specs = append(specs, *p)
	}
	specs = append(specs, viewportSpecs()...)
	c, e := NewCatalog(specs)
	if e != nil {
		t.Fatal(e)
	}
	return c
}
func TestViewportSocketCommitAndDestroy(t *testing.T) {
	a, b := sockets(t)
	c, e := NewCoreClient(b, viewportFixture(t))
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
			t.Fatalf("wanted %d/%d got %+v %v", id, op, m, e)
		}
		return m
	}
	bind := func(global, id, version uint32, name string) {
		send(2, 0, append(words(global), append(strarg(name), words(version, id)...)...))
	}
	send(1, 1, words(2))
	for i := 0; i < 4; i++ {
		event(2, 0)
	}
	bind(1, 3, 1, "wl_shm")
	event(3, 0)
	event(3, 0)
	bind(2, 4, 4, "wl_compositor")
	bind(5, 15, 1, "wp_viewporter")
	bind(6, 16, 1, "wp_fractional_scale_manager_v1")
	send(4, 0, words(5))
	send(15, 1, words(17, 5))
	send(16, 1, words(18, 5))
	if !bytes.Equal(event(18, 0).Body, words(120)) {
		t.Fatal("wrong preferred scale")
	}
	c.d.objects.live[7] = Object{ID: 7, Version: 1, Interface: "xdg_wm_base"}
	send(7, 0, words(8, 5))
	send(8, 1, words(9))
	send(5, 6, nil)
	event(9, 0)
	send(8, 3, event(8, 0).Body)
	f := pool(t, words(1, 2, 3, 4))
	send(3, 0, words(10, 16), f)
	send(10, 0, words(11, 0, 4, 1, 16, 1))
	send(5, 1, words(11, 0, 0))
	send(5, 6, nil)
	event(11, 0)
	id := c.surfaces[5].windowID
	check := func(expected ...byte) {
		t.Helper()
		l, e := c.session.pipeline.Frame(id)
		if e != nil {
			t.Fatal(e)
		}
		defer l.Release()
		m, _ := l.Metadata()
		if m.Geometry.RootWidth != uint32(len(expected)) || m.Geometry.RootHeight != 1 {
			t.Fatal(m.Geometry)
		}
		got := make([]byte, len(expected)*4)
		if _, e = l.ReadAt(got, 0); e != nil {
			t.Fatal(e)
		}
		var want []byte
		for _, p := range expected {
			want = append(want, 0, 0, p, 255)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("got %v want %v", got, want)
		}
	}
	check(1, 2, 3, 4)
	// Source [0.75,2.25), three output pixels sample [1,1.5,2].
	send(17, 1, words(192, 0, 384, 256))
	send(17, 2, words(3, 1))
	check(1, 2, 3, 4)
	send(5, 6, nil)
	check(2, 2, 3)
	send(17, 0, nil)
	event(1, 1)
	check(2, 2, 3)
	send(5, 6, nil)
	check(1, 2, 3, 4)
	send(18, 0, nil)
	event(1, 1)
	send(9, 0, nil)
	event(1, 1)
	send(8, 0, nil)
	event(1, 1)
	send(5, 0, nil)
	event(1, 1)
	if c.session.pipeline.Used() != 0 {
		t.Fatal("image budget leak")
	}
}
func TestViewportGeometryValidation(t *testing.T) {
	b := common.NewBudget(128)
	g := common.Geometry{RootWidth: 4, RootHeight: 2, Canvas: common.Rect{Width: 4, Height: 2}, Scale: 120, Revision: 1}
	l, e := common.ReadSnapshot(b, common.SnapshotMetadata{WindowID: 1, FrameID: 1, Geometry: g}, bytes.NewReader(make([]byte, 32)))
	if e != nil {
		t.Fatal(e)
	}
	defer l.Release()
	for _, v := range []viewportState{{sourceSet: true, x: 256, w: 1024, h: 256}, {sourceSet: true, w: 128, h: 256}, {destinationSet: true, width: 3841, height: 1}} {
		if _, e := surfaceLayer(l, 1, nga.Normal, v); e == nil {
			t.Fatalf("invalid viewport accepted %+v", v)
		}
	}
	v := viewportState{sourceSet: true, x: 64, y: 128, w: 128, h: 256, destinationSet: true, width: 2, height: 1}
	layer, e := surfaceLayer(l, 2, nga.Rotate90, v)
	if e != nil || layer.Transform != nga.Rotate270 || layer.FixedSource.X != 128 || layer.FixedSource.Y != 256 || layer.FixedSource.Width != 256 || layer.Destination.Width != 2 {
		t.Fatalf("%+v %v", layer, e)
	}
	bad := viewportFixture(t)
	bad.interfaces["wp_viewport"].Requests[1].Args[0].Kind = IntArg
	if e := checkCoreProfile(bad); e == nil {
		t.Fatal("wrong fixed ABI accepted")
	}
}
