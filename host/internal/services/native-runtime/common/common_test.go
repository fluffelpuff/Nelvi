package common

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"sync"
	"testing"
)

func TestGeometryPhysicalPopupAndBounds(t *testing.T) {
	g := Geometry{RootWidth: 800, RootHeight: 600, Canvas: Rect{X: -20, Y: -10, Width: 840, Height: 640}, Scale: 150, Revision: 1}
	w, h, n, e := g.PhysicalSize()
	if e != nil || w != 1050 || h != 800 || n != 3360000 {
		t.Fatalf("geometry: %d %d %d %v", w, h, n, e)
	}
	g = Geometry{RootWidth: 3840, RootHeight: 2160, Canvas: Rect{Width: 3840, Height: 2160}, Scale: 120, Revision: 1}
	_, _, n, e = g.PhysicalSize()
	if e != nil || n != 33177600 {
		t.Fatalf("4K %d %v", n, e)
	}
	for _, bad := range []Geometry{{}, {RootWidth: 1, RootHeight: 1, Canvas: Rect{Width: ^uint32(0), Height: 1}, Scale: 480, Revision: 1}, {RootWidth: 100, RootHeight: 100, Canvas: Rect{X: -1, Width: 100, Height: 100}, Scale: 120, Revision: 1}, {RootWidth: 1, RootHeight: 1, Canvas: Rect{X: 1, Width: 1, Height: 1}, Scale: 120, Revision: 1}, {RootWidth: 3840, RootHeight: 2160, Canvas: Rect{Width: 3840, Height: 2160}, Scale: 121, Revision: 1}} {
		if _, _, _, e := bad.PhysicalSize(); e == nil {
			t.Fatalf("accepted invalid geometry %+v", bad)
		}
	}
	if ContainsPhysical(Rect{X: 1, Width: ^uint32(0), Height: 1}, 3840, 2160) || ContainsPhysical(Rect{X: -1, Width: 1, Height: 1}, 3840, 2160) {
		t.Fatal("bad damage accepted")
	}
}
func TestSnapshotLeaseAndBudget(t *testing.T) {
	m := SnapshotMetadata{WindowID: 1, FrameID: 1, Geometry: Geometry{RootWidth: 2, RootHeight: 1, Canvas: Rect{Width: 2, Height: 1}, Scale: 120, Revision: 1}, Damage: []Rect{{Width: 2, Height: 1}}}
	b := NewBudget(8)
	pixels := []byte{1, 2, 3, 255, 0, 0, 0, 0}
	l, e := ReadSnapshot(b, m, bytes.NewReader(pixels))
	if e != nil || b.Used() != 8 {
		t.Fatal(e, b.Used())
	}
	if _, e = ReadSnapshot(b, m, bytes.NewReader(pixels)); !errors.Is(e, ErrBudget) {
		t.Fatal("budget not enforced", e)
	}
	m.Damage[0].Width = 1
	pixels[0] = 255
	shared, e := l.Acquire()
	if e != nil {
		t.Fatal(e)
	}
	copied := *l
	if e = l.Release(); e != nil || b.Used() != 8 {
		t.Fatal(e, b.Used())
	}
	if e = copied.Release(); !errors.Is(e, ErrLease) {
		t.Fatal("copy double release", e)
	}
	got, e := shared.Metadata()
	if e != nil || got.Damage[0].Width != 2 {
		t.Fatal(got, e)
	}
	got.Damage[0].Width = 1
	again, _ := shared.Metadata()
	if again.Damage[0].Width != 2 {
		t.Fatal("mutable metadata")
	}
	out := make([]byte, 8)
	if n, e := shared.ReadAt(out, 0); n != 8 || e != nil || out[0] != 1 {
		t.Fatal(n, e, out)
	}
	if e = shared.Release(); e != nil || b.Used() != 0 {
		t.Fatal(e, b.Used())
	}
	if _, e = ReadSnapshot(b, m, bytes.NewReader([]byte{0})); !errors.Is(e, io.ErrUnexpectedEOF) || b.Used() != 0 {
		t.Fatal("short source leaked budget", e, b.Used())
	}
	if _, e = ReadSnapshot(b, m, bytes.NewReader([]byte{1, 0, 0, 0, 0, 0, 0, 0})); !errors.Is(e, ErrLease) || b.Used() != 0 {
		t.Fatal("invalid alpha leaked budget", e, b.Used())
	}
}
func TestSnapshotConcurrentRelease(t *testing.T) {
	b := NewBudget(4)
	m := SnapshotMetadata{WindowID: 1, FrameID: 1, Geometry: Geometry{RootWidth: 1, RootHeight: 1, Canvas: Rect{Width: 1, Height: 1}, Scale: 120, Revision: 1}}
	l, e := ReadSnapshot(b, m, bytes.NewReader([]byte{0, 0, 0, 255}))
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		c, e := l.Acquire()
		if e != nil {
			t.Fatal(e)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			p := make([]byte, 4)
			if _, e := c.ReadAt(p, 0); e != nil {
				t.Error(e)
			}
			if e := c.Release(); e != nil {
				t.Error(e)
			}
		}()
	}
	if e = l.Release(); e != nil {
		t.Fatal(e)
	}
	wg.Wait()
	if b.Used() != 0 {
		t.Fatal(b.Used())
	}
}
func TestWindowAndEpochIdentity(t *testing.T) {
	var ids WindowIDs
	for i := 1; i <= MaxWindows; i++ {
		n, e := ids.Map()
		if e != nil || n != uint64(i) {
			t.Fatal(n, e)
		}
	}
	if _, e := ids.Map(); e == nil {
		t.Fatal("window ceiling")
	}
	if e := ids.Unmap(1); e != nil || ids.Contains(1) {
		t.Fatal(e)
	}
	if e := ids.Unmap(1); e == nil {
		t.Fatal("double unmap")
	}
	if n, e := ids.Map(); e != nil || n != 65 {
		t.Fatal(n, e)
	}
	var epochs Epochs
	seen := map[uint64]bool{}
	for i := 0; i < 128; i++ {
		v, e := epochs.Next()
		if e != nil || v == 0 || seen[v] {
			t.Fatal(v, e)
		}
		seen[v] = true
	}
}
func TestEnvelopeGoldenAndInvalid(t *testing.T) {
	h := Header{Protocol: NGS, Type: 20, Length: 3, Epoch: 0x0102030405060708, Sequence: 2}
	b, e := h.Marshal()
	if e != nil {
		t.Fatal(e)
	}
	want := []byte{'N', 'G', 'S', '1', 1, 0, 20, 0, 0, 0, 0, 0, 3, 0, 0, 0, 8, 7, 6, 5, 4, 3, 2, 1, 2, 0, 0, 0, 0, 0, 0, 0}
	if !bytes.Equal(b[:], want) {
		t.Fatalf("%x", b)
	}
	msg := append(b[:], 1, 2, 3)
	got, p, e := ParseMessage(msg, NGS, MaxNGSPayload+HeaderSize)
	if e != nil || got != h || !bytes.Equal(p, []byte{1, 2, 3}) {
		t.Fatal(got, p, e)
	}
	for _, bad := range [][]byte{msg[:31], msg[:34], append(append([]byte{}, msg...), 1)} {
		if _, _, e := ParseMessage(bad, NGS, MaxNGSPayload+HeaderSize); e == nil {
			t.Fatal("accepted bad framing")
		}
	}
	for _, off := range []int{0, 4, 8} {
		bad := append([]byte{}, b[:]...)
		bad[off] ^= 1
		if _, e := ParseHeader(bad, NGS, MaxNGSPayload); e == nil {
			t.Fatal("accepted invalid header")
		}
	}
	bad := append([]byte{}, b[:]...)
	binary.LittleEndian.PutUint16(bad[6:], 99)
	if _, e := ParseHeader(bad, NGS, MaxNGSPayload); e == nil {
		t.Fatal("unknown type")
	}
	if _, e := ParseHeader(b[:], NMS, MaxNMSPayload); e == nil {
		t.Fatal("wrong protocol")
	}
	if _, _, e := ParseMessage(msg, NGS, 34); e == nil {
		t.Fatal("route cap")
	}
	hello := Header{Protocol: NMS, Type: MessageHello, Length: 8}
	if _, e := hello.Marshal(); e != nil {
		t.Fatal(e)
	}
	hello.Epoch = 1
	if _, e := hello.Marshal(); e == nil {
		t.Fatal("invalid hello")
	}
	s, e := NewOrderedSequence(h.Epoch, h.Sequence)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Advance(h); e != nil {
		t.Fatal(e)
	}
	if e = s.Advance(h); e == nil {
		t.Fatal("replay")
	}
	h.Sequence++
	h.Epoch++
	if e = s.Advance(h); e == nil {
		t.Fatal("foreign epoch")
	}
	h.Epoch--
	if e = s.Advance(h); e != nil {
		t.Fatal(e)
	}
}

func TestR3BrowserBarrierEnvelopeTypes(t *testing.T) {
	for typ := uint16(33); typ <= 38; typ++ {
		h := Header{Protocol: NGS, Type: typ, Epoch: 1, Sequence: 1}
		raw, err := h.Marshal()
		if err != nil {
			t.Fatal(typ, err)
		}
		if _, err = ParseHeader(raw[:], NGS, MaxNGSPayload); err != nil {
			t.Fatal(typ, err)
		}
	}
	if _, err := (Header{Protocol: NGS, Type: 39, Epoch: 1, Sequence: 1}).Marshal(); err == nil {
		t.Fatal("unknown R3 type accepted")
	}
}
