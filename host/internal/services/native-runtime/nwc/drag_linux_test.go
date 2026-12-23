//go:build linux

package nwc

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"testing"
	"time"
)

// Real Unix sockets, SHM and renderer with synthetic protocol catalog (not an
// official binding/Firefox test). Two clients are admitted to one session.
func TestDragTwoClients(t *testing.T) {
	for _, tc := range []struct {
		name               string
		touch, ask, cancel bool
	}{{"pointer-copy", false, false, false}, {"touch-ask-move", true, true, false}, {"lease-revocation", false, false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			s, e := newSurfaceSession()
			if e != nil {
				t.Fatal(e)
			}
			defer s.close()
			if s.keyboard != nil {
				s.keyboard.close()
			}
			s.keyboard = &fixtureKeyboard{}
			cat := selectionFixture(t)
			type peer struct {
				c    *CoreClient
				w    *Wire
				root *surfaceResource
			}
			send := func(p peer, id uint32, op uint16, b []byte, f ...*os.File) {
				t.Helper()
				if e := p.w.Send(Message{Object: id, Opcode: op, Body: b}, f); e != nil {
					t.Fatal(e)
				}
				if e := p.c.DispatchOne(); e != nil {
					t.Fatalf("request %d/%d: %v", id, op, e)
				}
			}
			event := func(p peer, id uint32, op uint16) Message {
				t.Helper()
				m, e := p.w.Read()
				if e != nil || m.Object != id || m.Opcode != op {
					t.Fatalf("event expected %d/%d got %+v %v", id, op, m, e)
				}
				return m
			}
			peerNew := func() peer {
				a, b := sockets(t)
				_ = a.SetDeadline(time.Now().Add(20 * time.Second))
				c, e := newCoreClient(b, cat, s)
				if e != nil {
					t.Fatal(e)
				}
				w, e := NewWire(a)
				if e != nil {
					t.Fatal(e)
				}
				t.Cleanup(func() { w.Close() })
				p := peer{c: c, w: w}
				for id, o := range map[uint32]Object{2: {ID: 2, Version: 4, Interface: "wl_compositor"}, 3: {ID: 3, Version: 1, Interface: "wl_shm"}, 7: {ID: 7, Version: 3, Interface: "xdg_wm_base"}, 20: {ID: 20, Version: 3, Interface: "wl_data_device_manager"}, 21: {ID: 21, Version: 5, Interface: "wl_seat"}} {
					c.d.objects.live[id] = o
				}
				send(p, 2, 0, words(5))
				send(p, 7, 2, words(8, 5))
				send(p, 8, 1, words(9))
				send(p, 5, 6, nil)
				event(p, 9, 0)
				send(p, 8, 4, event(p, 8, 0).Body)
				f := pool(t, words(0xff0000, 0x0000ff))
				send(p, 3, 0, words(10, 8), f)
				send(p, 10, 0, words(11, 0, 2, 1, 8, 1))
				send(p, 5, 1, words(11, 0, 0))
				send(p, 5, 6, nil)
				event(p, 11, 0)
				p.root = c.surfaces[5]
				send(p, 20, 1, words(22, 21))
				return p
			}
			a, b := peerNew(), peerNew()
			defer a.c.Close()
			defer b.c.Close()
			aw, bw := a.root.windowID, b.root.windowID
			const epoch = 92
			if e = s.beginInputLease(epoch); e != nil {
				t.Fatal(e)
			}
			if e = s.focusInput(epoch, aw, 1); e != nil {
				t.Fatal(e)
			}
			event(a, 22, 5)
			event(a, 9, 0)
			event(a, 8, 0)
			send(a, 20, 0, words(23))
			send(a, 23, 0, strarg("text/plain"))
			send(a, 23, 2, words(dragCopy|dragMove|dragAsk))
			send(a, 2, 0, words(25))
			send(a, 25, 1, words(11, 0, 0))
			send(a, 25, 6, nil)
			event(a, 11, 0)
			send(a, 22, 0, words(23, 5, 25, 666))
			if s.drag != nil || a.c.selectionSources[23].used {
				t.Fatal("forged serial admitted")
			}
			var serial uint32
			if tc.touch {
				send(a, 21, 1, words(24))
				if e = s.touchDown(epoch, aw, 1, 9, 128, 128); e != nil {
					t.Fatal(e)
				}
				serial = binary.NativeEndian.Uint32(event(a, 24, 0).Body)
				event(a, 24, 3)
			} else {
				send(a, 21, 0, words(24))
				if e = s.pointerMotion(epoch, aw, 1, 128, 128); e != nil {
					t.Fatal(e)
				}
				event(a, 24, 0)
				event(a, 24, 5)
				if e = s.pointerButton(epoch, aw, 1, 272, true); e != nil {
					t.Fatal(e)
				}
				serial = binary.NativeEndian.Uint32(event(a, 24, 3).Body)
				event(a, 24, 5)
			}
			send(a, 22, 0, words(23, 5, 25, serial))
			if tc.touch {
				event(a, 24, 4)
			} else {
				event(a, 24, 1)
				event(a, 24, 5)
			}
			ao := binary.NativeEndian.Uint32(event(a, 22, 0).Body)
			event(a, ao, 0)
			event(a, ao, 1)
			event(a, 22, 1)
			if s.drag == nil || s.drag.source == nil || s.drag.origin != a.c {
				t.Fatal("drag not started")
			}
			if e = s.pointerMotion(epoch+1, bw, 1, 128, 128); e == nil {
				t.Fatal("foreign epoch accepted")
			}
			if tc.touch {
				e = s.touchMotion(epoch, bw, 1, 9, 128, 128)
			} else {
				e = s.pointerMotion(epoch, bw, 1, 128, 128)
			}
			if e != nil {
				t.Fatal(e)
			}
			event(a, 22, 2)
			event(a, 23, 0)
			event(a, 23, 5)
			bo := binary.NativeEndian.Uint32(event(b, 22, 0).Body)
			event(b, bo, 0)
			if !bytes.Equal(event(b, bo, 1).Body, words(dragCopy|dragMove|dragAsk)) {
				t.Fatal("source actions")
			}
			enter := binary.NativeEndian.Uint32(event(b, 22, 1).Body)
			if s.seat.client != a.c || s.selection.focus != a.c || s.drag.target != b.c {
				t.Fatal("drag target got normal focus")
			}
			l, x, y, hidden, shape, e := s.cursorFrame(epoch, bw, 1)
			if e != nil || l == nil || hidden || shape != 0 || x != 0 || y != 0 {
				t.Fatal("drag icon", x, y, e)
			}
			pixel := make([]byte, 8)
			_, e = l.ReadAt(pixel, 0)
			_ = l.Release()
			if e != nil || !bytes.Equal(pixel, []byte{255, 0, 0, 255, 0, 0, 255, 255}) {
				t.Fatalf("icon pixel %v %v", pixel, e)
			}
			// Stale source-side offer has lost all transfer authority.
			rd, wr, e := os.Pipe()
			if e != nil {
				t.Fatal(e)
			}
			send(a, ao, 1, strarg("text/plain"), wr)
			wr.Close()
			_ = rd.SetReadDeadline(time.Now().Add(time.Second))
			raw, e := io.ReadAll(rd)
			rd.Close()
			if e != nil || len(raw) != 0 {
				t.Fatal("stale offer leaked data", e)
			}
			send(b, bo, 0, append(words(enter+1), strarg("text/plain")...))
			if s.drag.mime != "" {
				t.Fatal("forged enter serial accepted")
			}
			send(b, bo, 0, append(words(enter), strarg("text/plain")...))
			event(a, 23, 0)
			action := uint32(dragCopy)
			if tc.ask {
				action = dragAsk
			}
			send(b, bo, 4, words(dragCopy|dragMove|dragAsk, action))
			if !bytes.Equal(event(b, bo, 2).Body, words(action)) {
				t.Fatal("target action")
			}
			if !bytes.Equal(event(a, 23, 5).Body, words(action)) {
				t.Fatal("source action")
			}
			if tc.cancel {
				// Transfer is started but no source data supplied; revocation must cancel
				// both active drag and its outstanding anonymous pipe.
				rd, wr, e = os.Pipe()
				if e != nil {
					t.Fatal(e)
				}
				send(b, bo, 1, strarg("text/plain"), wr)
				wr.Close()
				event(a, 23, 1)
				fds, e := a.w.TakeFDs(1)
				if e != nil {
					t.Fatal(e)
				}
				defer fds[0].Close()
				if e = s.endInputLease(epoch); e != nil {
					t.Fatal(e)
				}
				event(b, 22, 2)
				event(a, 23, 2)
				_ = rd.SetReadDeadline(time.Now().Add(time.Second))
				raw, e = io.ReadAll(rd)
				rd.Close()
				if e != nil || len(raw) != 0 || s.drag != nil || len(s.selection.transfers) != 0 {
					t.Fatal("revocation failed", e)
				}
				return
			}
			if tc.touch {
				if e = s.touchUp(epoch, aw, 1, 9); e == nil {
					t.Fatal("stale window drop")
				}
				e = s.touchUp(epoch, bw, 1, 9)
			} else {
				if e = s.pointerButton(epoch, aw, 1, 272, false); e == nil {
					t.Fatal("stale window drop")
				}
				e = s.pointerButton(epoch, bw, 1, 272, false)
			}
			if e != nil {
				t.Fatal(e)
			}
			event(b, 22, 4)
			event(a, 23, 3)
			if tc.ask {
				send(b, bo, 4, words(dragCopy|dragMove, dragMove))
			}
			rd, wr, e = os.Pipe()
			if e != nil {
				t.Fatal(e)
			}
			send(b, bo, 1, strarg("text/plain"), wr)
			wr.Close()
			event(a, 23, 1)
			fds, e := a.w.TakeFDs(1)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = fds[0].Write([]byte("Nelvi drag")); e != nil {
				t.Fatal(e)
			}
			fds[0].Close()
			_ = rd.SetReadDeadline(time.Now().Add(2 * time.Second))
			raw, e = io.ReadAll(rd)
			rd.Close()
			if e != nil || string(raw) != "Nelvi drag" {
				t.Fatal("drag data", string(raw), e)
			}
			send(b, bo, 3, nil)
			if tc.ask && !bytes.Equal(event(a, 23, 5).Body, words(dragMove)) {
				t.Fatal("ask final action")
			}
			event(a, 23, 4)
			if s.drag != nil || len(s.selection.transfers) != 0 {
				t.Fatal("drag not cleaned")
			}
			if e = s.pointerMotion(epoch, bw, 1, 128, 128); e == nil {
				t.Fatal("ordinary input authority leaked to target")
			}
			send(b, bo, 2, nil)
		})
	}
}
