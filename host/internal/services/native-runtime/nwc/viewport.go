package nwc

import (
	"nelvi.host/internal/services/native-runtime/common"
	"nelvi.host/internal/services/native-runtime/nga"
)

// Viewport fields are surface double-buffered. Source uses Wayland 24.8
// coordinates after buffer transform and scale; destination is logical pixels.
type viewportCommitError uint32

func (e viewportCommitError) Error() string { return "native graphics: invalid viewport geometry" }

type viewportState struct {
	sourceSet, destinationSet bool
	x, y, w, h                int32
	width, height             uint32
}

// surfaceLayer is shared by root, subsurface, popup, cursor and drag icon
// rendering. Validate against transformed buffer dimensions before sampling.
func surfaceLayer(image *common.Lease, scale int32, transform nga.Transform, v viewportState) (nga.Layer, error) {
	if image == nil || scale <= 0 {
		return nga.Layer{}, ErrSurface
	}
	m, e := image.Metadata()
	if e != nil {
		return nga.Layer{}, e
	}
	w, h, _, e := m.Geometry.PhysicalSize()
	if e != nil {
		return nga.Layer{}, e
	}
	tr := bufferToSurfaceTransform(transform)
	if tr%2 == 1 {
		w, h = h, w
	}
	q := int64(scale)
	if !v.sourceSet && !v.destinationSet && (int64(w)%q != 0 || int64(h)%q != 0) {
		return nga.Layer{}, ErrSurface
	}
	x, y, cw, ch := int64(0), int64(0), int64(w)*256, int64(h)*256
	if v.sourceSet {
		x, y, cw, ch = int64(v.x)*q, int64(v.y)*q, int64(v.w)*q, int64(v.h)*q
		if x < 0 || y < 0 || cw <= 0 || ch <= 0 || x > int64(w)*256 || y > int64(h)*256 || cw > int64(w)*256-x || ch > int64(h)*256-y {
			return nga.Layer{}, viewportCommitError(2)
		}
	}
	var dw, dh uint32
	if v.destinationSet {
		dw, dh = v.width, v.height
	} else {
		if cw%(256*q) != 0 || ch%(256*q) != 0 {
			return nga.Layer{}, viewportCommitError(1)
		}
		dw, dh = uint32(cw/(256*q)), uint32(ch/(256*q))
	}
	if dw == 0 || dh == 0 || dw > common.MaxWidth || dh > common.MaxHeight {
		return nga.Layer{}, ErrSurface
	}
	l := nga.Layer{Image: image, Source: common.Rect{Width: w, Height: h}, Destination: common.Rect{Width: dw, Height: dh}, Transform: tr, Opacity: 255}
	if v.sourceSet {
		l.FixedSource = &nga.FixedSource{X: x, Y: y, Width: cw, Height: ch}
	}
	return l, nil
}
