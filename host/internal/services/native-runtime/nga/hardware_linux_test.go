package nga

import (
	"bytes"
	"context"
	"errors"
	"os"
	"syscall"
	"testing"

	"nelvi.host/internal/services/native-runtime/common"
)

// A CPU test double, not evidence that EGL or a physical GPU works.
type referenceDevice struct {
	thread, calls, failAt int
	corrupt, closed       bool
}

func (d *referenceDevice) compose(ctx context.Context, b *common.Budget, w, h uint32, layers []prepared, out []byte) error {
	if syscall.Gettid() != d.thread {
		return errors.New("wrong owner thread")
	}
	d.calls++
	if d.calls == d.failAt {
		return ErrHardwareLost
	}
	n := int64(0)
	for _, l := range layers {
		if l.width*4 > n {
			n = l.width * 4
		}
	}
	r := sceneReader{ctx: ctx, layers: layers, width: int64(w), height: int64(h), row: make([]byte, n)}
	_, e := r.Read(out)
	if d.corrupt {
		out[0] ^= 1
	}
	return e
}
func (d *referenceDevice) observation() BackendObservation {
	return BackendObservation{Name: "hardware"}
}
func (d *referenceDevice) close() error {
	if syscall.Gettid() != d.thread {
		return errors.New("wrong close thread")
	}
	d.closed = true
	return nil
}
func TestDeviceProofAndFallback(t *testing.T) {
	b := common.NewBudget(common.GraphicsBudget)
	d := &referenceDevice{failAt: 3}
	released := false
	r, e := startHardware(b, func() (graphicsDevice, error) { d.thread = syscall.Gettid(); return d, nil }, func() { released = true }, nil)
	if e != nil {
		t.Fatal(e)
	}
	f, e := NewFallback(b, r)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	g := common.Geometry{RootWidth: 2, RootHeight: 2, Canvas: common.Rect{Width: 2, Height: 2}, Scale: 120, Revision: 1}
	pix := bytes.Repeat([]byte{20, 40, 60, 255}, 4)
	src, e := common.ReadSnapshot(b, common.SnapshotMetadata{WindowID: 1, FrameID: 1, Geometry: g}, bytes.NewReader(pix))
	if e != nil {
		t.Fatal(e)
	}
	defer src.Release()
	s := Scene{WindowID: 1, FrameID: 2, Geometry: g, Layers: []Layer{{Image: src, Source: g.Canvas, Destination: g.Canvas, Opacity: 255}}}
	for i := 0; i < 2; i++ {
		s.FrameID = uint64(i + 2)
		l, e := f.Compose(context.Background(), s, []common.Rect{{Width: 1, Height: 1}})
		if e != nil {
			t.Fatal(e)
		}
		got := make([]byte, 16)
		_, e = l.ReadAt(got, 0)
		m, me := l.Metadata()
		l.Release()
		if e != nil || me != nil || !bytes.Equal(got, pix) || m.RendererGeneration != uint64(1-i) {
			t.Fatal(m, got, e)
		}
	}
	if !released || !d.closed || f.Backend().Name != "software" {
		t.Fatal("cleanup or fallback missing")
	}
	bad := &referenceDevice{corrupt: true}
	released = false
	_, e = startHardware(b, func() (graphicsDevice, error) { bad.thread = syscall.Gettid(); return bad, nil }, func() { released = true }, nil)
	if !errors.Is(e, ErrHardwareUnavailable) || !released || !bad.closed {
		t.Fatal(e, released, bad.closed)
	}
}
func TestDeviceRejectsNonDRMAndSoftwareIdentity(t *testing.T) {
	f, e := os.OpenFile("/dev/null", os.O_RDWR, 0)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	var st syscall.Stat_t
	if e = syscall.Fstat(int(f.Fd()), &st); e != nil {
		t.Fatal(e)
	}
	proof := RenderNodeIdentity{Device: uint64(st.Dev), Inode: st.Ino, Rdev: 226<<8 | 128}
	if _, e = NewHardware(common.NewBudget(common.GraphicsBudget), f, proof, func() {}); !errors.Is(e, ErrDevice) {
		t.Fatal(e)
	}
	if hardwareDriver("iris", "llvmpipe Intel", "Mesa") || hardwareDriver("unknown", "Intel GPU", "Mesa") || !hardwareDriver("iris", "Mesa Intel(R) Graphics", "Intel") || !hardwareDriver("radeonsi", "AMD Radeon", "AMD") {
		t.Fatal("driver classification")
	}
}
