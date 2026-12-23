//go:build linux

package nwc

import (
	"encoding/binary"
	"testing"
)

func TestManagedRegistrySyncAndShellBinding(t *testing.T) {
	a, b := sockets(t)
	c, e := NewCoreClient(b, popupFixture(t))
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	// Partial fixtures cannot pass the production gate. This internal test only
	// isolates the registry handshake; the tagged GTK test uses UpstreamCatalog.
	if checkManagedProfile(c.d.objects.catalog) == nil {
		t.Fatal("partial catalog accepted")
	}
	c.session.managedProfile = true
	w, e := NewWire(a)
	if e != nil {
		t.Fatal(e)
	}
	defer w.Close()
	send := func(id uint32, op uint16, body []byte) {
		t.Helper()
		if e = w.Send(Message{Object: id, Opcode: op, Body: body}, nil); e != nil {
			t.Fatal(e)
		}
		if e = c.DispatchOne(); e != nil {
			t.Fatal(e)
		}
	}
	read := func() Message {
		t.Helper()
		m, e := w.Read()
		if e != nil {
			t.Fatal(e)
		}
		return m
	}
	send(1, 1, words(2))
	send(1, 0, words(3))
	inventory := map[string]uint32{}
	for range c.registryGlobals() {
		m := read()
		if m.Object != 2 || m.Opcode != 0 {
			t.Fatal("sync preceded registry")
		}
		v, _, e := DecodeArguments(m.Body, []Argument{{Kind: UintArg}, {Kind: StringArg}, {Kind: UintArg}})
		if e != nil {
			t.Fatal(e)
		}
		inventory[string(v[1].Bytes)] = v[0].Word
	}
	if inventory["xdg_wm_base"] != 7 {
		t.Fatal(inventory)
	}
	if m := read(); m.Object != 3 || m.Opcode != 0 {
		t.Fatal("missing sync callback")
	}
	if m := read(); m.Object != 1 || m.Opcode != 1 || binary.NativeEndian.Uint32(m.Body) != 3 {
		t.Fatal("missing callback delete_id")
	}
	send(2, 0, append(words(7), append(strarg("xdg_wm_base"), words(3, 4)...)...))
	if obj, ok := c.d.objects.Object(4); !ok || obj.Interface != "xdg_wm_base" || obj.Version != 3 {
		t.Fatal("shell not bound")
	}
	send(4, 1, words(5))
	if obj, ok := c.d.objects.Object(5); !ok || obj.Interface != "xdg_positioner" {
		t.Fatal("positioner not constructed")
	}
	// Known catalog interface does not authorize mismatched registry IDs.
	if e = w.Send(Message{Object: 2, Opcode: 0, Body: append(words(8), append(strarg("xdg_wm_base"), words(3, 6)...)...)}, nil); e != nil {
		t.Fatal(e)
	}
	if e = c.DispatchOne(); e == nil {
		t.Fatal("mismatched global accepted")
	}
}
