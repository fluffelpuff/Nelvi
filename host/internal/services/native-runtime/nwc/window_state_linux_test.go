//go:build linux

package nwc

import (
	"bytes"
	"nelvi.host/internal/services/native-runtime/common"
	"os"
	"testing"
	"time"
)

func decorationFixture(t *testing.T) *Catalog {
	base := popupFixture(t)
	var specs []InterfaceSpec
	arg := func(k ArgKind) Argument { return Argument{Kind: k} }
	obj := func(iface string, nullable bool) Argument {
		return Argument{Kind: ObjectArg, Interface: iface, Nullable: nullable}
	}
	msg := func(name string, d bool, args ...Argument) MessageSpec {
		return MessageSpec{Name: name, Since: 1, Destructor: d, Args: args}
	}
	for _, p := range base.interfaces {
		q := *p
		if q.Name == "xdg_toplevel" {
			q.Requests = append(append([]MessageSpec(nil), q.Requests...), msg("set_parent", false, obj("xdg_toplevel", true)), msg("set_maximized", false), msg("unset_maximized", false), msg("set_fullscreen", false, obj("wl_output", true)), msg("unset_fullscreen", false))
		}
		specs = append(specs, q)
	}
	specs = append(specs, InterfaceSpec{Name: "zxdg_decoration_manager_v1", Version: 1, Requests: []MessageSpec{msg("destroy", true), msg("get_toplevel_decoration", false, Argument{Kind: NewIDArg, Interface: "zxdg_toplevel_decoration_v1"}, obj("xdg_toplevel", false))}}, InterfaceSpec{Name: "zxdg_toplevel_decoration_v1", Version: 1, Requests: []MessageSpec{msg("destroy", true), msg("set_mode", false, arg(UintArg)), msg("unset_mode", false)}, Events: []MessageSpec{msg("configure", false, arg(UintArg))}})
	c, e := NewCatalog(specs)
	if e != nil {
		t.Fatal(e)
	}
	return c
}

func TestWindowDecorationConfigureCommit(t *testing.T) {
	a, b := sockets(t)
	_ = a.SetDeadline(time.Now().Add(5 * time.Second))
	c, e := NewCoreClient(b, decorationFixture(t))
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
	event := func(id uint32, op uint16) []byte {
		t.Helper()
		m, e := w.Read()
		if e != nil || m.Object != id || m.Opcode != op {
			t.Fatalf("want %d/%d got %+v %v", id, op, m, e)
		}
		return m.Body
	}
	c.d.objects.live[3] = Object{ID: 3, Version: 1, Interface: "wl_shm"}
	c.d.objects.live[4] = Object{ID: 4, Version: 4, Interface: "wl_compositor"}
	c.d.objects.live[7] = Object{ID: 7, Version: 3, Interface: "xdg_wm_base"}
	c.d.objects.live[20] = Object{ID: 20, Version: 1, Interface: "zxdg_decoration_manager_v1"}
	send(4, 0, words(5))
	send(7, 2, words(8, 5))
	send(8, 1, words(9))
	send(20, 1, words(21, 9))
	send(21, 1, words(decorationClient))
	send(5, 6, nil)
	if !bytes.Equal(event(21, 0), words(decorationServer)) {
		t.Fatal("wrong default decoration")
	}
	event(9, 0)
	send(8, 4, event(8, 0))
	f := pool(t, words(0xff0000))
	send(3, 0, words(10, 4), f)
	send(10, 0, words(11, 0, 1, 1, 4, 1))
	send(5, 1, words(11, 0, 0))
	send(5, 6, nil)
	event(11, 0)
	s := c.surfaces[5]
	if s.shellState.committed.decoration != decorationServer {
		t.Fatal("not committed")
	}
	send(21, 1, words(decorationClient))
	if s.shellState.requested.decoration != decorationServer {
		t.Fatal("client preference replaced server policy")
	}
	event(9, 0)
	ack := event(8, 0)
	if s.shellState.committed.decoration != decorationServer {
		t.Fatal("changed before ack")
	}
	send(8, 4, ack)
	if s.shellState.committed.decoration != decorationServer {
		t.Fatal("changed before commit")
	}
	send(5, 6, nil)
	if s.shellState.committed.decoration != decorationServer {
		t.Fatal("server policy not retained")
	}
	send(9, 6, nil)
	if !bytes.Equal(event(9, 0), words(common.DefaultOutputWidth, common.DefaultOutputHeight, 4, stateMaximized)) {
		t.Fatal("wrong maximize configure")
	}
	send(8, 4, event(8, 0))
	send(5, 6, nil)
	if !s.shellState.committed.maximized {
		t.Fatal("maximize not committed")
	}
	send(9, 8, words(0))
	if !bytes.Equal(event(9, 0), words(common.DefaultOutputWidth, common.DefaultOutputHeight, 4, stateFullscreen)) {
		t.Fatal("wrong fullscreen configure")
	}
	send(8, 4, event(8, 0))
	send(5, 6, nil)
	if !s.shellState.committed.fullscreen || s.shellState.committed.maximized {
		t.Fatal("wrong fullscreen state")
	}
	send(9, 9, nil)
	if !bytes.Equal(event(9, 0), words(common.DefaultOutputWidth, common.DefaultOutputHeight, 4, stateMaximized)) {
		t.Fatal("exit fullscreen did not restore maximized configure")
	}
	send(8, 4, event(8, 0))
	send(5, 6, nil)
	if s.shellState.committed.fullscreen || !s.shellState.committed.maximized {
		t.Fatal("exit fullscreen not committed")
	}
	send(21, 0, nil)
	event(9, 0)
	send(8, 4, event(8, 0))
	event(1, 1)
	send(5, 6, nil)
	if s.shellState.decorationID != 0 || s.shellState.committed.decoration != decorationClient {
		t.Fatal("decoration not removed")
	}
}

func TestShellParentCycleAndReparent(t *testing.T) {
	c := &CoreClient{tops: map[uint32]*surfaceResource{}}
	a, b, d := &surfaceResource{topID: 1}, &surfaceResource{topID: 2}, &surfaceResource{topID: 3}
	c.tops[1] = a
	c.tops[2] = b
	c.tops[3] = d
	if c.setToplevelParent(b, a) != nil || c.setToplevelParent(d, b) != nil {
		t.Fatal("valid parent rejected")
	}
	if c.setToplevelParent(a, d) == nil {
		t.Fatal("cycle accepted")
	}
	c.detachToplevelParent(b)
	if d.shellState.parent != a || b.shellState.parent != nil {
		t.Fatal("reparent failed")
	}
}

func TestShellConfigureAcknowledgesOnlySelectedState(t *testing.T) {
	w := shellState{decorationID: 5, decorationSerial: 10}
	w.record(10, shellConfiguration{decoration: decorationServer})
	w.record(11, shellConfiguration{decoration: decorationClient, maximized: true})
	w.acknowledge(10)
	if !w.decorationReady || w.acknowledged.decoration != decorationServer || len(w.order) != 1 {
		t.Fatal("first configure not acknowledged independently")
	}
	w.acknowledge(11)
	if w.acknowledged.decoration != decorationClient || !w.acknowledged.maximized || len(w.outstanding) != 0 {
		t.Fatal("latest configure not acknowledged")
	}
	w.resetMapping()
	if w.decorationReady || w.decorationSerial != 0 || w.committed != (shellConfiguration{}) || w.decorationID != 5 {
		t.Fatal("stale mapping state")
	}
}
