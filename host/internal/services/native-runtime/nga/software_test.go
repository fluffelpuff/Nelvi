package nga

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"nelvi.host/internal/services/native-runtime/common"
)

func rect(x, y int32, w, h uint32) common.Rect { return common.Rect{X: x, Y: y, Width: w, Height: h} }
func geom(w, h uint32) common.Geometry {
	return common.Geometry{RootWidth: w, RootHeight: h, Canvas: rect(0, 0, w, h), Scale: 120, Revision: 1}
}
func snapshot(t *testing.T, b *common.Budget, g common.Geometry, px []byte) *common.Lease {
	t.Helper()
	l, e := common.ReadSnapshot(b, common.SnapshotMetadata{WindowID: 1, FrameID: 1, Geometry: g}, bytes.NewReader(px))
	if e != nil {
		t.Fatal(e)
	}
	return l
}
func pixels(t *testing.T, l *common.Lease) []byte {
	t.Helper()
	m, e := l.Metadata()
	if e != nil {
		t.Fatal(e)
	}
	_, _, n, e := m.Geometry.PhysicalSize()
	if e != nil {
		t.Fatal(e)
	}
	p := make([]byte, n)
	if _, e = l.ReadAt(p, 0); e != nil {
		t.Fatal(e)
	}
	return p
}
func TestSoftwareBlendPopupClipFractional(t *testing.T) {
	b := common.NewBudget(1024)
	s, _ := NewSoftware(b)
	defer s.Close()
	bg := snapshot(t, b, geom(1, 1), []byte{0, 0, 255, 255})
	defer bg.Release()
	fg := snapshot(t, b, geom(1, 1), []byte{128, 0, 0, 128})
	defer fg.Release()
	g := geom(2, 1)
	g.Canvas = rect(-1, 0, 3, 1)
	g.Scale = 180
	clip := rect(0, 0, 1, 1)
	scene := Scene{WindowID: 2, FrameID: 1, Geometry: g, Layers: []Layer{
		{Image: bg, Source: rect(0, 0, 1, 1), Destination: rect(-1, 0, 3, 1), Opacity: 255},
		{Image: fg, Source: rect(0, 0, 1, 1), Destination: rect(-1, 0, 2, 1), Clip: &clip, Opacity: 255},
	}}
	l, e := s.Compose(context.Background(), scene, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer l.Release()
	// Canvas width ceil(3*1.5)=5; root x=0 maps to physical x=2,
	// root x=1 maps to x=3. Only x=2 is blended in both output rows.
	want := bytes.Repeat([]byte{0, 0, 255, 255}, 10)
	for _, i := range []int{2, 7} {
		copy(want[i*4:], []byte{128, 0, 127, 255})
	}
	if got := pixels(t, l); !bytes.Equal(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	m, _ := l.Metadata()
	if len(m.Damage) != 1 || m.Damage[0] != rect(0, 0, 5, 2) {
		t.Fatal(m)
	}
	if b.Used() != 48 {
		t.Fatalf("unexpected retained budget %d", b.Used())
	}
}
func TestAllWaylandTransforms(t *testing.T) {
	// Input 2x3: 1 2 / 3 4 / 5 6.
	cases := []struct {
		t    Transform
		w, h uint32
		want []byte
	}{
		{Normal, 2, 3, []byte{1, 2, 3, 4, 5, 6}},
		{Rotate90, 3, 2, []byte{2, 4, 6, 1, 3, 5}},
		{Rotate180, 2, 3, []byte{6, 5, 4, 3, 2, 1}},
		{Rotate270, 3, 2, []byte{5, 3, 1, 6, 4, 2}},
		{Flipped, 2, 3, []byte{2, 1, 4, 3, 6, 5}},
		{Flipped90, 3, 2, []byte{1, 3, 5, 2, 4, 6}},
		{Flipped180, 2, 3, []byte{5, 6, 3, 4, 1, 2}},
		{Flipped270, 3, 2, []byte{6, 4, 2, 5, 3, 1}},
	}
	b := common.NewBudget(1024)
	s, _ := NewSoftware(b)
	defer s.Close()
	var input []byte
	for i := byte(1); i <= 6; i++ {
		input = append(input, i, 0, 0, 255)
	}
	src := snapshot(t, b, geom(2, 3), input)
	defer src.Release()
	for _, c := range cases {
		l, e := s.Compose(context.Background(), Scene{WindowID: 1, FrameID: 1, Geometry: geom(c.w, c.h), Layers: []Layer{{Image: src, Source: rect(0, 0, c.w, c.h), Destination: rect(0, 0, c.w, c.h), Transform: c.t, Opacity: 255}}}, nil)
		if e != nil {
			t.Fatal(c.t, e)
		}
		var got []byte
		for i, v := range pixels(t, l) {
			if i%4 == 0 {
				got = append(got, v)
			}
		}
		_ = l.Release()
		if !bytes.Equal(got, c.want) {
			t.Fatalf("transform %d got %v want %v", c.t, got, c.want)
		}
	}
	if b.Used() != 24 {
		t.Fatal(b.Used())
	}
}
func TestSoftwareRejectsWithoutLeaking(t *testing.T) {
	b := common.NewBudget(8)
	s, _ := NewSoftware(b)
	src := snapshot(t, b, geom(1, 1), []byte{1, 2, 3, 255})
	defer src.Release()
	scene := Scene{WindowID: 1, FrameID: 1, Geometry: geom(1, 1), Layers: []Layer{{Image: src, Source: rect(0, 0, 1, 1), Destination: rect(0, 0, 1, 1), Opacity: 254}}}
	if _, e := s.Compose(context.Background(), scene, nil); !errors.Is(e, common.ErrBudget) {
		t.Fatal(e)
	}
	scene.Layers[0].Source.Width = 2
	if _, e := s.Compose(context.Background(), scene, nil); !errors.Is(e, ErrScene) {
		t.Fatal(e)
	}
	if b.Used() != 4 {
		t.Fatal(b.Used())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := s.Compose(ctx, scene, nil); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	_ = s.Close()
	if _, e := s.Compose(context.Background(), scene, nil); !errors.Is(e, ErrClosed) {
		t.Fatal(e)
	}
}
func Test4KSoftwareBudget(t *testing.T) {
	b := common.NewBudget(common.GraphicsBudget)
	s, _ := NewSoftware(b)
	defer s.Close()
	g := geom(3840, 2160)
	p := bytes.Repeat([]byte{1, 2, 3, 255}, 3840*2160)
	src := snapshot(t, b, g, p)
	defer src.Release()
	l, e := s.Compose(context.Background(), Scene{WindowID: 1, FrameID: 1, Geometry: g, Layers: []Layer{{Image: src, Source: g.Canvas, Destination: g.Canvas, Opacity: 255}}}, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer l.Release()
	var last [4]byte
	if _, e = l.ReadAt(last[:], int64(len(p)-4)); e != nil || !bytes.Equal(last[:], p[:4]) {
		t.Fatal(last, e)
	}
	if b.Used() != uint64(len(p)) {
		t.Fatal(b.Used())
	}
}
