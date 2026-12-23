//go:build linux

package nwc

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"nelvi.host/internal/services/native-runtime/common"
	"nelvi.host/internal/services/native-runtime/ngs"
	"os"
	"testing"
	"time"
)

func TestNGSActualWaylandCommitAndReconnect(t *testing.T) {
	a, b := sockets(t)
	_ = a.SetDeadline(time.Now().Add(8 * time.Second))
	c, e := NewCoreClient(b, windowActionFixture(t))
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
			t.Fatal(e)
		}
	}
	event := func(id uint32, op uint16) []byte {
		t.Helper()
		m, e := w.Read()
		if e != nil || m.Object != id || m.Opcode != op {
			t.Fatalf("event %d/%d got %+v %v", id, op, m, e)
		}
		return m.Body
	}
	for id, o := range map[uint32]Object{2: {ID: 2, Version: 4, Interface: "wl_compositor"}, 3: {ID: 3, Version: 1, Interface: "wl_shm"}, 7: {ID: 7, Version: 3, Interface: "xdg_wm_base"}} {
		c.d.objects.live[id] = o
	}
	send(2, 0, words(5))
	send(7, 2, words(8, 5))
	send(8, 1, words(9))
	send(5, 6, nil)
	event(9, 0)
	send(8, 4, event(8, 0))
	f := pool(t, words(0xff0000, 0x0000ff, 0xff0000, 0x0000ff))
	send(3, 0, words(10, 16), f)
	send(10, 0, words(11, 0, 2, 2, 8, 1))
	send(5, 1, words(11, 0, 0))
	send(5, 6, nil)
	event(11, 0)
	wid := c.surfaces[5].windowID
	if wid == 0 {
		t.Fatal("not mapped")
	}
	want := []byte{255, 0, 0, 255, 0, 0, 255, 255, 255, 0, 0, 255, 0, 0, 255, 255}
	le := binary.LittleEndian
	for ep := uint64(11); ep <= 12; ep++ {
		client, server := sockets(t)
		_ = client.SetDeadline(time.Now().Add(3 * time.Second))
		done := make(chan error, 1)
		go func() {
			done <- ngs.Serve(context.Background(), server, ep, graphicsSource{c.session}, c.session.pipeline.budget)
		}()
		write := func(typ uint16, epoch, seq uint64, p []byte) {
			t.Helper()
			h, e := (common.Header{Protocol: common.NGS, Type: typ, Epoch: epoch, Sequence: seq, Length: uint32(len(p))}).Marshal()
			if e != nil {
				t.Fatal(e)
			}
			if _, e = client.Write(append(h[:], p...)); e != nil {
				t.Fatal(e)
			}
		}
		read := func(typ uint16) []byte {
			t.Helper()
			h, e := common.ReadHeader(client, common.NGS, common.MaxNGSPayload)
			if e != nil || h.Type != typ || h.Epoch != ep {
				t.Fatalf("header %+v %v want %d", h, e, typ)
			}
			p := make([]byte, h.Length)
			if _, e = io.ReadFull(client, p); e != nil {
				t.Fatal(e)
			}
			return p
		}
		write(common.MessageHello, 0, 0, []byte{1, 0, 1, 0, 1, 0, 0, 0})
		read(common.MessageWelcome)
		write(common.NGSPrivateStart, ep, 1, append(le.AppendUint64(nil, 99), 0, 0))
		snap := read(ngs.Snapshot)
		if le.Uint16(snap) != 1 || le.Uint64(snap[2:]) != wid {
			t.Fatal("snapshot")
		}
		full := read(ngs.FrameFull)
		if !bytes.Equal(full[37:], want) {
			t.Fatalf("pixels %x", full[37:])
		}
		read(ngs.Cursor)
		read(ngs.StateReady)
		write(ngs.FrameAck, ep, 2, full[:24])
		if ep == 11 {
			write(ngs.WindowAction, ep, 3, append(le.AppendUint64(nil, wid), 5))
			update := read(ngs.WindowUpdate)
			if le.Uint16(update[61:])&8 == 0 {
				t.Fatal("minimization not published")
			}
		}
		_ = client.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("stream leak")
		}
		if c.surfaces[5].windowID != wid {
			t.Fatal("disconnect retired window")
		}
	}
}
