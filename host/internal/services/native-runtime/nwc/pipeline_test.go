package nwc

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"testing"

	"nelvi.host/internal/services/native-runtime/common"
	"nelvi.host/internal/services/native-runtime/nga"
)

func geometry(w, h uint32) common.Geometry {
	return common.Geometry{RootWidth: w, RootHeight: h, Canvas: common.Rect{Width: w, Height: h}, Scale: 120, Revision: 1}
}
func pool(t *testing.T, data []byte) *os.File {
	t.Helper()
	f, e := os.CreateTemp(t.TempDir(), "pool")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = f.Close() })
	if _, e = f.Write(data); e != nil {
		t.Fatal(e)
	}
	return f
}
func TestSHMAndWindowPipeline(t *testing.T) {
	p, e := NewSoftwarePipeline()
	if e != nil {
		t.Fatal(e)
	}
	defer p.Close()
	// Offset/padding exercise: two rows, each 12 bytes, with two valid pixels.
	data := make([]byte, 24)
	binary.NativeEndian.PutUint32(data[4:], 0x00112233)
	binary.NativeEndian.PutUint32(data[8:], 0x00445566)
	binary.NativeEndian.PutUint32(data[16:], 0x00778899)
	binary.NativeEndian.PutUint32(data[20:], 0x00aabbcc)
	f := pool(t, data)
	buf := SHMBuffer{File: f, PoolSize: 24, Offset: 4, Stride: 12, Width: 2, Height: 2, Format: XRGB8888}
	g := geometry(2, 2)
	src, e := p.ImportSHM(buf, common.SnapshotMetadata{WindowID: 1, FrameID: 1, Geometry: g})
	if e != nil {
		t.Fatal(e)
	}
	defer src.Release()
	// Mutating guest bytes after snapshot must not affect compositor output.
	if _, e = f.WriteAt(make([]byte, 24), 0); e != nil {
		t.Fatal(e)
	}
	layer := nga.Layer{Image: src, Source: g.Canvas, Destination: g.Canvas, Opacity: 255}
	id, e := p.Map(context.Background(), g, []nga.Layer{layer})
	if e != nil {
		t.Fatal(e)
	}
	old, e := p.Frame(id)
	if e != nil {
		t.Fatal(e)
	}
	defer old.Release()
	want := []byte{0x11, 0x22, 0x33, 255, 0x44, 0x55, 0x66, 255, 0x77, 0x88, 0x99, 255, 0xaa, 0xbb, 0xcc, 255}
	got := make([]byte, 16)
	if _, e = old.ReadAt(got, 0); e != nil || !bytes.Equal(got, want) {
		t.Fatal(got, e)
	}
	bad := layer
	bad.Source.Width = 3
	if e = p.Commit(context.Background(), id, g, []nga.Layer{bad}, nil); !errors.Is(e, nga.ErrScene) {
		t.Fatal(e)
	}
	current, _ := p.Frame(id)
	m, _ := current.Metadata()
	_ = current.Release()
	if m.FrameID != 1 {
		t.Fatal(m)
	}
	// Geometry changes force a full frame and allocate a new revision.
	g.Scale = 180
	if e = p.Commit(context.Background(), id, g, []nga.Layer{layer}, []common.Rect{{Width: 1, Height: 1}}); e != nil {
		t.Fatal(e)
	}
	next, _ := p.Frame(id)
	m, _ = next.Metadata()
	if m.FrameID != 2 || m.Geometry.Revision != 2 || len(m.Damage) != 1 || m.Damage[0].Width != 3 || m.Damage[0].Height != 3 {
		t.Fatal(m)
	}
	_ = next.Release()
	if e = p.Unmap(id); e != nil {
		t.Fatal(e)
	}
	if _, e = p.Frame(id); !errors.Is(e, common.ErrIdentity) {
		t.Fatal(e)
	}
	// Existing transport lease survives unmap until release.
	if _, e = old.ReadAt(got, 0); e != nil || !bytes.Equal(got, want) {
		t.Fatal(got, e)
	}
	fresh, e := p.Map(context.Background(), g, []nga.Layer{layer})
	if e != nil || fresh <= id {
		t.Fatal(fresh, e)
	}
	_ = p.Close()
	if p.Used() != 16 {
		t.Fatal(p.Used())
	}
	_ = old.Release()
	_ = src.Release()
	if p.Used() != 0 {
		t.Fatal(p.Used())
	}
}
func TestSHMBoundsAndAlpha(t *testing.T) {
	b := common.NewBudget(64)
	data := make([]byte, 4)
	binary.NativeEndian.PutUint32(data, 0x80112233)
	f := pool(t, data)
	m := common.SnapshotMetadata{WindowID: 1, FrameID: 1, Geometry: geometry(1, 1)}
	base := SHMBuffer{File: f, PoolSize: 4, Stride: 4, Width: 1, Height: 1, Format: ARGB8888}
	l, e := base.Snapshot(b, m)
	if e != nil {
		t.Fatal(e)
	}
	var got [4]byte
	_, e = l.ReadAt(got[:], 0)
	_ = l.Release()
	if e != nil || got != [4]byte{0x11, 0x22, 0x33, 0x80} {
		t.Fatal(got, e)
	}
	for _, mutate := range []func(*SHMBuffer){func(x *SHMBuffer) { x.Offset = 1 }, func(x *SHMBuffer) { x.PoolSize = 3 }, func(x *SHMBuffer) { x.Stride = 3 }, func(x *SHMBuffer) { x.Width = 3841 }, func(x *SHMBuffer) { x.Format = 2 }, func(x *SHMBuffer) { x.Offset = 1 << 62 }} {
		x := base
		mutate(&x)
		if _, e = x.Snapshot(b, m); !errors.Is(e, ErrSHM) {
			t.Fatal(x, e)
		}
	}
	binary.NativeEndian.PutUint32(data, 0x01020000)
	if _, e = f.WriteAt(data, 0); e != nil {
		t.Fatal(e)
	}
	if _, e = base.Snapshot(b, m); !errors.Is(e, common.ErrLease) {
		t.Fatal(e)
	}
	if e = f.Truncate(1); e != nil {
		t.Fatal(e)
	}
	if _, e = base.Snapshot(b, m); !errors.Is(e, ErrSHM) {
		t.Fatal(e)
	}
	if b.Used() != 0 {
		t.Fatal(b.Used())
	}
}
