//go:build linux

package nga

import (
	"bytes"
	"context"
	"strings"
	"time"

	"nelvi.host/internal/services/native-runtime/common"
)

// Restrict the initial driver family; actual platform/driver support still
// requires device handoff and AC-002 evidence. Never label Mesa software as GPU.
func hardwareDriver(driver, renderer, vendor string) bool {
	switch driver {
	case "iris", "crocus", "radeonsi":
	default:
		return false
	}
	if !safeIdentity(renderer) || !safeIdentity(vendor) {
		return false
	}
	text := strings.ToLower(renderer + " " + vendor)
	for _, s := range []string{"llvmpipe", "softpipe", "swrast", "software", "swiftshader", "lavapipe", "zink", "virgl"} {
		if strings.Contains(text, s) {
			return false
		}
	}
	switch driver {
	case "iris", "crocus":
		return strings.Contains(text, "intel")
	case "radeonsi":
		return strings.Contains(text, "amd") || strings.Contains(text, "radeon")
	}
	return false
}
func safeIdentity(s string) bool {
	if len(s) == 0 || len(s) > 160 {
		return false
	}
	for _, c := range s {
		if c < 32 || c > 126 {
			return false
		}
	}
	return true
}

// Hardware is admitted only after actual draw/readback agrees with the Go
// reference, including transparent background, clipping, transform and blend.
func verifyDevice(d graphicsDevice) error {
	b := common.NewBudget(1 << 20)
	g := common.Geometry{RootWidth: 2, RootHeight: 2, Canvas: common.Rect{Width: 2, Height: 2}, Scale: 120, Revision: 1}
	src := func(p []byte) (*common.Lease, error) {
		return common.ReadSnapshot(b, common.SnapshotMetadata{WindowID: 1, FrameID: 1, Geometry: g}, bytes.NewReader(p))
	}
	a, e := src([]byte{0, 0, 255, 255, 0, 255, 0, 255, 0, 0, 0, 0, 40, 40, 40, 80})
	if e != nil {
		return e
	}
	defer a.Release()
	f, e := src([]byte{128, 0, 0, 128, 0, 0, 0, 0, 0, 0, 60, 60, 200, 100, 0, 255})
	if e != nil {
		return e
	}
	defer f.Release()
	clip := common.Rect{X: 1, Width: 1, Height: 2}
	scene := Scene{WindowID: 1, FrameID: 2, Geometry: g, Layers: []Layer{{Image: a, Source: g.Canvas, Destination: g.Canvas, Opacity: 255}, {Image: f, Source: g.Canvas, Destination: g.Canvas, Clip: &clip, Transform: Rotate90, Opacity: 171}}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sw, _ := NewSoftware(b)
	defer sw.Close()
	want, e := sw.Compose(ctx, scene, nil)
	if e != nil {
		return e
	}
	defer want.Release()
	got, e := renderDevice(ctx, b, d, scene, nil)
	if e != nil {
		return e
	}
	defer got.Release()
	var x, y [16]byte
	if _, e = want.ReadAt(x[:], 0); e != nil {
		return e
	}
	if _, e = got.ReadAt(y[:], 0); e != nil {
		return e
	}
	if x != y {
		return ErrHardwareUnavailable
	}
	return nil
}
