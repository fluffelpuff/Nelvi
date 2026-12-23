//go:build linux

package nwc

import (
	"errors"
	"math"
	"sort"
	"time"

	"nelvi.host/internal/services/native-runtime/common"
)

var ErrInput = errors.New("native graphics: input not authorized for current window or geometry")

// The hit list is derived from the exact layers of a successfully published
// frame, in paint order. Coordinates are signed 24.8, relative to the XDG
// window geometry, including the negative canvas overflow. No guest object ID
// is accepted as an external window identity.
type surfaceHit struct {
	surface *surfaceResource
	rect    common.Rect
}

func containsFixed(r common.Rect, x, y int64) bool {
	x0, y0 := int64(r.X)*256, int64(r.Y)*256
	return x >= x0 && y >= y0 && x < x0+int64(r.Width)*256 && y < y0+int64(r.Height)*256
}
func (r surfaceRegion) containsFixed(x, y int64) bool {
	if !r.set {
		return true
	}
	inside := false
	for _, op := range r.ops {
		if containsFixed(op.rect, x, y) {
			inside = !op.subtract
		}
	}
	return inside
}
func (h surfaceHit) local(x, y int32) (int32, int32, bool) {
	lx, ly := int64(x)-int64(h.rect.X)*256, int64(y)-int64(h.rect.Y)*256
	if lx < math.MinInt32 || lx > math.MaxInt32 || ly < math.MinInt32 || ly > math.MaxInt32 {
		return 0, 0, false
	}
	return int32(lx), int32(ly), true
}
func (c *CoreClient) hit(root *surfaceResource, x, y int32) (surfaceHit, bool) {
	for i := len(root.hits) - 1; i >= 0; i-- {
		h := root.hits[i]
		if c.surfaces[h.surface.id] != h.surface || !h.surface.outputVisible() || !containsFixed(h.rect, int64(x), int64(y)) {
			continue
		}
		lx, ly, ok := h.local(x, y)
		if ok && h.surface.current.input.containsFixed(int64(lx), int64(ly)) {
			return h, true
		}
	}
	return surfaceHit{}, false
}

// The one session-wide pointer state is mutated only under surfaceSession.events.
// This is an internal compositor interface; activation still requires the
// future verified private manager transport. Nothing is exposed to a guest.
// The manager, not this seat, allocates unique transport epochs.
type inputSeat struct {
	epoch, window, revision uint64
	client                  *CoreClient
	root                    *surfaceResource
	focus                   surfaceHit
	x, y                    int32
	positioned              bool
	buttons                 map[uint32]bool
	pressSerial             uint32
	dragPress               dragPress
	pressTime               time.Time
	selectionSerial         uint32
	selectionTime           time.Time
	pressSurface            *surfaceResource
	pressSeatClient         *CoreClient
	grab                    *popupResource
	contacts                map[uint32]*touchContact
	keyFocus                *surfaceResource
	cursor                  cursorState
	enterSerials            map[uint32]uint32
	keys                    map[uint32]bool
	shellGrab               *shellInteraction
	menu                    *windowMenuRequest
}

func (s *surfaceSession) beginInputLease(epoch uint64) error {
	s.events.Lock()
	defer s.events.Unlock()
	if epoch == 0 || s.seat.epoch != 0 {
		return ErrInput
	}
	s.seat.epoch = epoch
	return nil
}
func (s *surfaceSession) endInputLease(epoch uint64) error {
	s.events.Lock()
	defer s.events.Unlock()
	if epoch == 0 || epoch != s.seat.epoch {
		return ErrInput
	}
	err := s.seat.reset(true)
	s.selection.clear()
	s.seat = inputSeat{}
	return err
}
func (s *surfaceSession) windowResource(epoch, wid, rev uint64) (*CoreClient, *surfaceResource, error) {
	if epoch == 0 || epoch != s.seat.epoch || wid == 0 || rev == 0 {
		return nil, nil, ErrInput
	}
	l, e := s.pipeline.Frame(wid)
	if e != nil {
		return nil, nil, ErrInput
	}
	m, e := l.Metadata()
	_ = l.Release()
	if e != nil || m.Geometry.Revision != rev {
		return nil, nil, ErrInput
	}
	for c := range s.clients {
		for _, r := range c.tops {
			if r.windowID == wid && r.role != nil {
				return c, r, nil
			}
		}
	}
	return nil, nil, ErrInput
}

func (s *surfaceSession) pointerWindow(epoch, wid, rev uint64) (*CoreClient, *surfaceResource, error) {
	c, r, e := s.windowResource(epoch, wid, rev)
	if e != nil || r.shellState.minimized {
		return nil, nil, ErrInput
	}
	return c, r, nil
}

// Focus is an explicit trusted window action, never implicit in an input
// packet. A change fences held pointer buttons and popup authority first.
func (s *surfaceSession) focusInput(epoch, wid, rev uint64) error {
	s.events.Lock()
	defer s.events.Unlock()
	c, r, e := s.pointerWindow(epoch, wid, rev)
	if e != nil {
		return e
	}
	p := &s.seat
	if p.client == c && p.window == wid && p.revision == rev {
		return nil
	}
	if e = p.reset(true); e != nil {
		return e
	}
	p.client, p.root, p.window, p.revision = c, r, wid, rev
	if e = p.reconcileKeyboard(); e != nil {
		return e
	}
	return c.setActivated(r, true)
}
func (p *inputSeat) pointerIDs() []uint32 {
	if p.client == nil {
		return nil
	}
	ids := make([]uint32, 0, len(p.client.pointers))
	for id := range p.client.pointers {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}
func (p *inputSeat) emit(name string, body []byte) error {
	for _, id := range p.pointerIDs() {
		if e := p.client.d.sendEvent(id, name, body, nil); e != nil {
			return e
		}
	}
	return nil
}
func (p *inputSeat) frame() error {
	for _, id := range p.pointerIDs() {
		o, ok := p.client.d.objects.Object(id)
		if ok && o.Version >= 5 {
			if e := p.client.d.sendEvent(id, "frame", nil, nil); e != nil {
				return e
			}
		}
	}
	return nil
}
func (p *inputSeat) time() uint32 { return uint32(time.Since(p.client.started) / time.Millisecond) }
func pointerWords(v ...uint32) []byte {
	var b []byte
	for _, n := range v {
		b = appendWord(b, n)
	}
	return b
}
func (p *inputSeat) leave() error {
	if p.focus.surface == nil {
		return nil
	}
	id := p.focus.surface.id
	valid := p.client.surfaces[id] == p.focus.surface
	p.focus = surfaceHit{}
	p.enterSerials = nil
	p.clearCursor()
	p.clearPress()
	if !valid {
		return nil
	}
	if e := p.emit("leave", pointerWords(p.client.nextSerial(), id)); e != nil {
		return e
	}
	if e := p.frame(); e != nil {
		return e
	}
	return p.client.syncOutputs()
}
func (p *inputSeat) setHit(h surfaceHit, x, y int32) error {
	if h.surface == p.focus.surface {
		p.focus = h
		if h.surface == nil {
			return nil
		}
		lx, ly, ok := h.local(x, y)
		if !ok {
			return ErrInput
		}
		if e := p.emit("motion", pointerWords(p.time(), uint32(lx), uint32(ly))); e != nil {
			return e
		}
		return p.frame()
	}
	if e := p.leave(); e != nil {
		return e
	}
	if h.surface == nil {
		return nil
	}
	lx, ly, ok := h.local(x, y)
	if !ok {
		return ErrInput
	}
	p.focus = h
	serial := p.client.nextSerial()
	p.enterSerials = map[uint32]uint32{}
	for _, id := range p.pointerIDs() {
		p.enterSerials[id] = serial
	}
	if e := p.emit("enter", pointerWords(serial, h.surface.id, uint32(lx), uint32(ly))); e != nil {
		return e
	}
	return p.frame()
}
func (p *inputSeat) clearPress() {
	p.pressSerial = 0
	p.dragPress = dragPress{}
	p.pressSurface = nil
	p.pressSeatClient = nil
	p.pressTime = time.Time{}
}
func (p *inputSeat) recordInputSerial(c *CoreClient, surface *surfaceResource, serial uint32) {
	p.pressSerial = serial
	p.pressSurface = surface
	p.pressSeatClient = c
	p.pressTime = time.Now()
	p.selectionSerial = serial
	p.selectionTime = p.pressTime
}
func (p *inputSeat) releaseButtons() error {
	defer func() { p.buttons = nil; p.clearPress() }()
	if p.focus.surface == nil || p.client.surfaces[p.focus.surface.id] != p.focus.surface {
		return nil
	}
	for _, b := range []uint32{272, 273, 274, 275, 276} {
		if p.buttons[b] {
			if e := p.emit("button", pointerWords(p.client.nextSerial(), p.time(), b, 0)); e != nil {
				return e
			}
		}
	}
	if len(p.buttons) > 0 {
		return p.frame()
	}
	return nil
}
func (p *inputSeat) dismissGrabOutside(hit *surfaceResource) error {
	if p.grab == nil {
		return nil
	}
	top := p.grab
	for top.parent.popup != nil && top.parent.popup.grabbed && !withinPopup(hit, top.parent.popup) {
		top = top.parent.popup
	}
	if top.dismissed {
		p.grab = nil
		return nil
	}
	if e := p.client.dismissPopup(top, true); e != nil {
		return e
	}
	if e := p.client.redraw(top.root); e != nil {
		return e
	}
	return p.client.syncOutputs()
}
func (p *inputSeat) reset(dismiss bool) error {
	if p.client != nil {
		p.client.session.endDrag(false, true)
		_ = p.client.session.selection.setFocus(nil)
	}
	p.selectionSerial = 0
	// Clear local state even if the peer cannot receive the synthetic releases.
	e := p.leaveKeyboard()
	if q := p.releaseButtons(); e == nil {
		e = q
	}
	if q := p.cancelTouches(); e == nil {
		e = q
	}
	if q := p.leave(); e == nil {
		e = q
	}
	if dismiss {
		if q := p.dismissGrabOutside(nil); e == nil {
			e = q
		}
	}
	if q := p.finishShellInteraction(); e == nil {
		e = q
	}
	p.menu = nil
	if p.client != nil && p.root != nil && p.root.windowID != 0 && p.root.role != nil {
		if q := p.client.setActivated(p.root, false); e == nil {
			e = q
		}
	}
	p.client = nil
	p.root = nil
	p.window = 0
	p.revision = 0
	p.positioned = false
	p.focus = surfaceHit{}
	p.enterSerials = nil
	p.clearCursor()
	p.buttons = nil
	p.clearPress()
	p.grab = nil
	return e
}
func (p *inputSeat) dropClient(c *CoreClient) {
	if p.client == c {
		p.clearCursor()
		if c.session.keyboard != nil {
			for _, key := range p.keyList() {
				c.session.keyboard.update(key, false)
			}
		}
		epoch := p.epoch
		*p = inputSeat{epoch: epoch}
	}
}
func (p *inputSeat) reconcile(s *surfaceSession) error {
	if p.client == nil {
		return nil
	}
	if p.root == nil || p.root.windowID != p.window || p.root.role == nil {
		return p.reset(true)
	}
	l, e := s.pipeline.Frame(p.window)
	if e != nil {
		return p.reset(true)
	}
	m, e := l.Metadata()
	_ = l.Release()
	if e != nil {
		return p.reset(true)
	}
	if m.Geometry.Revision != p.revision {
		p.menu = nil
		s.endDrag(false, true)
		p.selectionSerial = 0
		if e := p.releaseKeys(); e != nil {
			return e
		}
		if e = p.cancelTouches(); e != nil {
			return e
		}
		if e = p.releaseButtons(); e != nil {
			return e
		}
		if e = p.leave(); e != nil {
			return e
		}
		p.positioned = false
		p.revision = m.Geometry.Revision
	}
	if g := p.shellGrab; g != nil {
		if g.press.surface == nil || p.client.surfaces[g.press.surface.id] != g.press.surface || !g.press.surface.outputVisible() {
			return p.finishShellInteraction()
		}
		return nil
	}
	if p.grab != nil && p.grab.dismissed {
		p.grab = nil
	}
	if p.focus.surface != nil && (!p.focus.surface.outputVisible() || p.client.surfaces[p.focus.surface.id] != p.focus.surface) {
		// The target may already have been destroyed; don't emit an event
		// referencing a retired/reused object ID.
		if e := p.releaseButtons(); e != nil {
			return e
		}
		if e := p.leave(); e != nil {
			return e
		}
		p.positioned = false
	}
	if e := p.reconcileKeyboard(); e != nil {
		return e
	}
	if e := p.reconcileTouches(); e != nil {
		return e
	}
	if p.positioned && len(p.buttons) == 0 && (s.drag == nil || s.drag.dropped) {
		h, _ := p.client.hit(p.root, p.x, p.y)
		if h != p.focus {
			return p.setHit(h, p.x, p.y)
		}
	}
	return nil
}
func (s *surfaceSession) pointerMotion(epoch, wid, rev uint64, x, y int32) error {
	s.events.Lock()
	defer s.events.Unlock()
	if g := s.seat.shellGrab; g != nil {
		if g.press.touch {
			return ErrInput
		}
		return s.shellMotion(epoch, wid, rev, x, y)
	}
	if d := s.drag; d != nil && !d.dropped {
		if d.press.touch {
			return ErrInput
		}
		return s.dragMotion(epoch, wid, rev, x, y)
	}
	c, r, e := s.pointerWindow(epoch, wid, rev)
	if e != nil {
		return e
	}
	p := &s.seat
	if p.client != c || p.root != r || p.window != wid || p.revision != rev {
		return ErrInput
	}
	p.x, p.y, p.positioned = x, y, true
	if len(p.buttons) > 0 && p.focus.surface != nil {
		// Implicit grab: keep the original recipient until all buttons are up.
		for _, h := range r.hits {
			if h.surface == p.focus.surface {
				return p.setHit(h, x, y)
			}
		}
		return ErrInput
	}
	h, _ := c.hit(r, x, y)
	return p.setHit(h, x, y)
}
func validPointerButton(b uint32) bool { return b >= 272 && b <= 276 }
func withinPopup(surface *surfaceResource, pop *popupResource) bool {
	for surface != nil {
		if surface == pop.surface {
			return true
		}
		if surface.sub != nil {
			surface = surface.sub.parent
		} else if surface.popup != nil {
			surface = surface.popup.parent
		} else {
			break
		}
	}
	return false
}
func (s *surfaceSession) pointerButton(epoch, wid, rev uint64, b uint32, down bool) error {
	s.events.Lock()
	defer s.events.Unlock()
	if g := s.seat.shellGrab; g != nil {
		if g.press.touch || down || b != g.press.button {
			return ErrInput
		}
		return s.shellEnd(epoch, wid, rev)
	}
	if d := s.drag; d != nil && !d.dropped {
		if d.press.touch || down || b != d.press.button {
			return ErrInput
		}
		return s.dropDrag(epoch, wid, rev)
	}
	c, r, e := s.pointerWindow(epoch, wid, rev)
	if e != nil {
		return e
	}
	p := &s.seat
	if p.client != c || p.root != r || p.revision != rev || !p.positioned || !validPointerButton(b) || p.buttons[b] == down {
		return ErrInput
	}
	if down && p.grab != nil {
		h, _ := c.hit(r, p.x, p.y)
		if !withinPopup(h.surface, p.grab) {
			if e = p.cancelTouches(); e != nil {
				return e
			}
			if e = p.releaseButtons(); e != nil {
				return e
			}
			if e = p.leave(); e != nil {
				return e
			}
			if e = p.dismissGrabOutside(h.surface); e != nil {
				return e
			}
			p.positioned = false
			return p.reconcile(s)
		}
	}
	if p.focus.surface == nil || len(p.pointerIDs()) == 0 {
		return ErrInput
	}
	serial := c.nextSerial()
	state := uint32(0)
	if down {
		state = 1
	}
	if e = p.emit("button", pointerWords(serial, p.time(), b, state)); e != nil {
		return e
	}
	if e = p.frame(); e != nil {
		return e
	}
	if down {
		if p.buttons == nil {
			p.buttons = map[uint32]bool{}
		}
		p.buttons[b] = true
	} else {
		delete(p.buttons, b)
		if len(p.buttons) == 0 {
			h, _ := c.hit(r, p.x, p.y)
			if h.surface != p.focus.surface {
				return p.setHit(h, p.x, p.y)
			}
		}
	}
	p.recordInputSerial(c, p.focus.surface, serial)
	if down {
		p.dragPress = dragPress{serial: serial, surface: p.focus.surface, button: b, x: p.x, y: p.y, at: p.pressTime}
	} else {
		p.dragPress = dragPress{}
	}
	return nil
}
func (s *surfaceSession) pointerAxis(epoch, wid, rev uint64, dx, dy int32) error {
	s.events.Lock()
	defer s.events.Unlock()
	if s.seat.shellGrab != nil {
		return ErrInput
	}
	if d := s.drag; d != nil && !d.dropped {
		return ErrInput
	}
	c, r, e := s.pointerWindow(epoch, wid, rev)
	if e != nil {
		return e
	}
	p := &s.seat
	if p.client != c || p.root != r || p.revision != rev || !p.positioned || p.focus.surface == nil {
		return ErrInput
	}
	if dx == 0 && dy == 0 {
		return nil
	}
	for _, id := range p.pointerIDs() {
		o, _ := c.d.objects.Object(id)
		if o.Version >= 5 {
			if e = c.d.sendEvent(id, "axis_source", pointerWords(0), nil); e != nil {
				return e
			}
		}
	}
	if dy != 0 {
		if e = p.emit("axis", pointerWords(p.time(), 0, uint32(dy))); e != nil {
			return e
		}
	}
	if dx != 0 {
		if e = p.emit("axis", pointerWords(p.time(), 1, uint32(dx))); e != nil {
			return e
		}
	}
	return p.frame()
}

// Only a genuine, unconsumed button or touch event delivered to the same client and
// parent tree may grant a popup grab. A nested grab requires its grabbing
// parent to be the current topmost grab. Invalid grabs remain fail closed.
func (p *inputSeat) grabPopup(c *CoreClient, pop *popupResource, serial uint32) bool {
	if p.shellGrab != nil || p.epoch == 0 || p.client != c || p.pressSeatClient != c || serial == 0 || serial != p.pressSerial || time.Since(p.pressTime) > 5*time.Second || p.root != pop.root || pop.dismissed || pop.surface.source != nil || pop.grabbed {
		return false
	}
	if p.grab != nil && pop.parent != p.grab.surface {
		return false
	}
	if p.grab == nil && pop.parent.popup != nil {
		return false
	}
	if p.pressSurface == nil || c.surfaces[p.pressSurface.id] != p.pressSurface || !p.pressSurface.outputVisible() {
		return false
	}
	for hit := p.pressSurface; hit != nil; {
		if hit == pop.parent {
			p.clearPress()
			p.grab = pop
			pop.grabbed = true
			return true
		}
		if hit.sub != nil {
			hit = hit.sub.parent
		} else {
			break
		}
	}
	return false
}

// Seat requests use the managed registry and per-client input authority.
func (c *CoreClient) pointerHandle(r *Request) error {
	switch r.Object.Interface + "." + r.Method {
	case "wl_seat.get_keyboard":
		if c.session.keyboard == nil {
			return ErrInput
		}
		_, e := constructor(r, "wl_keyboard")
		return e
	case "wl_keyboard.release":
		delete(c.keyboards, r.Object.ID)
		return nil
	case "wl_seat.get_pointer":
		_, e := constructor(r, "wl_pointer")
		return e
	case "wl_seat.get_touch":
		_, e := constructor(r, "wl_touch")
		return e
	case "wl_touch.release":
		c.session.seat.dropTouchResource(c, r.Object.ID)
		delete(c.touches, r.Object.ID)
		return nil
	case "wl_seat.release":
		return nil
	case "wl_pointer.set_cursor":
		return c.setCursor(r)
	case "wl_pointer.release":
		if c.session.seat.client == c {
			delete(c.session.seat.enterSerials, r.Object.ID)
		}
		delete(c.pointers, r.Object.ID)
		for device, pointer := range c.cursorDevices {
			if pointer == r.Object.ID {
				delete(c.cursorDevices, device)
			}
		}
		return nil
	case "wp_cursor_shape_manager_v1.destroy":
		return nil
	case "wp_cursor_shape_manager_v1.get_pointer":
		id, e := constructor(r, "wp_cursor_shape_device_v1")
		if e != nil || len(r.Values) != 2 || !c.pointers[r.Values[1].Word] {
			return ErrProtocol
		}
		if c.cursorDevices == nil {
			c.cursorDevices = make(map[uint32]uint32)
		}
		c.cursorDevices[id] = r.Values[1].Word
		return nil
	case "wp_cursor_shape_device_v1.destroy":
		delete(c.cursorDevices, r.Object.ID)
		return nil
	case "wp_cursor_shape_device_v1.set_shape":
		return c.setCursorShape(r)
	default:
		return ErrProtocol
	}
}
func (c *CoreClient) pointerBound(id uint32) error {
	c.pointers[id] = true
	p := &c.session.seat
	if p.client != c || p.focus.surface == nil {
		return nil
	}
	lx, ly, ok := p.focus.local(p.x, p.y)
	if !ok {
		return ErrInput
	}
	serial := c.nextSerial()
	if p.enterSerials == nil {
		p.enterSerials = map[uint32]uint32{}
	}
	p.enterSerials[id] = serial
	if e := c.d.sendEvent(id, "enter", pointerWords(serial, p.focus.surface.id, uint32(lx), uint32(ly)), nil); e != nil {
		return e
	}
	o, _ := c.d.objects.Object(id)
	if o.Version >= 5 {
		return c.d.sendEvent(id, "frame", nil, nil)
	}
	return nil
}
