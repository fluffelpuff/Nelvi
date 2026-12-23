//go:build linux

package nwc

import (
	"bytes"
	"errors"
	"os"
	"testing"
	"time"

	"nelvi.host/internal/services/native-runtime/common"
)

func TestWindowResizeScaleAndClose(t *testing.T) {
	a, b := sockets(t)
	_ = a.SetDeadline(time.Now().Add(5 * time.Second))
	c, e := NewCoreClient(b, viewportFixture(t))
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
	c.d.objects.live[3] = Object{ID: 3, Version: 1, Interface: "wl_shm"}
	c.d.objects.live[4] = Object{ID: 4, Version: 4, Interface: "wl_compositor"}
	c.d.objects.live[7] = Object{ID: 7, Version: 1, Interface: "xdg_wm_base"}
	c.d.objects.live[16] = Object{ID: 16, Version: 1, Interface: "wp_fractional_scale_manager_v1"}
	send(4, 0, words(5))
	send(16, 1, words(18, 5))
	if !bytes.Equal(event(18, 0), words(120)) {
		t.Fatal("initial preference")
	}
	send(7, 0, words(8, 5))
	send(8, 1, words(9))
	send(5, 6, nil)
	event(9, 0)
	send(8, 3, event(8, 0))
	f := pool(t, words(0xff0000, 0x0000ff, 0xff0000, 0x0000ff))
	send(3, 0, words(10, 16), f)
	send(10, 0, words(11, 0, 2, 2, 8, 1))
	send(5, 1, words(11, 0, 0))
	send(5, 6, nil)
	event(11, 0)
	root := c.surfaces[5]
	id := root.windowID
	geometry := func(scale, dim uint32, revision uint64) {
		t.Helper()
		lease, e := c.session.pipeline.Frame(id)
		if e != nil {
			t.Fatal(e)
		}
		defer lease.Release()
		m, e := lease.Metadata()
		if e != nil {
			t.Fatal(e)
		}
		w, h, _, e := m.Geometry.PhysicalSize()
		if e != nil || w != dim || h != dim || m.Geometry.Scale != scale || m.Geometry.Revision != revision {
			t.Fatalf("unexpected geometry %+v %d %d %v", m.Geometry, w, h, e)
		}
	}
	geometry(120, 2, 1)
	if !errors.Is(c.session.resizeWindow(4, id, 1, 20, 20, 150), ErrInput) {
		t.Fatal("resize without lease")
	}
	if e := c.session.beginInputLease(4); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []struct {
		epoch, id, rev uint64
		w, h, scale    uint32
	}{{5, id, 1, 20, 20, 150}, {4, id + 1, 1, 20, 20, 150}, {4, id, 2, 20, 20, 150}, {4, id, 1, 0, 20, 150}, {4, id, 1, 20, 20, 481}} {
		if !errors.Is(c.session.resizeWindow(bad.epoch, bad.id, bad.rev, bad.w, bad.h, bad.scale), ErrInput) {
			t.Fatalf("accepted invalid resize %+v", bad)
		}
	}
	// Two outstanding configure requests retain independently acknowledged scales.
	if e := c.session.resizeWindow(4, id, 1, 20, 30, 150); e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(event(18, 0), words(150)) || !bytes.Equal(event(9, 0), words(20, 30, 0)) {
		t.Fatal("first configure")
	}
	first := event(8, 0)
	if e := c.session.resizeWindow(4, id, 1, 5000, 3000, 240); e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(event(18, 0), words(240)) || !bytes.Equal(event(9, 0), words(common.DefaultOutputWidth/2, common.DefaultOutputHeight/2, 0)) {
		t.Fatal("second configure not clamped")
	}
	second := event(8, 0)
	geometry(120, 2, 1)
	send(8, 3, first)
	geometry(120, 2, 1)
	send(5, 6, nil)
	geometry(150, 3, 2)
	send(8, 3, second)
	geometry(150, 3, 2)
	send(5, 6, nil)
	geometry(240, 4, 3)
	if root.shellState.committed.scale != 240 || root.windowID != id {
		t.Fatal("resize changed window identity")
	}
	if !errors.Is(c.session.closeWindow(4, id, 2), ErrInput) {
		t.Fatal("close accepted stale geometry")
	}
	if e := c.session.closeWindow(4, id, 3); e != nil {
		t.Fatal(e)
	}
	if body := event(9, 1); len(body) != 0 {
		t.Fatal("close payload")
	}
	geometry(240, 4, 3) // close is only a request, never forced unmap.
	send(5, 1, words(0, 0, 0))
	send(5, 6, nil)
	if !bytes.Equal(event(18, 0), words(120)) {
		t.Fatal("reset scale on unmap")
	}
	if !errors.Is(c.session.closeWindow(4, id, 3), ErrInput) {
		t.Fatal("retired window accepted")
	}
	if e := c.session.endInputLease(4); e != nil {
		t.Fatal(e)
	}
}

func TestConstrainWindowSize(t *testing.T) {
	for _, test := range []struct {
		size        uint32
		min, max    int32
		limit, want uint32
	}{
		{0, 20, 40, 100, 0}, {1, 20, 40, 100, 20}, {80, 20, 40, 100, 40}, {1000, 0, 0, 100, 100}, {10, 200, 0, 100, 100}, {^uint32(0), 0, 0, common.MaxWidth, common.MaxWidth},
	} {
		if got := constrainWindowSize(test.size, test.min, test.max, test.limit); got != test.want {
			t.Fatalf("%+v: %d", test, got)
		}
	}
}
