//go:build linux

package nwc

import (
	"sort"
)

const maxSeatTouches = 16

// Each contact keeps the receiving surface and the exact wl_touch resources
// that received down. A later bound/reused object never receives an orphaned
// motion or up. Contacts cannot migrate between native windows or clients.
type touchContact struct {
	hit       surfaceHit
	receivers map[uint32]bool
}

func sortedTouchReceivers(receivers map[uint32]bool) []uint32 {
	ids := make([]uint32, 0, len(receivers))
	for id := range receivers {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}
func (p *inputSeat) touchEmit(receivers map[uint32]bool, name string, body []byte) error {
	for _, id := range sortedTouchReceivers(receivers) {
		if !p.client.touches[id] {
			continue
		}
		if e := p.client.d.sendEvent(id, name, body, nil); e != nil {
			return e
		}
	}
	return nil
}
func (p *inputSeat) touchEvent(contact *touchContact, name string, body []byte) error {
	if e := p.touchEmit(contact.receivers, name, body); e != nil {
		return e
	}
	return p.touchEmit(contact.receivers, "frame", nil)
}
func (p *inputSeat) dropTouchResource(c *CoreClient, id uint32) {
	if p.client != c {
		return
	}
	for tid, contact := range p.contacts {
		delete(contact.receivers, id)
		if len(contact.receivers) == 0 {
			delete(p.contacts, tid)
		}
	}
	if len(p.contacts) == 0 {
		p.clearPress()
	}
}
func (p *inputSeat) cancelTouches() error {
	if len(p.contacts) == 0 {
		return nil
	}
	all := map[uint32]bool{}
	for _, ct := range p.contacts {
		for id := range ct.receivers {
			all[id] = true
		}
	}
	p.contacts = nil
	p.clearPress()
	return p.touchEmit(all, "cancel", nil)
}
func (p *inputSeat) reconcileTouches() error {
	for _, ct := range p.contacts {
		found := false
		for _, h := range p.root.hits {
			if h.surface == ct.hit.surface && p.client.surfaces[h.surface.id] == h.surface && h.surface.outputVisible() {
				ct.hit = h
				found = true
				break
			}
		}
		if !found {
			return p.cancelTouches()
		}
	}
	return nil
}
func (s *surfaceSession) touchDown(epoch, wid, rev uint64, id uint32, x, y int32) error {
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
	if p.client != c || p.root != r || p.revision != rev || p.contacts[id] != nil || len(p.contacts) >= maxSeatTouches || len(c.touches) == 0 {
		return ErrInput
	}
	h, ok := c.hit(r, x, y)
	if p.grab != nil && !withinPopup(h.surface, p.grab) {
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
	if !ok {
		return ErrInput
	}
	lx, ly, ok := h.local(x, y)
	if !ok {
		return ErrInput
	}
	ct := &touchContact{hit: h, receivers: map[uint32]bool{}}
	for rid := range c.touches {
		ct.receivers[rid] = true
	}
	serial := c.nextSerial()
	if e = p.touchEvent(ct, "down", pointerWords(serial, p.time(), h.surface.id, id, uint32(lx), uint32(ly))); e != nil {
		return e
	}
	if p.contacts == nil {
		p.contacts = map[uint32]*touchContact{}
	}
	p.contacts[id] = ct
	p.recordInputSerial(c, h.surface, serial)
	p.dragPress = dragPress{serial: serial, surface: h.surface, touch: true, contact: id, x: x, y: y, at: p.pressTime}
	return nil
}
func (s *surfaceSession) touchMotion(epoch, wid, rev uint64, id uint32, x, y int32) error {
	s.events.Lock()
	defer s.events.Unlock()
	if g := s.seat.shellGrab; g != nil {
		if !g.press.touch || g.press.contact != id {
			return ErrInput
		}
		return s.shellMotion(epoch, wid, rev, x, y)
	}
	if d := s.drag; d != nil && !d.dropped {
		if !d.press.touch || d.press.contact != id {
			return ErrInput
		}
		return s.dragMotion(epoch, wid, rev, x, y)
	}
	c, r, e := s.pointerWindow(epoch, wid, rev)
	if e != nil {
		return e
	}
	p := &s.seat
	ct := p.contacts[id]
	if p.client != c || p.root != r || p.revision != rev || ct == nil {
		return ErrInput
	}
	lx, ly, ok := ct.hit.local(x, y)
	if !ok {
		return ErrInput
	}
	if p.dragPress.touch && p.dragPress.contact == id {
		p.dragPress.x = x
		p.dragPress.y = y
	}
	return p.touchEvent(ct, "motion", pointerWords(p.time(), id, uint32(lx), uint32(ly)))
}
func (s *surfaceSession) touchUp(epoch, wid, rev uint64, id uint32) error {
	s.events.Lock()
	defer s.events.Unlock()
	if g := s.seat.shellGrab; g != nil {
		if !g.press.touch || g.press.contact != id {
			return ErrInput
		}
		return s.shellEnd(epoch, wid, rev)
	}
	if d := s.drag; d != nil && !d.dropped {
		if !d.press.touch || d.press.contact != id {
			return ErrInput
		}
		return s.dropDrag(epoch, wid, rev)
	}
	c, r, e := s.pointerWindow(epoch, wid, rev)
	if e != nil {
		return e
	}
	p := &s.seat
	ct := p.contacts[id]
	if p.client != c || p.root != r || p.revision != rev || ct == nil {
		return ErrInput
	}
	serial := c.nextSerial()
	delete(p.contacts, id)
	if e = p.touchEvent(ct, "up", pointerWords(serial, p.time(), id)); e != nil {
		return e
	}
	p.recordInputSerial(c, ct.hit.surface, serial)
	p.dragPress = dragPress{}
	return nil
}
func (s *surfaceSession) touchCancel(epoch, wid, rev uint64) error {
	s.events.Lock()
	defer s.events.Unlock()
	if g := s.seat.shellGrab; g != nil {
		if !g.press.touch {
			return ErrInput
		}
		return s.shellEnd(epoch, wid, rev)
	}
	if d := s.drag; d != nil && !d.dropped {
		if !d.press.touch || epoch != d.epoch {
			return ErrInput
		}
		if _, _, e := s.pointerWindow(epoch, wid, rev); e != nil {
			return e
		}
		s.endDrag(false, true)
		return nil
	}
	c, r, e := s.pointerWindow(epoch, wid, rev)
	if e != nil {
		return e
	}
	p := &s.seat
	if p.client != c || p.root != r || p.revision != rev {
		return ErrInput
	}
	return p.cancelTouches()
}
