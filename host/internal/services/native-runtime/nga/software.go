// Package nga implements the transport-independent native graphics renderer.
package nga

import (
	"context"
	"errors"
	"io"
	"sync"

	"nelvi.host/internal/services/native-runtime/common"
)

var ErrScene = errors.New("native graphics: invalid scene")
var ErrClosed = errors.New("native graphics: renderer closed")

// Transform is the Wayland output transform applied to buffer pixels.
type Transform uint8

const (
	Normal Transform = iota
	Rotate90
	Rotate180
	Rotate270
	Flipped
	Flipped90
	Flipped180
	Flipped270
)

type BackendObservation struct {
	Name                     string
	Reason                   string
	Driver                   string
	Renderer                 string
	DeviceMajor, DeviceMinor uint32
}

type Renderer interface {
	Compose(context.Context, Scene, []common.Rect) (*common.Lease, error)
	Backend() BackendObservation
	Close() error
}

// Source is a logical crop in the transformed input canvas, relative to its
// top-left (not its root). Destination and optional Clip are root-local
// logical rectangles. Layer order is bottom to top. Opacity is 0..255.
// FixedSource is a crop in transformed physical source pixels (1/256 pixel).
type FixedSource struct{ X, Y, Width, Height int64 }

type Layer struct {
	Image               *common.Lease
	FixedSource         *FixedSource
	Source, Destination common.Rect
	Clip                *common.Rect
	Transform           Transform
	Opacity             uint8
}

type Scene struct {
	WindowID, FrameID  uint64
	RendererGeneration uint64 // internal renderer identity; never sent on the wire
	Geometry           common.Geometry
	Layers             []Layer
}

type Software struct {
	mu     sync.Mutex
	budget *common.Budget
	closed bool
}

func NewSoftware(budget *common.Budget) (*Software, error) {
	if budget == nil {
		return nil, common.ErrBudget
	}
	return &Software{budget: budget}, nil
}
func (s *Software) Backend() BackendObservation {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return BackendObservation{Name: "unavailable", Reason: "closed"}
	}
	return BackendObservation{Name: "software"}
}
func (s *Software) Close() error { s.mu.Lock(); defer s.mu.Unlock(); s.closed = true; return nil }

type edges struct{ x0, y0, x1, y1 int64 }

func logical(r common.Rect) edges {
	return edges{int64(r.X), int64(r.Y), int64(r.X) + int64(r.Width), int64(r.Y) + int64(r.Height)}
}
func intersect(a, b edges) edges {
	return edges{max(a.x0, b.x0), max(a.y0, b.y0), min(a.x1, b.x1), min(a.y1, b.y1)}
}
func (r edges) empty() bool { return r.x1 <= r.x0 || r.y1 <= r.y0 }

// Round both edges toward positive infinity so adjoining logical rectangles
// share the exact same physical boundary, including fractional scale.
func edge(v int64, scale uint32) int64 {
	n := v * int64(scale)
	if n > 0 {
		return (n + common.ScaleUnit - 1) / common.ScaleUnit
	}
	return n / common.ScaleUnit
}
func physical(r edges, ox, oy int64, scale uint32) edges {
	return edges{edge(r.x0-ox, scale), edge(r.y0-oy, scale), edge(r.x1-ox, scale), edge(r.y1-oy, scale)}
}

type prepared struct {
	lease              *common.Lease
	width, height      int64
	source, dest, clip edges
	transform          Transform
	fixed              bool
	opacity            uint8
}

func (s *Software) Compose(ctx context.Context, scene Scene, damage []common.Rect) (*common.Lease, error) {
	if ctx == nil {
		return nil, ErrScene
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	w, h, layers, maxRow, meta, err := prepareScene(scene, damage)
	if err != nil {
		return nil, err
	}
	defer releaseLayers(layers)
	// Exact single-surface passthrough: no redundant output buffer or pixel loop.
	if len(layers) == 1 {
		l := layers[0]
		exact := edges{0, 0, int64(w), int64(h)}
		if l.transform == Normal && !l.fixed && l.opacity == 255 && l.source == exact && l.dest == exact && l.clip == exact && l.width == int64(w) && l.height == int64(h) {
			if image, e := l.lease.Reframe(s.budget, meta); e == nil {
				return image, nil
			}
		}
	}
	var result *common.Lease
	err = s.budget.WithScratch(maxRow, func(row []byte) error {
		var e error
		result, e = common.ReadSnapshot(s.budget, meta, &sceneReader{ctx: ctx, layers: layers, width: int64(w), height: int64(h), row: row})
		return e
	})
	return result, err
}

func releaseLayers(layers []prepared) {
	for _, l := range layers {
		_ = l.lease.Release()
	}
}

func prepareScene(scene Scene, damage []common.Rect) (w, h uint32, result []prepared, maxRow uint64, meta common.SnapshotMetadata, err error) {
	w, h, _, err = scene.Geometry.PhysicalSize()
	if err != nil {
		return 0, 0, nil, 0, common.SnapshotMetadata{}, err
	}
	if scene.WindowID == 0 || scene.FrameID == 0 || len(scene.Layers) == 0 || len(scene.Layers) > common.MaxSurfaces {
		return 0, 0, nil, 0, common.SnapshotMetadata{}, ErrScene
	}
	if len(damage) == 0 {
		damage = []common.Rect{{Width: w, Height: h}}
	}
	layers := make([]prepared, 0, len(scene.Layers))
	defer func() {
		if err != nil {
			releaseLayers(layers)
		}
	}()
	canvas := logical(scene.Geometry.Canvas)
	for _, l := range scene.Layers {
		if l.Transform > Flipped270 || l.Source.X < 0 || l.Source.Y < 0 || logical(l.Source).empty() || logical(l.Destination).empty() {
			return 0, 0, nil, 0, common.SnapshotMetadata{}, ErrScene
		}
		lease, e := l.Image.Acquire()
		if e != nil {
			return 0, 0, nil, 0, common.SnapshotMetadata{}, e
		}
		p := prepared{lease: lease, transform: l.Transform, opacity: l.Opacity}
		layers = append(layers, p) // all acquired references are released on every return
		m, e := lease.Metadata()
		if e != nil {
			return 0, 0, nil, 0, common.SnapshotMetadata{}, e
		}
		sw, sh, _, e := m.Geometry.PhysicalSize()
		if e != nil {
			return 0, 0, nil, 0, common.SnapshotMetadata{}, e
		}
		p.width, p.height = int64(sw), int64(sh)
		tw, th := p.width, p.height
		lw, lh := int64(m.Geometry.Canvas.Width), int64(m.Geometry.Canvas.Height)
		if l.Transform%2 == 1 {
			tw, th = th, tw
			lw, lh = lh, lw
		}
		source := logical(l.Source)
		if source.x1 > lw || source.y1 > lh {
			return 0, 0, nil, 0, common.SnapshotMetadata{}, ErrScene
		}
		p.source = physical(source, 0, 0, m.Geometry.Scale)
		if p.source.empty() || p.source.x1 > tw || p.source.y1 > th {
			return 0, 0, nil, 0, common.SnapshotMetadata{}, ErrScene
		}
		if f := l.FixedSource; f != nil {
			if f.X < 0 || f.Y < 0 || f.Width <= 0 || f.Height <= 0 || f.X > tw*256 || f.Y > th*256 || f.Width > tw*256-f.X || f.Height > th*256-f.Y {
				return 0, 0, nil, 0, common.SnapshotMetadata{}, ErrScene
			}
			p.source = edges{f.X, f.Y, f.X + f.Width, f.Y + f.Height}
			p.fixed = true
		}
		dest := logical(l.Destination)
		clip := intersect(dest, canvas)
		if l.Clip != nil {
			clip = intersect(clip, logical(*l.Clip))
		}
		p.dest = physical(dest, canvas.x0, canvas.y0, scene.Geometry.Scale)
		p.clip = physical(clip, canvas.x0, canvas.y0, scene.Geometry.Scale)
		if p.dest.empty() {
			return 0, 0, nil, 0, common.SnapshotMetadata{}, ErrScene
		}
		layers[len(layers)-1] = p
		maxRow = max(maxRow, uint64(sw)*4)
	}
	meta = common.SnapshotMetadata{WindowID: scene.WindowID, FrameID: scene.FrameID, RendererGeneration: scene.RendererGeneration, Geometry: scene.Geometry, Damage: damage}
	if len(damage) > common.MaxDamageRects {
		return 0, 0, nil, 0, common.SnapshotMetadata{}, common.ErrLease
	}
	for _, r := range damage {
		if !common.ContainsPhysical(r, w, h) {
			return 0, 0, nil, 0, common.SnapshotMetadata{}, common.ErrGeometry
		}
	}
	return w, h, layers, maxRow, meta, nil
}

// sceneReader fills the single budgeted output allocation, with no second
// full-size intermediate image. It is called by ReadSnapshot's exact read.
type sceneReader struct {
	ctx           context.Context
	layers        []prepared
	width, height int64
	row           []byte
	done          bool
}

func (r *sceneReader) Read(out []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	r.done = true
	if int64(len(out)) != r.width*r.height*4 {
		return 0, ErrScene
	}
	clear(out)
	for _, l := range r.layers {
		if l.clip.empty() || l.opacity == 0 {
			continue
		}
		if l.clip.x0 < 0 || l.clip.y0 < 0 || l.clip.x1 > r.width || l.clip.y1 > r.height {
			return 0, ErrScene
		}
		lastRow := int64(-1)
		row := r.row[:int(l.width*4)]
		var pixel [4]byte
		for y := l.clip.y0; y < l.clip.y1; y++ {
			if err := r.ctx.Err(); err != nil {
				return 0, err
			}
			ty := sample(y, l.dest.y0, l.dest.y1, l.source.y0, l.source.y1)
			if l.fixed {
				ty /= 256
			}
			for x := l.clip.x0; x < l.clip.x1; x++ {
				tx := sample(x, l.dest.x0, l.dest.x1, l.source.x0, l.source.x1)
				if l.fixed {
					tx /= 256
				}
				sx, sy := untransform(tx, ty, l.width, l.height, l.transform)
				if sx < 0 || sx >= l.width || sy < 0 || sy >= l.height {
					return 0, ErrScene
				}
				var src []byte
				if l.transform%2 == 0 {
					if sy != lastRow {
						if _, err := l.lease.ReadAt(row, sy*l.width*4); err != nil {
							return 0, err
						}
						lastRow = sy
					}
					src = row[sx*4 : sx*4+4]
				} else {
					if _, err := l.lease.ReadAt(pixel[:], (sy*l.width+sx)*4); err != nil {
						return 0, err
					}
					src = pixel[:]
				}
				offset := (y*r.width + x) * 4
				blend(out[offset:offset+4], src, l.opacity)
			}
		}
	}
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return len(out), nil
}

// Nearest-neighbor pixel-center sampling; all products fit int64 since
// destination coordinates derive from i32/u32 logical rectangles at <=4x
// scale and source extents are bounded by the common physical limits.
func sample(x, d0, d1, s0, s1 int64) int64 { return s0 + ((2*(x-d0)+1)*(s1-s0))/(2*(d1-d0)) }
func untransform(x, y, w, h int64, t Transform) (int64, int64) {
	var sx, sy int64
	switch t % 4 {
	case Normal:
		sx, sy = x, y
	case Rotate90:
		sx, sy = w-1-y, x
	case Rotate180:
		sx, sy = w-1-x, h-1-y
	case Rotate270:
		sx, sy = y, h-1-x
	}
	if t >= Flipped {
		sx = w - 1 - sx
	}
	return sx, sy
}
func mul255(a, b uint8) uint8 { return uint8((uint32(a)*uint32(b) + 127) / 255) }
func blend(dst, src []byte, opacity uint8) {
	a := mul255(src[3], opacity)
	inv := 255 - a
	for i := 0; i < 4; i++ {
		dst[i] = uint8(uint16(mul255(src[i], opacity)) + uint16(mul255(dst[i], inv)))
	}
}
