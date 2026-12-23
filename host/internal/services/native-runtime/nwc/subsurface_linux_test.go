//go:build linux

package nwc

import (
	"bytes"
	"encoding/binary"
	"os"
	"testing"

	"nelvi.host/internal/services/native-runtime/common"
)

// Synthetic ABI fixtures, not a substitute for verified upstream XML.
func subsurfaceFixture(t *testing.T) *Catalog {
	t.Helper()
	base := surfaceFixture(t)
	specs := []InterfaceSpec{}
	for _, p := range base.interfaces {
		specs = append(specs, *p)
	}
	m := func(s string, d bool, args ...Argument) MessageSpec {
		return MessageSpec{Name: s, Since: 1, Destructor: d, Args: args}
	}
	o := Argument{Kind: ObjectArg, Interface: "wl_surface"}
	i := Argument{Kind: IntArg}
	specs = append(specs, InterfaceSpec{Name: "wl_subcompositor", Version: 1, Requests: []MessageSpec{m("destroy", true), m("get_subsurface", false, Argument{Kind: NewIDArg, Interface: "wl_subsurface"}, o, o)}}, InterfaceSpec{Name: "wl_subsurface", Version: 1, Requests: []MessageSpec{m("destroy", true), m("set_position", false, i, i), m("place_above", false, o), m("place_below", false, o), m("set_sync", false), m("set_desync", false)}})
	c, e := NewCatalog(specs)
	if e != nil {
		t.Fatal(e)
	}
	return c
}
func TestSubsurfaceDispatchComposition(t *testing.T) {
	a, b := sockets(t)
	c, e := NewCoreClient(b, subsurfaceFixture(t))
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
	bind(3, 1, 13, "wl_subcompositor")
	send(4, 0, words(5))
	send(4, 0, words(6))
	send(4, 0, words(14))
	c.d.objects.live[7] = Object{ID: 7, Version: 1, Interface: "xdg_wm_base"}
	send(7, 0, words(8, 5))
	send(8, 1, words(9))
	send(5, 6, nil)
	event(9, 0)
	serial := binary.NativeEndian.Uint32(event(8, 0).Body)
	send(8, 3, words(serial))
	send(8, 2, words(0, 0, 2, 1)) // explicit XDG window geometry
	// Root [R,R], child B, new root [G,G], grandchild Y.
	pix := words(0xff0000, 0xff0000, 0x0000ff, 0x00ff00, 0x00ff00, 0xffff00)
	f := pool(t, pix)
	send(3, 0, words(10, uint32(len(pix))), f)
	send(10, 0, words(11, 0, 2, 1, 8, 1))
	send(10, 0, words(12, 8, 1, 1, 4, 1))
	send(10, 0, words(15, 12, 2, 1, 8, 1))
	send(10, 0, words(16, 20, 1, 1, 4, 1))
	send(5, 1, words(11, 0, 0))
	send(5, 6, nil)
	event(11, 0)
	id := c.surfaces[5].windowID
	red := []byte{255, 0, 0, 255}
	blue := []byte{0, 0, 255, 255}
	green := []byte{0, 255, 0, 255}
	yellow := []byte{255, 255, 0, 255}
	check := func(x int32, colors ...[]byte) {
		t.Helper()
		l, e := c.session.pipeline.Frame(id)
		if e != nil {
			t.Fatal(e)
		}
		defer l.Release()
		m, e := l.Metadata()
		if e != nil || m.Geometry.Canvas != (common.Rect{X: x, Width: uint32(len(colors)), Height: 1}) || m.Geometry.RootWidth != 2 {
			t.Fatalf("geometry %+v %v", m.Geometry, e)
		}
		got := make([]byte, len(colors)*4)
		if _, e = l.ReadAt(got, 0); e != nil {
			t.Fatal(e)
		}
		if want := bytes.Join(colors, nil); !bytes.Equal(got, want) {
			t.Fatalf("pixels %v want %v", got, want)
		}
	}
	check(0, red, red)
	send(13, 1, words(17, 6, 5))
	send(17, 1, words(^uint32(0), 0))
	send(6, 1, words(12, 0, 0))
	send(6, 3, words(18))
	send(6, 6, nil)
	event(12, 0)
	if c.surfaces[6].source != nil || c.surfaces[6].cache == nil {
		t.Fatal("sync commit escaped cache")
	}
	check(0, red, red)
	send(5, 6, nil)
	event(18, 0)
	event(1, 1)
	check(-1, blue, red, red)
	// Reposition and restack are parent-commit state, not immediate.
	send(17, 1, words(0, 0))
	send(17, 3, words(5))
	check(-1, blue, red, red)
	send(5, 6, nil)
	check(0, red, red)
	send(17, 2, words(5))
	send(5, 6, nil)
	check(0, blue, red)
	// A nested desync child inherits the sync ancestor; its pixels are not
	// exposed until its ancestor commits. Parent placement also stays cached.
	send(13, 1, words(19, 14, 6))
	send(19, 5, nil)
	send(19, 1, words(1, 0))
	send(14, 1, words(16, 0, 0))
	send(14, 6, nil)
	event(16, 0)
	send(6, 6, nil)
	check(0, blue, red)
	send(5, 6, nil)
	check(0, blue, yellow)
	// Independent child commit may redraw but must not consume the pending root.
	send(17, 5, nil)
	send(5, 1, words(15, 0, 0))
	send(14, 1, words(0, 0, 0))
	send(14, 6, nil)
	check(0, blue, red)
	send(5, 6, nil)
	event(15, 0)
	check(0, blue, green)
	// Destroying a child role removes it immediately and preserves the root ID.
	send(17, 0, nil)
	event(1, 1)
	check(0, green, green)
	if c.surfaces[6].windowID != 0 || c.surfaces[14].windowID != 0 {
		t.Fatal("child allocated independent window")
	}
	send(5, 1, words(0, 0, 0))
	send(5, 6, nil)
	if _, e = c.session.pipeline.Frame(id); e == nil {
		t.Fatal("unmapped root")
	}
	if e = c.Close(); e != nil {
		t.Fatal(e)
	}
	if c.session.live != 0 || c.session.pipeline.Used() != 0 {
		t.Fatal("resource leak")
	}
}

func TestSubsurfaceRejectCycle(t *testing.T) {
	// Exercise actual handler validation without relying on malformed wire data.
	a, b := sockets(t)
	defer a.Close()
	c, e := NewCoreClient(b, subsurfaceFixture(t))
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	for _, id := range []uint32{5, 6} {
		s, e := newSurfaceResource(id, c.session)
		if e != nil {
			t.Fatal(e)
		}
		c.surfaces[id] = s
	}
	c.surfaces[6].sub = &subsurfaceResource{child: c.surfaces[6], parent: c.surfaces[5], sync: true}
	c.surfaces[6].roleAssigned = true
	c.surfaces[6].subRole = true
	// Actual wire binding and get_subsurface; the invalid cyclic request must
	// cause a protocol error rather than recursion or graph mutation.
	c.d.objects.live[3] = Object{ID: 3, Interface: "wl_subcompositor", Version: 1}
	for _, id := range []uint32{5, 6} {
		c.d.objects.live[id] = Object{ID: id, Interface: "wl_surface", Version: 4}
	}
	w, e := NewWire(a)
	if e != nil {
		t.Fatal(e)
	}
	defer w.Close()
	if e = w.Send(Message{Object: 3, Opcode: 1, Body: words(10, 5, 6)}, nil); e != nil {
		t.Fatal(e)
	}
	if e = c.DispatchOne(); e == nil {
		t.Fatal("cycle accepted")
	}
	if c.surfaces[5].sub != nil {
		t.Fatal("cycle mutated graph")
	}
}

func TestSubsurfaceCachePromotionAndOrphanCleanup(t *testing.T) {
	session, e := newSurfaceSession()
	if e != nil {
		t.Fatal(e)
	}
	defer session.pipeline.Close()
	parent, _ := newSurfaceResource(1, session)
	child, _ := newSurfaceResource(2, session)
	grand, _ := newSurfaceResource(3, session)
	defer parent.close()
	defer child.close()
	defer grand.close()
	child.sub = &subsurfaceResource{child: child, parent: parent, sync: true}
	grand.sub = &subsurfaceResource{child: grand, parent: child, sync: false}
	parent.pendingStack = append(parent.pendingStack, childPlacement{child: child})
	parent.stack = cloneStack(parent.pendingStack)
	child.pendingStack = append(child.pendingStack, childPlacement{child: grand})
	child.stack = cloneStack(child.pendingStack)
	grand.pending.scale = 2
	grand.callbacks = []uint32{20}
	if _, e = grand.cacheCommit(); e != nil {
		t.Fatal(e)
	}
	if grand.current.scale != 1 || !grand.effectiveSync() || len(grand.waiting) != 0 {
		t.Fatal("cache became visible early")
	}
	// Uncommitted state after the cached commit must remain pending.
	grand.pending.scale = 3
	child.sub.sync = false
	if !child.flushDesync() || grand.current.scale != 2 || grand.pending.scale != 3 || len(grand.waiting) != 1 || grand.cache != nil {
		t.Fatal("inherited sync cache did not flush independently")
	}
	// Removing a child must remove all references from current, pending and cached stacks.
	if _, e = child.cacheCommit(); e != nil {
		t.Fatal(e)
	}
	child.unlinkChild(grand)
	for _, stack := range [][]childPlacement{child.stack, child.pendingStack, child.cache.stack} {
		if len(stack) != 1 || stack[0].child != nil {
			t.Fatal("stale child placement")
		}
	}
}
