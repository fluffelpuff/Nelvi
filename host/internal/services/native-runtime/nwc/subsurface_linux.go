//go:build linux

package nwc

import (
	"errors"
	"math"

	"nelvi.host/internal/services/native-runtime/common"
	"nelvi.host/internal/services/native-runtime/nga"
)

// A legal scene can exceed the server's presentation envelope (for example a
// fullscreen window with a popup extending beyond its edges). This is a local
// capacity constraint, not a fatal Wayland protocol violation.
var errPresentationLimit = errors.New("native graphics: presentation limit")

func recoverablePresentation(err error) bool {
	return errors.Is(err, common.ErrBudget) || errors.Is(err, errPresentationLimit)
}

// Keep the full logical root visible, limiting only overflow outside it.
// The requested scale remains authoritative if it fits the root; otherwise
// lower it within the supported envelope before allocating any output pixels.
func fitSceneCanvas(g common.Geometry, x0, y0, x1, y1 int64) (common.Geometry, error) {
	if g.RootWidth == 0 || g.RootHeight == 0 || g.Scale < common.ScaleUnit || g.Scale > common.MaxScale || x0 > 0 || y0 > 0 || x1 < int64(g.RootWidth) || y1 < int64(g.RootHeight) {
		return g, common.ErrGeometry
	}
	maxScale := min(uint64(common.MaxWidth)*common.ScaleUnit/uint64(g.RootWidth), uint64(common.MaxHeight)*common.ScaleUnit/uint64(g.RootHeight))
	if maxScale < common.ScaleUnit {
		return g, errPresentationLimit
	}
	g.Scale = uint32(min(uint64(g.Scale), maxScale))
	w := int64(common.MaxWidth) * common.ScaleUnit / int64(g.Scale)
	h := int64(common.MaxHeight) * common.ScaleUnit / int64(g.Scale)
	x0 = max(x0, int64(g.RootWidth)-w)
	y0 = max(y0, int64(g.RootHeight)-h)
	x1 = min(x1, x0+w)
	y1 = min(y1, y0+h)
	g.Canvas = common.Rect{X: int32(x0), Y: int32(y0), Width: uint32(x1 - x0), Height: uint32(y1 - y0)}
	if _, _, _, e := g.PhysicalSize(); e != nil {
		return g, e
	}
	return g, nil
}

// A subsurface is a client-local role, never an independent window. Parent
// stacking/position is double buffered separately from the child's buffer state.
// A nil child is the parent's own surface in the bottom-to-top stack.
type childPlacement struct {
	child *surfaceResource
	x, y  int32
}
type subsurfaceResource struct {
	child, parent *surfaceResource
	sync          bool
}
type cachedSurface struct {
	source    *common.Lease
	state     surfaceState
	stack     []childPlacement
	callbacks []uint32
}

func cloneStack(stack []childPlacement) []childPlacement {
	return append([]childPlacement(nil), stack...)
}
func (s *surfaceResource) effectiveSync() bool {
	for r := s.sub; r != nil; r = r.parent.sub {
		if r.sync {
			return true
		}
		if r.parent == nil {
			break
		}
	}
	return false
}
func (s *surfaceResource) root() *surfaceResource {
	for {
		if s.sub != nil && s.sub.parent != nil {
			s = s.sub.parent
			continue
		}
		if s.popup != nil {
			s = s.popup.parent
			continue
		}
		return s
	}
}
func (s *surfaceResource) discardCache() {
	if s.cache != nil {
		if s.cache.source != nil {
			_ = s.cache.source.Release()
		}
		s.cache = nil
	}
}

// Commit to an immutable cache immediately (so the client can reuse its SHM
// buffer); leave the currently visible snapshot untouched until the parent.
func (s *surfaceResource) cacheCommit() (CommitResult, error) {
	if s.cache == nil {
		var lease *common.Lease
		if s.source != nil {
			var err error
			lease, err = s.source.Acquire()
			if err != nil {
				return CommitResult{}, err
			}
		}
		s.cache = &cachedSurface{source: lease, state: s.current, stack: cloneStack(s.stack)}
	}
	saved, state := s.source, s.current
	s.source, s.current = s.cache.source, s.cache.state
	res, err := s.commit()
	s.cache.source, s.cache.state = s.source, s.current
	s.source, s.current = saved, state
	if err != nil {
		return res, err
	}
	s.cache.stack = cloneStack(s.pendingStack)
	s.cache.callbacks = append(s.cache.callbacks, s.callbacks...)
	s.callbacks = nil
	return res, nil
}
func (s *surfaceResource) applyCache() bool {
	if s.cache == nil {
		return false
	}
	if s.source != nil {
		_ = s.source.Release()
	}
	s.source, s.current, s.stack = s.cache.source, s.cache.state, s.cache.stack
	s.waiting = append(s.waiting, s.cache.callbacks...)
	s.cache = nil
	return true
}

// Apply inherited synchronized commits recursively. A desynchronized child
// is not flushed by its parent; its own commit controls its descendants.
func (s *surfaceResource) applyChildren() {
	for _, p := range s.stack {
		child := p.child
		if child == nil || !child.effectiveSync() {
			continue
		}
		child.applyCache()
		child.applyChildren()
	}
}
func removeChild(stack []childPlacement, child *surfaceResource) []childPlacement {
	out := stack[:0]
	for _, p := range stack {
		if p.child != child {
			out = append(out, p)
		}
	}
	clear(stack[len(out):])
	return out
}
func (s *surfaceResource) unlinkChild(child *surfaceResource) {
	s.stack = removeChild(s.stack, child)
	s.pendingStack = removeChild(s.pendingStack, child)
	if s.cache != nil {
		s.cache.stack = removeChild(s.cache.stack, child)
	}
}
func (c *CoreClient) subHandle(r *Request) error {
	id, v := r.Object.ID, r.Values
	switch r.Object.Interface + "." + r.Method {
	case "wl_subcompositor.destroy":
		return nil
	case "wl_subcompositor.get_subsurface":
		next, err := constructor(r, "wl_subsurface")
		if err != nil {
			return err
		}
		child, parent := c.surfaces[v[1].Word], c.surfaces[v[2].Word]
		if child == nil || parent == nil || parent.cursorRole || parent.dragIconRole || child.sub != nil || child.shellID != 0 || (child.roleAssigned && !child.subRole) {
			return requestError{0}
		}
		for p := parent; p != nil; {
			if p == child {
				return requestError{0}
			}
			if p.sub == nil {
				break
			}
			p = p.sub.parent
		}
		sub := &subsurfaceResource{child: child, parent: parent, sync: true}
		child.sub, child.subRole, child.roleAssigned = sub, true, true
		c.subs[next] = sub
		parent.pendingStack = append(parent.pendingStack, childPlacement{child: child})
		return nil
	}
	sub := c.subs[id]
	if sub == nil {
		return ErrProtocol
	}
	child, parent := sub.child, sub.parent
	if r.Method == "destroy" {
		delete(c.subs, id)
		if child != nil {
			if child.cache != nil {
				if e := c.destroyCallbacks(child.cache.callbacks); e != nil {
					return e
				}
			}
			child.discardCache()
			if e := c.destroyCallbacks(child.waiting); e != nil {
				return e
			}
			child.waiting = nil
			child.sub = nil
		}
		if parent != nil && child != nil {
			parent.unlinkChild(child)
			return c.redraw(parent.root())
		}
		return nil
	}
	// Requests on an orphaned role have no effect, including after destruction
	// of the associated surface; object IDs cannot resurrect the association.
	if child == nil || parent == nil {
		return nil
	}
	switch r.Method {
	case "set_position":
		for i := range parent.pendingStack {
			if parent.pendingStack[i].child == child {
				parent.pendingStack[i].x, parent.pendingStack[i].y = int32(v[0].Word), int32(v[1].Word)
				return nil
			}
		}
		return ErrSurface
	case "place_above", "place_below":
		sibling := c.surfaces[v[0].Word]
		if sibling == nil || sibling == child || (sibling != parent && (sibling.sub == nil || sibling.sub.parent != parent)) {
			return requestError{0}
		}
		var item childPlacement
		found := false
		for _, p := range parent.pendingStack {
			if p.child == child {
				item = p
				found = true
				break
			}
		}
		if !found {
			return ErrSurface
		}
		target := sibling
		if sibling == parent {
			target = nil
		}
		stack := removeChild(parent.pendingStack, child)
		for i, p := range stack {
			if p.child == target {
				if r.Method == "place_above" {
					i++
				}
				stack = append(stack, childPlacement{})
				copy(stack[i+1:], stack[i:])
				stack[i] = item
				parent.pendingStack = stack
				return nil
			}
		}
		return ErrSurface
	case "set_sync":
		sub.sync = true
	case "set_desync":
		sub.sync = false
		if !child.effectiveSync() && child.flushDesync() {
			return c.redraw(child.root())
		}
	default:
		return ErrProtocol
	}
	return nil
}

func layerForChild(s *surfaceResource, x, y int64) (nga.Layer, error) {
	if x < math.MinInt32 || x > math.MaxInt32 || y < math.MinInt32 || y > math.MaxInt32 {
		return nga.Layer{}, ErrSurface
	}
	l, e := surfaceLayer(s.source, s.current.scale, s.current.transform, s.current.viewport)
	l.Destination.X = int32(x)
	l.Destination.Y = int32(y)
	return l, e
}

// Walk the committed subsurface stack in surface-local coordinates. Popups
// are separate shell roles and must not affect a parent's window geometry.
func collectSurfaceLayers(s *surfaceResource, x, y int64, self nga.Layer, layers *[]nga.Layer, owners *[]*surfaceResource) error {
	for _, place := range s.stack {
		ch := place.child
		if ch == nil {
			*layers = append(*layers, self)
			*owners = append(*owners, s)
			continue
		}
		if ch.source == nil {
			continue
		}
		cx, cy := x+int64(place.x), y+int64(place.y)
		l, e := layerForChild(ch, cx, cy)
		if e != nil {
			return e
		}
		if e = collectSurfaceLayers(ch, cx, cy, l, layers, owners); e != nil {
			return e
		}
	}
	return nil
}

// XDG geometry is a rectangle in surface coordinates. The default is the
// surface/subsurface bounding box. An explicit, double-buffered geometry is
// retained and clamped to that box, not to the root buffer alone.
func effectiveWindowGeometry(requested common.Rect, layers []nga.Layer) (common.Rect, error) {
	if len(layers) == 0 {
		return common.Rect{}, ErrSurface
	}
	first := layers[0].Destination
	x0, y0 := int64(first.X), int64(first.Y)
	x1, y1 := x0+int64(first.Width), y0+int64(first.Height)
	for _, l := range layers[1:] {
		d := l.Destination
		x0 = min(x0, int64(d.X))
		y0 = min(y0, int64(d.Y))
		x1 = max(x1, int64(d.X)+int64(d.Width))
		y1 = max(y1, int64(d.Y)+int64(d.Height))
	}
	if requested.Width != 0 && requested.Height != 0 {
		x0 = max(x0, int64(requested.X))
		y0 = max(y0, int64(requested.Y))
		x1 = min(x1, int64(requested.X)+int64(requested.Width))
		y1 = min(y1, int64(requested.Y)+int64(requested.Height))
	}
	if x0 < math.MinInt32 || x0 > math.MaxInt32 || y0 < math.MinInt32 || y0 > math.MaxInt32 || x1 <= x0 || y1 <= y0 || x1-x0 > math.MaxInt32 || y1-y0 > math.MaxInt32 {
		return common.Rect{}, ErrSurface
	}
	return common.Rect{X: int32(x0), Y: int32(y0), Width: uint32(x1 - x0), Height: uint32(y1 - y0)}, nil
}

// Expand the scene to visible content including decorations and popup overflow,
// then translate the canvas into XDG window-local coordinates. Buffer-local
// positions must not leak into NGW geometry or future seat hit testing.
func (s *surfaceResource) scene(g common.Geometry, root nga.Layer) (common.Geometry, []nga.Layer, error) {
	layers := make([]nga.Layer, 0, 1)
	var owners []*surfaceResource
	if e := collectSurfaceLayers(s, 0, 0, root, &layers, &owners); e != nil {
		return g, nil, e
	}
	rootGeometry, e := effectiveWindowGeometry(s.geometry, layers)
	if e != nil {
		return g, nil, e
	}
	s.effectiveGeometry = rootGeometry
	for _, p := range s.popupOrder {
		ch := p.surface
		if !ch.popupMapped() {
			continue
		}
		l, e := layerForChild(ch, 0, 0)
		if e != nil {
			return g, nil, e
		}
		var local []nga.Layer
		var localOwners []*surfaceResource
		if e = collectSurfaceLayers(ch, 0, 0, l, &local, &localOwners); e != nil {
			return g, nil, e
		}
		ch.effectiveGeometry, e = effectiveWindowGeometry(ch.geometry, local)
		if e != nil {
			return g, nil, e
		}
		cx, cy := ch.popupOrigin()
		owners = append(owners, localOwners...)
		for _, l := range local {
			dx, dy := int64(l.Destination.X)+cx, int64(l.Destination.Y)+cy
			if dx < math.MinInt32 || dx > math.MaxInt32 || dy < math.MinInt32 || dy > math.MaxInt32 {
				return g, nil, ErrSurface
			}
			l.Destination.X, l.Destination.Y = int32(dx), int32(dy)
			layers = append(layers, l)
		}
	}
	g.RootWidth, g.RootHeight = rootGeometry.Width, rootGeometry.Height
	var x0, y0 int64
	x1, y1 := int64(g.RootWidth), int64(g.RootHeight)
	for i := range layers {
		d := &layers[i].Destination
		x, y := int64(d.X)-int64(rootGeometry.X), int64(d.Y)-int64(rootGeometry.Y)
		if x < math.MinInt32 || x > math.MaxInt32 || y < math.MinInt32 || y > math.MaxInt32 {
			return g, nil, ErrSurface
		}
		d.X, d.Y = int32(x), int32(y)
		x0 = min(x0, x)
		y0 = min(y0, y)
		x1 = max(x1, x+int64(d.Width))
		y1 = max(y1, y+int64(d.Height))
	}
	g, e = fitSceneCanvas(g, x0, y0, x1, y1)
	if e != nil {
		return g, nil, e
	}
	s.nextHits = make([]surfaceHit, len(layers))
	for i, l := range layers {
		s.nextHits[i] = surfaceHit{surface: owners[i], rect: l.Destination}
	}
	return g, layers, nil
}
func (c *CoreClient) presented(s *surfaceResource) error {
	if s.role != nil && s.windowID != 0 {
		s.hits = s.nextHits
		s.nextHits = nil
	}
	if e := c.finishFrameCallbacks(s.waiting); e != nil {
		return e
	}
	s.waiting = nil
	for _, p := range s.stack {
		if p.child != nil && p.child.source != nil {
			if e := c.presented(p.child); e != nil {
				return e
			}
		}
	}
	for _, p := range s.popups {
		if p.surface.popupMapped() {
			if e := c.presented(p.surface); e != nil {
				return e
			}
		}
	}
	return nil
}
func (c *CoreClient) redraw(root *surfaceResource) error {
	if root.role == nil || root.windowID == 0 {
		return nil
	}
	restore := root.presentationCheckpoint()
	if e := root.role.recompose(root.session.ctx, root.scene); e != nil {
		restore()
		if recoverablePresentation(e) {
			root.logPresentationPressure(e)
			return c.completeDeferredCallbacks(root)
		}
		return e
	}
	if e := c.refreshPopups(root); e != nil {
		return e
	}
	return c.presented(root)
}

// A synchronization-mode change may release a nested descendant whose own
// desync request was previously overridden by this ancestor. Do not apply a
// still-synchronized descendant except as part of an applied parent commit.
func (s *surfaceResource) flushDesync() bool {
	if s.effectiveSync() {
		return false
	}
	changed := s.applyCache()
	if changed {
		s.applyChildren()
	}
	for _, p := range s.pendingStack {
		if p.child != nil && p.child.flushDesync() {
			changed = true
		}
	}
	return changed
}
