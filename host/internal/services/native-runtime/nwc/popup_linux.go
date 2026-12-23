//go:build linux

package nwc

import (
	"math"

	"nelvi.host/internal/services/native-runtime/common"
)

type popupConfigure struct {
	serial uint32
	rect   common.Rect
}
type popupResource struct {
	id                               uint32
	surface, parent                  *surfaceResource
	root                             *surfaceResource // fixed owner, survives ancestor role destruction
	positioner                       popupPositioner
	requested, configured, dismissed bool
	grabbed                          bool
	pending                          []popupConfigure
	acked, current, offered          common.Rect
}

func (s *surfaceResource) popupMapped() bool {
	return s.popup != nil && !s.popup.dismissed && s.popup.configured && s.source != nil
}
func (s *surfaceResource) shellMapped() bool { return s.windowID != 0 || s.popupMapped() }

// All coordinates are local to the root surface. A popup position is relative
// to the parent's window geometry, not the parent's buffer origin.
func (s *surfaceResource) popupOrigin() (int64, int64) {
	if s.popup == nil {
		return 0, 0
	}
	p := s.popup
	x, y := p.parent.popupOrigin()
	return x + int64(p.parent.effectiveGeometry.X) + int64(p.current.X) - int64(s.effectiveGeometry.X), y + int64(p.parent.effectiveGeometry.Y) + int64(p.current.Y) - int64(s.effectiveGeometry.Y)
}
func (s *surfaceResource) windowSize() (uint32, uint32) {
	if s.effectiveGeometry.Width != 0 && s.effectiveGeometry.Height != 0 {
		return s.effectiveGeometry.Width, s.effectiveGeometry.Height
	}
	if s.popup != nil {
		if s.source != nil {
			if l, e := layerForChild(s, 0, 0); e == nil {
				return l.Destination.Width, l.Destination.Height
			}
		}
		return s.popup.current.Width, s.popup.current.Height
	}
	if s.role != nil {
		return s.role.committedGeometry.RootWidth, s.role.committedGeometry.RootHeight
	}
	return 0, 0
}

// Constrain to the session virtual output, centered around the
// committed root. The root must fit and popups may extend outside it.
// This projection does not require host screen or workspace coordinates.
func (p *popupResource) placement(pos popupPositioner) (common.Rect, error) {
	root := p.root
	if root.role == nil || root.windowID == 0 || !p.parent.shellMapped() {
		return common.Rect{}, ErrSurface
	}
	g := root.role.committedGeometry
	if g.Scale == 0 {
		return common.Rect{}, ErrSurface
	}
	mw, mh := root.session.output.logicalSize(g.Scale)
	if int64(root.effectiveGeometry.Width) > mw || int64(root.effectiveGeometry.Height) > mh {
		return common.Rect{}, ErrSurface
	}
	x, y := p.parent.popupOrigin()
	x += int64(p.parent.effectiveGeometry.X)
	y += int64(p.parent.effectiveGeometry.Y)
	bx, by := int64(root.effectiveGeometry.X)-(mw-int64(root.effectiveGeometry.Width))/2-x, int64(root.effectiveGeometry.Y)-(mh-int64(root.effectiveGeometry.Height))/2-y
	if bx < math.MinInt32 || bx > math.MaxInt32 || by < math.MinInt32 || by > math.MaxInt32 {
		return common.Rect{}, ErrSurface
	}
	w, h := p.parent.windowSize()
	return pos.place(w, h, common.Rect{X: int32(bx), Y: int32(by), Width: uint32(mw), Height: uint32(mh)})
}

func (c *CoreClient) positionerHandle(r *Request) error {
	id, v := r.Object.ID, r.Values
	p, ok := c.positioners[id]
	if !ok {
		return ErrProtocol
	}
	switch r.Method {
	case "destroy":
		delete(c.positioners, id)
		return nil
	case "set_size":
		p.width, p.height = int32(v[0].Word), int32(v[1].Word)
		if p.width <= 0 || p.height <= 0 {
			return requestError{0}
		}
	case "set_anchor_rect":
		if int32(v[2].Word) <= 0 || int32(v[3].Word) <= 0 {
			return requestError{0}
		}
		p.anchorRect = common.Rect{X: int32(v[0].Word), Y: int32(v[1].Word), Width: v[2].Word, Height: v[3].Word}
	case "set_anchor":
		if v[0].Word > 8 {
			return requestError{0}
		}
		p.anchor = v[0].Word
	case "set_gravity":
		if v[0].Word > 8 {
			return requestError{0}
		}
		p.gravity = v[0].Word
	case "set_constraint_adjustment":
		if v[0].Word & ^uint32(63) != 0 {
			return requestError{0}
		}
		p.adjust = v[0].Word
	case "set_offset":
		p.offsetX, p.offsetY = int32(v[0].Word), int32(v[1].Word)
	case "set_reactive":
		p.reactive = true
	case "set_parent_size":
		p.parentWidth, p.parentHeight = int32(v[0].Word), int32(v[1].Word)
		if p.parentWidth <= 0 || p.parentHeight <= 0 {
			return requestError{0}
		}
	case "set_parent_configure":
		p.parentConfigure = v[0].Word
	default:
		return ErrProtocol
	}
	c.positioners[id] = p
	return nil
}
func (c *CoreClient) configurePopup(p *popupResource, token *uint32) error {
	if p.dismissed {
		return nil
	}
	rect, e := p.placement(p.positioner)
	if e != nil {
		return c.dismissPopup(p, true)
	}
	if len(p.pending) >= maxOutstandingConfigures {
		return ErrSurface
	}
	serial := c.nextSerial()
	p.requested = true
	p.offered = rect
	p.pending = append(p.pending, popupConfigure{serial, rect})
	if token != nil {
		if e = c.d.sendEvent(p.id, "repositioned", appendWord(nil, *token), nil); e != nil {
			return e
		}
	}
	body := appendWord(nil, uint32(rect.X))
	body = appendWord(body, uint32(rect.Y))
	body = appendWord(body, rect.Width)
	body = appendWord(body, rect.Height)
	if e = c.d.sendEvent(p.id, "configure", body, nil); e != nil {
		return e
	}
	return c.d.sendEvent(p.surface.shellID, "configure", appendWord(nil, serial), nil)
}
func (p *popupResource) ack(serial uint32) error {
	for i, v := range p.pending {
		if v.serial == serial {
			p.acked = v.rect
			p.configured = true
			p.pending = append(p.pending[:0], p.pending[i+1:]...)
			return nil
		}
	}
	return requestError{4} // xdg_surface.invalid_serial
}
func (c *CoreClient) dismissChildren(s *surfaceResource) error {
	root := s.root()
	if s.popup != nil {
		root = s.popup.root
	}
	for i := len(root.popupOrder) - 1; i >= 0; i-- {
		p := root.popupOrder[i]
		if p.dismissed {
			continue
		}
		for parent := p.parent; parent != nil; {
			if parent == s {
				if e := c.dismissPopup(p, true); e != nil {
					return e
				}
				break
			}
			if parent.popup == nil {
				break
			}
			parent = parent.popup.parent
		}
	}
	return nil
}
func (c *CoreClient) dismissPopup(p *popupResource, notify bool) error {
	if p.dismissed {
		return nil
	}
	if e := c.dismissChildren(p.surface); e != nil {
		return e
	}
	p.dismissed = true
	if c.session.seat.grab == p {
		c.session.seat.grab = nil
		if p.parent.popup != nil && p.parent.popup.grabbed && !p.parent.popup.dismissed {
			c.session.seat.grab = p.parent.popup
		}
	}
	p.grabbed = false
	p.pending = nil
	p.configured = false
	s := p.surface
	if s.source != nil {
		_ = s.source.Release()
		s.source = nil
	}
	s.attachment.Release()
	s.attachment = nil
	s.pendingAttach = false
	if e := c.destroyCallbacks(append(s.waiting, s.callbacks...)); e != nil {
		return e
	}
	s.waiting = nil
	s.callbacks = nil
	if notify {
		return c.d.sendEvent(p.id, "popup_done", nil, nil)
	}
	return nil
}
func (c *CoreClient) popupHandle(r *Request) error {
	p := c.popups[r.Object.ID]
	if p == nil {
		return ErrProtocol
	}
	switch r.Method {
	case "destroy":
		root := p.root
		if !p.dismissed {
			for i := len(root.popupOrder) - 1; i >= 0; i-- {
				q := root.popupOrder[i]
				if q.dismissed {
					continue
				}
				if q != p {
					return objectRequestError{p.surface.wmID, 2}
				}
				break
			}
		}
		if e := c.dismissPopup(p, false); e != nil {
			return e
		}
		for i, q := range p.parent.popups {
			if q == p {
				copy(p.parent.popups[i:], p.parent.popups[i+1:])
				p.parent.popups[len(p.parent.popups)-1] = nil
				p.parent.popups = p.parent.popups[:len(p.parent.popups)-1]
				break
			}
		}
		for i, q := range root.popupOrder {
			if q == p {
				copy(root.popupOrder[i:], root.popupOrder[i+1:])
				root.popupOrder[len(root.popupOrder)-1] = nil
				root.popupOrder = root.popupOrder[:len(root.popupOrder)-1]
				break
			}
		}
		p.surface.popup = nil
		delete(c.popups, p.id)
		return c.redraw(root)
	case "grab":
		if p.surface.source != nil || p.grabbed {
			return requestError{0}
		}
		if c.session.seat.grabPopup(c, p, r.Values[1].Word) {
			return nil
		}
		if e := c.dismissPopup(p, true); e != nil {
			return e
		}
		return c.redraw(p.root)
	case "reposition":
		pos, ok := c.positioners[r.Values[0].Word]
		if !ok || p.dismissed || !p.surface.popupMapped() {
			return ErrSurface
		}
		p.positioner = pos
		token := r.Values[1].Word
		if e := c.configurePopup(p, &token); e != nil {
			return e
		}
		if p.dismissed {
			return c.redraw(p.root)
		}
		return nil
	}
	return ErrProtocol
}
func (c *CoreClient) commitPopup(s *surfaceResource) (CommitResult, error) {
	p := s.popup
	if p.dismissed {
		if s.pendingAttach && s.attachment != nil {
			return CommitResult{}, ErrSurface
		}
		if e := c.destroyCallbacks(append(s.waiting, s.callbacks...)); e != nil {
			return CommitResult{}, e
		}
		s.waiting = nil
		s.callbacks = nil
		s.pendingAttach = false
		return CommitResult{}, nil
	}
	if s.pendingAttach && (s.pending.offsetX != 0 || s.pending.offsetY != 0) {
		return CommitResult{}, ErrSurface
	}
	if !p.parent.shellMapped() {
		return CommitResult{}, ErrSurface
	}
	if !p.requested {
		if s.attachment != nil {
			return CommitResult{}, objectRequestError{s.shellID, 3}
		}
		s.pendingAttach = false
		return CommitResult{}, c.configurePopup(p, nil)
	}
	if s.attachment != nil && s.source == nil {
		seen := false
		for _, q := range p.root.popupOrder {
			if q == p {
				seen = true
				continue
			}
			if seen && q.surface.popupMapped() {
				return CommitResult{}, objectRequestError{s.wmID, 2}
			}
		}
	}
	if s.attachment != nil && !p.configured {
		return CommitResult{}, objectRequestError{s.shellID, 3}
	}
	if s.pendingAttach && s.attachment == nil && s.source != nil {
		if e := c.dismissPopup(p, false); e != nil {
			return CommitResult{}, e
		}
		return CommitResult{}, nil
	}
	res, e := s.commit()
	if e != nil {
		return res, e
	}
	if s.source != nil {
		p.current = p.acked
	}
	if s.geometrySet {
		s.geometry = s.pendingGeometry
		s.geometrySet = false
	}
	return res, nil
}

// React to committed parent geometry changes, never pending client state.
// A changed placement gets a fresh configure; old geometry stays visible until
// acknowledgement and commit. If no bounded position remains, dismiss safely.
func (c *CoreClient) refreshPopups(parent *surfaceResource) error {
	changed := false
	for _, p := range parent.popups {
		if p.dismissed || !p.requested {
			continue
		}
		if p.positioner.reactive {
			r, e := p.placement(p.positioner)
			if e != nil {
				if e = c.dismissPopup(p, true); e != nil {
					return e
				}
				changed = true
				continue
			}
			if r != p.offered {
				if e = c.configurePopup(p, nil); e != nil {
					return e
				}
			}
		}
		if p.surface.popupMapped() {
			if e := c.refreshPopups(p.surface); e != nil {
				return e
			}
		}
	}
	if changed {
		return c.redraw(parent.root())
	}
	return nil
}
