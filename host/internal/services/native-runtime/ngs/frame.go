package ngs

import (
	"bytes"
	"io"
	"nelvi.host/internal/services/native-runtime/common"
	"sort"
)

// Plan contains only bounded metadata, never a second full image. Leases are
// held by the attachment until ACK or detach. Raw is mandatory; negotiated zlib is optional. PNG is not
// advertised until a bounded exact round-trip codec exists.
type Plan struct {
	Meta                  common.SnapshotMetadata
	Base                  uint64
	WireID                uint64
	Rects                 []common.Rect
	Compress              bool
	Width, Height, Length uint32
}

func PlanFrame(b *common.Budget, current, base *common.Lease, force bool) (Plan, error) {
	m, e := current.Metadata()
	if e != nil {
		return Plan{}, e
	}
	w, h, n, e := m.Geometry.PhysicalSize()
	if e != nil {
		return Plan{}, e
	}
	p := Plan{Meta: m, Width: w, Height: h, Length: uint32(n) + 37}
	if force || base == nil {
		return p, nil
	}
	old, e := base.Metadata()
	if e != nil {
		return p, e
	}
	if old.WindowID != m.WindowID || old.RendererGeneration != m.RendererGeneration || old.Geometry != m.Geometry || old.FrameID >= m.FrameID {
		return p, nil
	}
	// Compare canonical tiles relative to acknowledged image, not compositor
	// damage hints, which may omit intermediate coalesced commits.
	var rects []common.Rect
	e = b.WithScratch(2*common.TileSize*4, func(s []byte) error {
		for y := uint32(0); y < h; y += 64 {
			th := min(uint32(64), h-y)
			for x := uint32(0); x < w; x += 64 {
				tw := min(uint32(64), w-x)
				dirty := false
				for row := uint32(0); row < th; row++ {
					off := int64(((y+row)*w + x) * 4)
					a, z := s[:tw*4], s[256:256+tw*4]
					if _, e := current.ReadAt(a, off); e != nil {
						return e
					}
					if _, e := base.ReadAt(z, off); e != nil {
						return e
					}
					if !bytes.Equal(a, z) {
						dirty = true
						break
					}
				}
				if !dirty {
					continue
				}
				if len(rects) > 0 {
					r := &rects[len(rects)-1]
					if r.Y == int32(y) && uint32(r.X)+r.Width == x {
						r.Width += tw
						continue
					}
				}
				rects = append(rects, common.Rect{X: int32(x), Y: int32(y), Width: tw, Height: th})
			}
		}
		return nil
	})
	if e != nil {
		return p, e
	}
	// Merge equal horizontal runs in adjacent tile rows.
	merged := make([]common.Rect, 0, len(rects))
	for _, r := range rects {
		found := false
		for i := range merged {
			q := &merged[i]
			if q.X == r.X && q.Width == r.Width && int64(q.Y)+int64(q.Height) == int64(r.Y) {
				q.Height += r.Height
				found = true
				break
			}
		}
		if !found {
			merged = append(merged, r)
		}
	}
	if len(merged) == 0 {
		return Plan{Meta: m, Width: w, Height: h}, nil
	}
	if len(merged) > common.MaxDamageRects {
		return p, nil
	}
	sort.Slice(merged, func(i, j int) bool {
		if merged[i].Y == merged[j].Y {
			return merged[i].X < merged[j].X
		}
		return merged[i].Y < merged[j].Y
	})
	size := uint64(34)
	for _, r := range merged {
		size += 21 + uint64(r.Width)*uint64(r.Height)*4
	}
	if size >= uint64(p.Length) {
		return p, nil
	}
	p.Base = old.FrameID
	p.Rects = merged
	p.Length = uint32(size)
	return p, nil
}
func (w *Writer) Frame(b *common.Budget, l *common.Lease, p Plan) error {
	m, e := l.Metadata()
	if e != nil {
		return e
	}
	if m.WindowID != p.Meta.WindowID || m.FrameID != p.Meta.FrameID || m.Geometry != p.Meta.Geometry || p.Length == 0 {
		return ErrProtocol
	}
	width, height, n, e := m.Geometry.PhysicalSize()
	if e != nil || p.Width != width || p.Height != height {
		return ErrProtocol
	}
	if p.Base == 0 {
		if len(p.Rects) != 0 || uint64(p.Length) != n+37 {
			return ErrProtocol
		}
	} else {
		if len(p.Rects) == 0 || len(p.Rects) > common.MaxDamageRects {
			return ErrProtocol
		}
		size := uint64(34)
		for i, r := range p.Rects {
			if !common.ContainsPhysical(r, width, height) {
				return ErrProtocol
			}
			if i > 0 {
				q := p.Rects[i-1]
				if r.Y < q.Y || r.Y == q.Y && r.X <= q.X {
					return ErrProtocol
				}
			}
			for _, q := range p.Rects[:i] {
				if int64(r.X) < int64(q.X)+int64(q.Width) && int64(q.X) < int64(r.X)+int64(r.Width) && int64(r.Y) < int64(q.Y)+int64(q.Height) && int64(q.Y) < int64(r.Y)+int64(r.Height) {
					return ErrProtocol
				}
			}
			size += 21 + uint64(r.Width)*uint64(r.Height)*4
		}
		if size != uint64(p.Length) {
			return ErrProtocol
		}
	}
	if p.Compress {
		if used, e := w.tryCompressed(b, l, p); used || e != nil {
			return e
		}
	}
	// Scratch is charged to the same budget as all compositor images. No
	// allocation proportional to full-frame size occurs in this encoder.
	return b.WithScratch(uint64(p.Width)*4, func(row []byte) error {
		t := FrameFull
		if p.Base != 0 {
			t = FrameDamage
		}
		if e := w.header(t, p.Length); e != nil {
			return e
		}
		h := le.AppendUint64(nil, m.WindowID)
		h = le.AppendUint64(h, m.Geometry.Revision)
		if p.WireID == 0 {
			p.WireID = m.FrameID
		}
		h = le.AppendUint64(h, p.WireID)
		if p.Base == 0 {
			h = le.AppendUint32(h, p.Width)
			h = le.AppendUint32(h, p.Height)
			h = append(h, 1)
			h = le.AppendUint32(h, p.Width*p.Height*4)
			if e := writeExact(w.w, h); e != nil {
				return e
			}
			return writeRect(w.w, l, row, p.Width, common.Rect{Width: p.Width, Height: p.Height})
		}
		h = le.AppendUint64(h, p.Base)
		h = le.AppendUint16(h, uint16(len(p.Rects)))
		if e := writeExact(w.w, h); e != nil {
			return e
		}
		for _, r := range p.Rects {
			h = h[:0]
			for _, v := range []uint32{uint32(r.X), uint32(r.Y), r.Width, r.Height} {
				h = le.AppendUint32(h, v)
			}
			h = append(h, 1)
			h = le.AppendUint32(h, r.Width*r.Height*4)
			if e := writeExact(w.w, h); e != nil {
				return e
			}
			if e := writeRect(w.w, l, row, p.Width, r); e != nil {
				return e
			}
		}
		return nil
	})
}
func writeRect(w io.Writer, l *common.Lease, row []byte, width uint32, r common.Rect) error {
	for y := uint32(0); y < r.Height; y++ {
		p := row[:r.Width*4]
		if _, e := l.ReadAt(p, int64(((uint32(r.Y)+y)*width+uint32(r.X))*4)); e != nil {
			return e
		}
		if e := writeExact(w, p); e != nil {
			return e
		}
	}
	return nil
}

// CursorImage uses canonical pixels from the same NWC budget. A nil lease
// with window zero restores the default cursor; a nonzero window explicitly
// hides that window's local pointer. Neither changes graphics pixels.
type CursorImage struct {
	Window uint64
	X, Y   uint16
	Shape  uint16
	Lease  *common.Lease
}

func (w *Writer) Cursor(b *common.Budget, c CursorImage) error {
	if c.Lease == nil {
		if c.X != 0 || c.Y != 0 {
			return ErrProtocol
		}
		p := make([]byte, 21)
		le.PutUint64(p, c.Window)
		if c.Shape != 0 {
			if c.Window == 0 || c.Shape > 34 {
				return ErrProtocol
			}
			p[8] = 2
			le.PutUint16(p[9:11], c.Shape)
		}
		return w.Message(Cursor, p)
	}
	if c.Shape != 0 {
		return ErrProtocol
	}
	m, e := c.Lease.Metadata()
	if e != nil {
		return e
	}
	width, height, n, e := m.Geometry.PhysicalSize()
	if e != nil || c.Window == 0 || width > 128 || height > 128 || uint32(c.X) >= width || uint32(c.Y) >= height {
		return ErrProtocol
	}
	return b.WithScratch(n, func(p []byte) error {
		if _, e := c.Lease.ReadAt(p, 0); e != nil {
			return e
		}
		h := le.AppendUint64(nil, c.Window)
		h = append(h, 1)
		for _, v := range []uint16{c.X, c.Y, uint16(width), uint16(height)} {
			h = le.AppendUint16(h, v)
		}
		h = le.AppendUint32(h, uint32(n))
		if e := w.header(Cursor, uint32(len(h))+uint32(n)); e != nil {
			return e
		}
		if e := writeExact(w.w, h); e != nil {
			return e
		}
		return writeExact(w.w, p)
	})
}
