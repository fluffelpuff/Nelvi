// Package common defines the R3 native graphics primitives shared by the
// existing Runtime Manager and its native graphics components. It does not
// expose a transport, service, or additional session registry.
package common

import "errors"

const (
	DefaultOutputWidth  = 1280
	DefaultOutputHeight = 720
	MaxWidth            = 3840
	MaxHeight           = 2160
	BytesPerPixel       = 4
	ScaleUnit           = 120
	MaxScale            = 480
	MaxWindows          = 64
	MaxSurfaces         = 256
	MaxWaylandClients   = 16
	MaxObjectsPerClient = 4096
	MaxFDsPerBatch      = 64
	MaxDamageRects      = 64
	TileSize            = 64
	MaxFPS              = 60
	GraphicsBudget      = 128 << 20
	GraphicsHopBudget   = 64 << 20
)

var ErrGeometry = errors.New("native graphics: invalid geometry")

// Rect uses a signed logical position and unsigned extent. End coordinates
// are calculated in int64, never by wrapping a signed 32-bit value.
type Rect struct {
	X, Y          int32
	Width, Height uint32
}

type Geometry struct {
	RootWidth, RootHeight uint32
	Canvas                Rect
	Scale                 uint32
	Revision              uint64
}

func ValidPhysicalSize(w, h int) bool { return w > 0 && w <= MaxWidth && h > 0 && h <= MaxHeight }

// PhysicalSize validates the R3 canvas (including popup overflow), not just
// the root surface. It returns tightly packed RGBA8 dimensions and byte size.
func (g Geometry) PhysicalSize() (w, h uint32, size uint64, err error) {
	c := g.Canvas
	if g.Revision == 0 || g.Scale < ScaleUnit || g.Scale > MaxScale || g.RootWidth == 0 || g.RootHeight == 0 || c.Width == 0 || c.Height == 0 || c.X > 0 || c.Y > 0 || int64(c.X)+int64(c.Width) < int64(g.RootWidth) || int64(c.Y)+int64(c.Height) < int64(g.RootHeight) {
		return 0, 0, 0, ErrGeometry
	}
	pw := (uint64(c.Width)*uint64(g.Scale) + ScaleUnit - 1) / ScaleUnit
	ph := (uint64(c.Height)*uint64(g.Scale) + ScaleUnit - 1) / ScaleUnit
	if pw == 0 || ph == 0 || pw > MaxWidth || ph > MaxHeight {
		return 0, 0, 0, ErrGeometry
	}
	return uint32(pw), uint32(ph), pw * ph * BytesPerPixel, nil
}

// ContainsPhysical rejects zero or out-of-bounds damage without addition
// overflow. Coordinates are physical and cannot be negative.
func ContainsPhysical(r Rect, w, h uint32) bool {
	return r.X >= 0 && r.Y >= 0 && r.Width > 0 && r.Height > 0 && uint64(r.X)+uint64(r.Width) <= uint64(w) && uint64(r.Y)+uint64(r.Height) <= uint64(h)
}
