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

func TestToplevelConfigureCommitRemap(t *testing.T) {
	p, e := NewSoftwarePipeline()
	if e != nil {
		t.Fatal(e)
	}
	defer p.Close()
	s, e := NewToplevel(p, 17)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	pixels := make([]byte, 16)
	for i := 0; i < 4; i++ {
		binary.NativeEndian.PutUint32(pixels[i*4:], 0x00112233+uint32(i))
	}
	file := pool(t, pixels)
	shm, e := NewSHMPool(file, 16)
	if e != nil {
		t.Fatal(e)
	}
	defer shm.Destroy()
	b, e := shm.CreateBuffer(21, 0, 2, 2, 8, XRGB8888)
	if e != nil {
		t.Fatal(e)
	}
	defer b.Destroy()
	if e = s.Configure(1); !errors.Is(e, ErrSurface) {
		t.Fatal(e)
	}
	if e = s.Attach(b); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Commit(context.Background()); !errors.Is(e, ErrSurface) {
		t.Fatal(e)
	}
	if p.Used() != 0 {
		t.Fatal("unconfigured commit allocated pixels")
	}
	if e = s.Attach(nil); e != nil {
		t.Fatal(e)
	}
	r, e := s.Commit(context.Background())
	if e != nil || !r.NeedsConfigure {
		t.Fatal(r, e)
	}
	if e = s.Configure(10); e != nil {
		t.Fatal(e)
	}
	if e = s.Configure(11); e != nil {
		t.Fatal(e)
	}
	if e = s.AckConfigure(12); !errors.Is(e, ErrSurface) {
		t.Fatal(e)
	}
	if e = s.AckConfigure(11); e != nil {
		t.Fatal(e)
	}
	if e = s.AckConfigure(10); !errors.Is(e, ErrSurface) {
		t.Fatal(e)
	}
	if e = s.Attach(b); e != nil {
		t.Fatal(e)
	}
	shm.Destroy() // pool object gone; buffer keeps FD alive
	r, e = s.Commit(context.Background())
	if e != nil || !r.Mapped || !r.Composed || r.ReleaseBuffer != 21 || r.WindowID == 0 {
		t.Fatal(r, e)
	}
	first := r.WindowID
	frame, e := p.Frame(first)
	if e != nil {
		t.Fatal(e)
	}
	defer frame.Release()
	want := []byte{0x11, 0x22, 0x33, 255, 0x11, 0x22, 0x34, 255, 0x11, 0x22, 0x35, 255, 0x11, 0x22, 0x36, 255}
	got := make([]byte, 16)
	if _, e = frame.ReadAt(got, 0); e != nil || !bytes.Equal(got, want) {
		t.Fatal(got, e)
	}
	// A bad scale cannot replace the last valid image.
	if e = s.SetBufferScale(3); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Commit(context.Background()); !errors.Is(e, ErrSurface) {
		t.Fatal(e)
	}
	current, _ := p.Frame(first)
	m, _ := current.Metadata()
	_ = current.Release()
	if m.FrameID != 1 {
		t.Fatal(m)
	}
	if e = s.SetBufferScale(2); e != nil {
		t.Fatal(e)
	}
	if e = s.SetTransform(nga.Rotate90); e != nil {
		t.Fatal(e)
	}
	if e = s.SetOutputScale(240); e != nil {
		t.Fatal(e)
	}
	r, e = s.Commit(context.Background())
	if e != nil || r.Mapped || r.ReleaseBuffer != 0 || r.WindowID != first {
		t.Fatal(r, e)
	}
	current, _ = p.Frame(first)
	m, _ = current.Metadata()
	_ = current.Release()
	if m.Geometry.RootWidth != 1 || m.Geometry.Scale != 240 || m.FrameID != 2 || m.Geometry.Revision != 2 {
		t.Fatal(m)
	}
	if e = s.Attach(nil); e != nil {
		t.Fatal(e)
	}
	r, e = s.Commit(context.Background())
	if e != nil || !r.Unmapped || r.WindowID != first {
		t.Fatal(r, e)
	}
	if _, e = p.Frame(first); !errors.Is(e, common.ErrIdentity) {
		t.Fatal(e)
	}
	if e = s.Attach(b); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Commit(context.Background()); !errors.Is(e, ErrSurface) {
		t.Fatal(e)
	}
	if e = s.Attach(nil); e != nil {
		t.Fatal(e)
	}
	r, e = s.Commit(context.Background())
	if e != nil || !r.NeedsConfigure {
		t.Fatal(r, e)
	}
	if e = s.Configure(20); e != nil {
		t.Fatal(e)
	}
	if e = s.AckConfigure(20); e != nil {
		t.Fatal(e)
	}
	if e = s.Attach(b); e != nil {
		t.Fatal(e)
	}
	b.Destroy() // pending reference retains FD, release event forbidden for destroyed ID
	r, e = s.Commit(context.Background())
	if e != nil || !r.Mapped || r.WindowID <= first || r.ReleaseBuffer != 0 {
		t.Fatal(r, e)
	}
	if _, e = file.Stat(); !errors.Is(e, os.ErrClosed) {
		t.Fatalf("pool FD leaked: %v", e)
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	if e = frame.Release(); e != nil {
		t.Fatal(e)
	}
	if p.Used() != 0 {
		t.Fatal(p.Used())
	}
}

func TestSHMPoolResizeAndFailureOwnership(t *testing.T) {
	f := pool(t, make([]byte, 16))
	if _, e := NewSHMPool(f, 17); !errors.Is(e, ErrSHM) {
		t.Fatal(e)
	}
	if _, e := f.Stat(); !errors.Is(e, os.ErrClosed) {
		t.Fatal(e)
	}
	f = pool(t, make([]byte, 16))
	p, e := NewSHMPool(f, 8)
	if e != nil {
		t.Fatal(e)
	}
	defer p.Destroy()
	if e = p.Resize(4); !errors.Is(e, ErrSHM) {
		t.Fatal(e)
	}
	if e = p.Resize(17); !errors.Is(e, ErrSHM) {
		t.Fatal(e)
	}
	if _, e = p.CreateBuffer(1, 0, 2, 2, 8, XRGB8888); !errors.Is(e, ErrSHM) {
		t.Fatal(e)
	}
	if e = p.Resize(16); e != nil {
		t.Fatal(e)
	}
	b, e := p.CreateBuffer(1, 0, 2, 2, 8, XRGB8888)
	if e != nil {
		t.Fatal(e)
	}
	defer b.Destroy()
	a, e := b.Attach()
	if e != nil {
		t.Fatal(e)
	}
	defer a.Release()
	if e = f.Truncate(4); e != nil {
		t.Fatal(e)
	}
	pipeline, _ := NewSoftwarePipeline()
	defer pipeline.Close()
	if _, _, e = a.Import(pipeline, 1, 1); !errors.Is(e, ErrSHM) {
		t.Fatal(e)
	}
	if pipeline.Used() != 0 {
		t.Fatal(pipeline.Used())
	}
}

func TestToplevelInverseBufferTransforms(t *testing.T) {
	// Deliberately non-square buffer with six distinct red values, in
	// row-major order. Expected surface pixels are the inverse of the
	// client-declared Wayland transformation, not NGA's forward transform.
	cases := []struct {
		transform nga.Transform
		w, h      uint32
		want      []byte
	}{
		{nga.Normal, 2, 3, []byte{1, 2, 3, 4, 5, 6}},
		{nga.Rotate90, 3, 2, []byte{5, 3, 1, 6, 4, 2}},
		{nga.Rotate180, 2, 3, []byte{6, 5, 4, 3, 2, 1}},
		{nga.Rotate270, 3, 2, []byte{2, 4, 6, 1, 3, 5}},
		{nga.Flipped, 2, 3, []byte{2, 1, 4, 3, 6, 5}},
		{nga.Flipped90, 3, 2, []byte{1, 3, 5, 2, 4, 6}},
		{nga.Flipped180, 2, 3, []byte{5, 6, 3, 4, 1, 2}},
		{nga.Flipped270, 3, 2, []byte{6, 4, 2, 5, 3, 1}},
	}
	p, err := NewSoftwarePipeline()
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	s, err := NewToplevel(p, 17)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if _, err = s.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = s.Configure(1); err != nil {
		t.Fatal(err)
	}
	if err = s.AckConfigure(1); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 24)
	for i := 0; i < 6; i++ {
		binary.NativeEndian.PutUint32(data[i*4:], uint32(i+1)<<16)
	}
	shm, err := NewSHMPool(pool(t, data), 24)
	if err != nil {
		t.Fatal(err)
	}
	defer shm.Destroy()
	b, err := shm.CreateBuffer(21, 0, 2, 3, 8, XRGB8888)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Destroy()
	if err = s.Attach(b); err != nil {
		t.Fatal(err)
	}
	var wid uint64
	for _, c := range cases {
		if err = s.SetTransform(c.transform); err != nil {
			t.Fatal(err)
		}
		r, err := s.Commit(ctx)
		if err != nil {
			t.Fatal(c.transform, err)
		}
		if wid == 0 {
			wid = r.WindowID
		} else if wid != r.WindowID {
			t.Fatal("window changed")
		}
		frame, err := p.Frame(wid)
		if err != nil {
			t.Fatal(err)
		}
		meta, err := frame.Metadata()
		if err != nil {
			t.Fatal(err)
		}
		w, h, _, err := meta.Geometry.PhysicalSize()
		if err != nil || w != c.w || h != c.h {
			t.Fatal(c.transform, w, h, err)
		}
		got := make([]byte, 24)
		if _, err = frame.ReadAt(got, 0); err != nil {
			t.Fatal(err)
		}
		if err = frame.Release(); err != nil {
			t.Fatal(err)
		}
		var want []byte
		for _, v := range c.want {
			want = append(want, v, 0, 0, 255)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("buffer transform %d: got %v want %v", c.transform, got, want)
		}
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if p.Used() != 0 {
		t.Fatal("pixel allocation leaked", p.Used())
	}
}
