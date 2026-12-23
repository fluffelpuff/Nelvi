package nwc

import (
	"math"

	"nelvi.host/internal/services/native-runtime/common"
)

// xdg_positioner is copied when used, so subsequent requests or destruction
// of the positioner cannot change an already configured popup.
type popupPositioner struct {
	width, height             int32
	anchorRect                common.Rect
	anchor, gravity, adjust   uint32
	offsetX, offsetY          int32
	reactive                  bool
	parentWidth, parentHeight int32
	parentConfigure           uint32
}

// The anchor and gravity enums share the same directional values.
func positionDirection(v uint32) (int64, int64) {
	switch v {
	case 1:
		return 0, -1
	case 2:
		return 0, 1
	case 3:
		return -1, 0
	case 4:
		return 1, 0
	case 5:
		return -1, -1
	case 6:
		return -1, 1
	case 7:
		return 1, -1
	case 8:
		return 1, 1
	default:
		return 0, 0
	}
}
func anchorPoint(start, size, dir int64) int64 {
	if dir < 0 {
		return start
	}
	if dir > 0 {
		return start + size
	}
	return start + size/2
}
func gravityOrigin(point, size, dir int64) int64 {
	if dir < 0 {
		return point - size
	}
	if dir > 0 {
		return point
	}
	return point - size/2
}

// Constraint precedence from xdg-shell: flip, slide, resize. All arithmetic
// remains signed 64 bit until the final checked conversion to wire geometry.
func positionAxis(a, as, size, offset, ad, gd, lo, hi int64, flip, slide, resize bool) (int64, int64, bool) {
	pos := gravityOrigin(anchorPoint(a, as, ad)+offset, size, gd)
	fits := func(p, n int64) bool { return n > 0 && p >= lo && p+n <= hi }
	if fits(pos, size) {
		return pos, size, true
	}
	if flip {
		other := gravityOrigin(anchorPoint(a, as, -ad)+offset, size, -gd)
		if fits(other, size) {
			return other, size, true
		}
	}
	if slide {
		if size <= hi-lo {
			pos = max(lo, min(pos, hi-size))
		} else if gd < 0 {
			pos = hi - size
		} else {
			pos = lo
		}
		if fits(pos, size) {
			return pos, size, true
		}
	}
	if resize {
		end := min(pos+size, hi)
		pos = max(pos, lo)
		size = end - pos
	}
	return pos, size, fits(pos, size)
}

// bounds and parent size are expressed relative to the parent window
// geometry. This is intentionally independent of the renderer and wire ABI.
func (p popupPositioner) place(parentW, parentH uint32, bounds common.Rect) (common.Rect, error) {
	a := p.anchorRect
	if p.width <= 0 || p.height <= 0 || a.Width == 0 || a.Height == 0 || a.X < 0 || a.Y < 0 || int64(a.X)+int64(a.Width) > int64(parentW) || int64(a.Y)+int64(a.Height) > int64(parentH) || p.anchor > 8 || p.gravity > 8 || p.adjust & ^uint32(63) != 0 {
		return common.Rect{}, ErrSurface
	}
	ax, ay := positionDirection(p.anchor)
	gx, gy := positionDirection(p.gravity)
	x, w, okX := positionAxis(int64(a.X), int64(a.Width), int64(p.width), int64(p.offsetX), ax, gx, int64(bounds.X), int64(bounds.X)+int64(bounds.Width), p.adjust&4 != 0, p.adjust&1 != 0, p.adjust&16 != 0)
	y, h, okY := positionAxis(int64(a.Y), int64(a.Height), int64(p.height), int64(p.offsetY), ay, gy, int64(bounds.Y), int64(bounds.Y)+int64(bounds.Height), p.adjust&8 != 0, p.adjust&2 != 0, p.adjust&32 != 0)
	// A popup must intersect its parent or share a nonempty edge.
	pw, ph := int64(parentW), int64(parentH)
	overlapX := min(x+w, pw) - max(x, 0)
	overlapY := min(y+h, ph) - max(y, 0)
	if overlapX < 0 || overlapY < 0 || (overlapX == 0 && overlapY == 0) {
		return common.Rect{}, ErrSurface
	}
	if !okX || !okY || x < math.MinInt32 || x > math.MaxInt32 || y < math.MinInt32 || y > math.MaxInt32 || w > math.MaxInt32 || h > math.MaxInt32 {
		return common.Rect{}, ErrSurface
	}
	return common.Rect{X: int32(x), Y: int32(y), Width: uint32(w), Height: uint32(h)}, nil
}
