//go:build linux

package nwc

import (
	"time"

	"nelvi.host/internal/services/native-runtime/common"
)

// Presentation state belongs to the existing toplevel, not a second registry.
// A minimized window retains its mapping, pixels, and application identity.
type windowPresentation struct {
	X, Y                                                  int32
	Minimized, Activated, Resizing, Maximized, Fullscreen bool
}

type windowMenuRequest struct {
	epoch, window, revision uint64
	X, Y                    int32
	issued                  time.Time
}

type placementToken struct{ _ byte }
type shellInteraction struct {
	client        *CoreClient
	root          *surfaceResource
	epoch, window uint64
	press         dragPress
	edge          uint32 // zero = move; otherwise the XDG resize edge enum
	x, y          int32
	width, height uint32
}

func (s *surfaceSession) presentation(epoch, wid, rev uint64) (windowPresentation, error) {
	s.events.Lock()
	defer s.events.Unlock()
	_, r, e := s.windowResource(epoch, wid, rev)
	if e != nil {
		return windowPresentation{}, e
	}
	w := &r.shellState
	return windowPresentation{w.x, w.y, w.minimized, s.seat.root == r && !w.minimized, w.requested.resizing, w.committed.maximized, w.committed.fullscreen}, nil
}

func (c *CoreClient) setActivated(r *surfaceResource, active bool) error {
	w := &r.shellState
	if w.requested.activated == active {
		return nil
	}
	w.requested.activated = active
	return c.configureShellChange(r)
}

func (s *surfaceSession) minimizeToplevel(c *CoreClient, r *surfaceResource) error {
	if r.shellState.minimized {
		return nil
	}
	r.shellState.minimized = true
	if s.seat.root == r {
		if e := s.seat.reset(true); e != nil {
			return e
		}
	} else {
		if r.windowID != 0 && s.drag != nil && s.drag.targetWindow == r.windowID {
			s.endDrag(false, true)
		}
		if e := c.setActivated(r, false); e != nil {
			return e
		}
	}
	return c.syncOutputs()
}
func (s *surfaceSession) minimizeWindow(epoch, wid, rev uint64) error {
	s.events.Lock()
	defer s.events.Unlock()
	c, r, e := s.windowResource(epoch, wid, rev)
	if e != nil {
		return e
	}
	return s.minimizeToplevel(c, r)
}
func (s *surfaceSession) restoreWindow(epoch, wid, rev uint64) error {
	s.events.Lock()
	defer s.events.Unlock()
	c, r, e := s.windowResource(epoch, wid, rev)
	if e != nil {
		return e
	}
	w := &r.shellState
	if w.minimized {
		w.minimized = false
		return c.syncOutputs()
	}
	if !w.requested.fullscreen && !w.requested.maximized {
		return nil
	}
	return c.applyWindowMode(r, w.requested.fullscreen, false)
}
func (c *CoreClient) rememberNormal(r *surfaceResource) {
	w := &r.shellState
	if w.requested.fullscreen || w.requested.maximized || r.windowID == 0 || w.hasNormal {
		return
	}
	g := r.effectiveGeometry
	if g.Width == 0 || g.Height == 0 {
		return
	}
	w.normalWidth, w.normalHeight, w.normalX, w.normalY, w.hasNormal = g.Width, g.Height, w.x, w.y, true
	w.placement = &placementToken{}
	w.requested.placement = w.placement
	w.requested.restorePosition = false
	w.requested.anchorX, w.requested.anchorY = false, false
}
func (c *CoreClient) restoreNormal(r *surfaceResource) {
	w := &r.shellState
	if w.requested.fullscreen || w.requested.maximized || !w.hasNormal {
		return
	}
	w.requested.width, w.requested.height = w.normalWidth, w.normalHeight
	w.requested.restorePosition = true
	w.requested.restoreX, w.requested.restoreY = w.normalX, w.normalY
	w.placement = &placementToken{}
	w.requested.placement = w.placement
	w.requested.anchorX, w.requested.anchorY = false, false
}
func positionBound(v int64) int32 { return int32(max(int64(-1<<30), min(int64(1<<30), v))) }
func (r *surfaceResource) applyPresentationCommit() {
	w := &r.shellState
	cfg := w.committed
	if cfg.placement != w.placement {
		return
	}
	if cfg.fullscreen || cfg.maximized {
		w.x, w.y = 0, 0
		return
	}
	if cfg.restorePosition {
		w.x, w.y = cfg.restoreX, cfg.restoreY
		if !w.requested.fullscreen && !w.requested.maximized {
			w.hasNormal = false
			w.requested.restorePosition = false
			w.acknowledged.restorePosition = false
			w.committed.restorePosition = false
		}
	}
	if cfg.anchorX {
		w.x = positionBound(cfg.right - int64(r.effectiveGeometry.Width))
	}
	if cfg.anchorY {
		w.y = positionBound(cfg.bottom - int64(r.effectiveGeometry.Height))
	}
	if !cfg.resizing && !w.requested.resizing {
		w.requested.anchorX, w.requested.anchorY = false, false
		w.acknowledged.anchorX, w.acknowledged.anchorY = false, false
		w.committed.anchorX, w.committed.anchorY = false, false
	}
}
func validResizeEdge(edge uint32) bool {
	switch edge {
	case 1, 2, 4, 5, 6, 8, 9, 10:
		return true
	}
	return false
}

// The request's seat is decoded as a live wl_seat by the dispatcher. Require
// a recent input serial for the exact focused root. Move/resize additionally
// require a still-held pointer button or touch, never a keyboard/release serial.
func (c *CoreClient) beginShellAction(r *surfaceResource, req *Request) error {
	s := c.session
	p := &s.seat
	press := p.dragPress
	if p.epoch == 0 || p.client != c || p.root != r || p.window != r.windowID || r.windowID == 0 || r.shellState.minimized || p.shellGrab != nil || p.grab != nil || s.drag != nil || p.pressSeatClient != c || p.pressSerial == 0 || p.pressSerial != req.Values[1].Word || time.Since(p.pressTime) > 5*time.Second || p.pressSurface == nil || c.surfaces[p.pressSurface.id] != p.pressSurface || !p.pressSurface.outputVisible() || p.pressSurface.root() != r {
		return nil
	}
	if req.Method == "show_window_menu" {
		p.menu = &windowMenuRequest{p.epoch, p.window, p.revision, max(0, min(int32(r.effectiveGeometry.Width)-1, int32(req.Values[2].Word))), max(0, min(int32(r.effectiveGeometry.Height)-1, int32(req.Values[3].Word))), p.pressTime}
		p.clearPress()
		p.selectionSerial = 0
		return nil
	}
	if press.serial == 0 || press.serial != p.pressSerial || press.surface != p.pressSurface || time.Since(press.at) > 5*time.Second {
		return nil
	}
	if press.touch {
		if p.contacts[press.contact] == nil || len(p.contacts) != 1 || len(p.buttons) != 0 {
			return nil
		}
	} else {
		if !p.buttons[press.button] || len(p.buttons) != 1 || len(p.contacts) != 0 {
			return nil
		}
		press.x, press.y = p.x, p.y
	}
	w := &r.shellState
	if w.requested.fullscreen || w.requested.maximized || w.committed.fullscreen || w.committed.maximized || w.requested.restorePosition {
		return nil
	}
	var edge uint32
	if req.Method == "resize" {
		edge = req.Values[2].Word
		if !validResizeEdge(edge) {
			return objectRequestError{r.topID, 0}
		}
	}
	g := r.effectiveGeometry
	if g.Width == 0 || g.Height == 0 {
		return nil
	}
	if len(w.order) >= maxOutstandingConfigures {
		return nil
	}
	if e := p.releaseButtons(); e != nil {
		return e
	}
	if e := p.cancelTouches(); e != nil {
		return e
	}
	if e := p.leave(); e != nil {
		return e
	}
	p.clearPress()
	p.selectionSerial = 0
	p.positioned = false
	p.menu = nil
	w.placement = &placementToken{}
	w.requested.placement = w.placement
	w.requested.restorePosition = false
	w.requested.anchorX, w.requested.anchorY = false, false
	p.shellGrab = &shellInteraction{client: c, root: r, epoch: p.epoch, window: p.window, press: press, edge: edge, x: w.x, y: w.y, width: g.Width, height: g.Height}
	if edge != 0 {
		w.requested.resizing = true
		w.requested.width, w.requested.height = g.Width, g.Height
		w.requested.anchorX, w.requested.anchorY = false, false
		return c.configureShellChange(r)
	}
	return nil
}

// The trusted caller supplies motion in the original root coordinate space
// throughout the grab. Validate every current geometry revision even if the
// application has committed a new size during the same interaction.
func (s *surfaceSession) shellMotion(epoch, wid, rev uint64, x, y int32) error {
	p := &s.seat
	g := p.shellGrab
	c, r, e := s.pointerWindow(epoch, wid, rev)
	if e != nil || g == nil || g.epoch != epoch || g.window != wid || g.client != c || g.root != r || p.revision != rev {
		return ErrInput
	}
	dx, dy := (int64(x)-int64(g.press.x))/256, (int64(y)-int64(g.press.y))/256
	w := &r.shellState
	if g.edge == 0 {
		w.x, w.y = positionBound(int64(g.x)+dx), positionBound(int64(g.y)+dy)
		w.requested.anchorX, w.requested.anchorY = false, false
		return nil
	}
	width, height := int64(g.width), int64(g.height)
	if g.edge&4 != 0 {
		width -= dx
	}
	if g.edge&8 != 0 {
		width += dx
	}
	if g.edge&1 != 0 {
		height -= dy
	}
	if g.edge&2 != 0 {
		height += dy
	}
	scale := w.requested.scale
	if scale == 0 {
		scale = common.ScaleUnit
	}
	ow, oh := s.output.logicalSize(scale)
	nw := constrainWindowSize(uint32(max(int64(1), min(int64(ow), width))), r.minW, r.maxW, uint32(ow))
	nh := constrainWindowSize(uint32(max(int64(1), min(int64(oh), height))), r.minH, r.maxH, uint32(oh))
	if w.requested.width == nw && w.requested.height == nh {
		return nil
	}
	w.requested.width, w.requested.height = nw, nh
	w.requested.anchorX, w.requested.anchorY = g.edge&4 != 0, g.edge&1 != 0
	w.requested.right, w.requested.bottom = int64(g.x)+int64(g.width), int64(g.y)+int64(g.height)
	return c.configureShellChange(r)
}
func (p *inputSeat) finishShellInteraction() error {
	g := p.shellGrab
	p.shellGrab = nil
	if g == nil || g.root.role == nil || g.root.windowID != g.window || g.edge == 0 {
		return nil
	}
	g.root.shellState.requested.resizing = false
	return g.client.configureShellChange(g.root)
}
func (s *surfaceSession) shellEnd(epoch, wid, rev uint64) error {
	p := &s.seat
	g := p.shellGrab
	c, r, e := s.pointerWindow(epoch, wid, rev)
	if e != nil || g == nil || g.epoch != epoch || g.window != wid || g.client != c || g.root != r || p.revision != rev {
		return ErrInput
	}
	return p.finishShellInteraction()
}

// One outstanding menu request, consumed once by the authorized presentation
// owner. No menu contents or window coordinates from an untrusted app grant
// authority to perform another action.
func (s *surfaceSession) takeWindowMenu(epoch, wid, rev uint64) (windowMenuRequest, error) {
	s.events.Lock()
	defer s.events.Unlock()
	_, r, e := s.pointerWindow(epoch, wid, rev)
	p := &s.seat
	m := p.menu
	if e != nil || m == nil || m.epoch != epoch || m.window != wid || m.revision != rev || time.Since(m.issued) > 5*time.Second || p.root != r {
		return windowMenuRequest{}, ErrInput
	}
	p.menu = nil
	return *m, nil
}

// Cancel a shell operation on an overriding mode change. The caller emits
// the combined configure; no second concurrent window grab is retained.
func (s *surfaceSession) cancelShellFor(r *surfaceResource) {
	if s.seat.root == r {
		s.seat.menu = nil
	}
	if g := s.seat.shellGrab; g != nil && g.root == r {
		s.seat.shellGrab = nil
		r.shellState.requested.resizing = false
	}
}

// Focus can also leave the native presentation without another native
// window becoming active. The same epoch/revision fence applies.
func (s *surfaceSession) blurInput(epoch, wid, rev uint64) error {
	s.events.Lock()
	defer s.events.Unlock()
	c, r, e := s.pointerWindow(epoch, wid, rev)
	if e != nil || s.seat.client != c || s.seat.root != r || s.seat.revision != rev {
		return ErrInput
	}
	return s.seat.reset(true)
}

// setWindowMode handles trusted presentation mode actions through the same
// shell state as xdg_toplevel requests. NGS internal adapter is not yet
// activated in the Runtime Manager. Fullscreen preserves the underlying max intent.
func (s *surfaceSession) setWindowMode(epoch, wid, rev uint64, fullscreen, enabled bool) error {
	s.events.Lock()
	defer s.events.Unlock()
	c, r, e := s.windowResource(epoch, wid, rev)
	if e != nil {
		return e
	}
	return c.applyWindowMode(r, fullscreen, enabled)
}
func (c *CoreClient) applyWindowMode(r *surfaceResource, fullscreen, enabled bool) error {
	w := &r.shellState
	if enabled {
		c.session.cancelShellFor(r)
		c.rememberNormal(r)
		w.requested.restorePosition = false
		w.requested.anchorX, w.requested.anchorY = false, false
		w.placement = &placementToken{}
		w.requested.placement = w.placement
	}
	if fullscreen {
		w.requested.fullscreen = enabled
	} else {
		w.requested.maximized = enabled
	}
	if !enabled {
		c.restoreNormal(r)
	}
	return c.configureShellChange(r)
}
