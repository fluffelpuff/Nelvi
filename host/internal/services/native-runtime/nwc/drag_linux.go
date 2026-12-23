//go:build linux

package nwc

import (
	"sort"
	"time"

	"nelvi.host/internal/services/native-runtime/common"
	"nelvi.host/internal/services/native-runtime/nga"
)

const (
	dragCopy uint32 = 1
	dragMove uint32 = 2
	dragAsk  uint32 = 4
	dragMask        = dragCopy | dragMove | dragAsk
)

// A drag may start only from a real held pointer button or touch down. Key
// events, release events and stale popup/selection serials cannot start one.
type dragPress struct {
	serial          uint32
	surface         *surfaceResource
	button, contact uint32
	touch           bool
	x, y            int32
	at              time.Time
}

type dragState struct {
	origin                              *CoreClient
	originSurface                       *surfaceResource
	originDevice                        uint32
	source                              *selectionSource
	epoch, originWindow, originRevision uint64
	press                               dragPress
	target                              *CoreClient
	hit                                 surfaceHit
	targetWindow, targetRevision        uint64
	device, offer, enterSerial          uint32
	mime                                string
	action                              uint32
	dropped, wasAsk, failed             bool
	transfers                           []*selectionTransfer
	icon                                *surfaceResource
	iconImage                           *common.Lease
	iconX, iconY                        int64
}

func dataVersion(c *CoreClient, id uint32) uint32 {
	if c == nil {
		return 0
	}
	o, ok := c.d.objects.Object(id)
	if !ok {
		return 0
	}
	return o.Version
}
func (src *selectionSource) dragActions() uint32 {
	if src == nil {
		return 0
	}
	if src.actionsSet {
		return src.actions
	}
	return dragCopy
}
func chooseDragAction(source, target, preferred uint32) uint32 {
	common := source & target
	if preferred != 0 && common&preferred != 0 {
		return preferred
	}
	for _, a := range []uint32{dragCopy, dragMove, dragAsk} {
		if common&a != 0 {
			return a
		}
	}
	return 0
}
func (d *dragState) sourceEvent(name string, body []byte, min uint32) error {
	if d.source == nil || d.source.client.selectionSources[d.source.id] != d.source || dataVersion(d.source.client, d.source.id) < min {
		return nil
	}
	if e := d.source.client.d.sendEvent(d.source.id, name, body, nil); e != nil {
		_ = d.source.client.d.Close()
		return e
	}
	return nil
}
func (d *dragState) targetEvent(id uint32, name string, body []byte) error {
	if d.target == nil || dataVersion(d.target, id) == 0 {
		return ErrInput
	}
	if e := d.target.d.sendEvent(id, name, body, nil); e != nil {
		_ = d.target.d.Close()
		return e
	}
	return nil
}
func (d *dragState) pruneTransfers(wait bool) {
	kept := d.transfers[:0]
	for _, t := range d.transfers {
		// A finish must never wait for the guest to write/read data while
		// holding the seat lock. The relay publishes its result before EOF.
		if wait && t.result.Load() == 0 {
			d.failed = true
			continue
		}
		if wait {
			<-t.done
		}
		select {
		case <-t.done:
			if t.result.Load() != 1 {
				d.failed = true
			}
		default:
			kept = append(kept, t)
		}
	}
	d.transfers = kept
}
func (s *surfaceSession) clearDragTarget(d *dragState, notify bool) {
	if d.target == nil {
		return
	}
	if d.offer != 0 {
		s.selection.cancelTransfers(func(t *selectionTransfer) bool { return t.drag == d && t.receiver == d.target && t.offer == d.offer })
		if _, ok := d.target.selectionOffers[d.offer]; ok {
			d.target.selectionOffers[d.offer] = selectionOffer{drag: true}
		}
	}
	if notify && !d.dropped && d.target.selectionDevices[d.device] {
		_ = d.targetEvent(d.device, "leave", nil)
	}
	d.target = nil
	d.hit = surfaceHit{}
	d.device = 0
	d.offer = 0
	d.enterSerial = 0
	d.mime = ""
	d.action = 0
	d.failed = false
	d.transfers = nil
}
func (d *dragState) releaseIcon() {
	if d.iconImage != nil {
		_ = d.iconImage.Release()
		d.iconImage = nil
	}
}

// Cancellation is synchronous: stale offers and transfers lose authority before
// a new drag or lease can begin. Errors sending cancellation close only that peer.
func (s *surfaceSession) endDrag(success, notifySource bool) {
	d := s.drag
	if d == nil {
		return
	}
	s.drag = nil
	if !d.dropped {
		p := &s.seat
		if d.press.touch {
			delete(p.contacts, d.press.contact)
		} else {
			delete(p.buttons, d.press.button)
		}
		p.positioned = false
		p.clearPress()
	}
	s.clearDragTarget(d, true)
	d.releaseIcon()
	if d.icon != nil {
		if e := d.origin.syncOutputs(); e != nil {
			_ = d.origin.d.Close()
		}
	}
	if notifySource {
		if success {
			_ = d.sourceEvent("dnd_finished", nil, 3)
		} else {
			_ = d.sourceEvent("cancelled", nil, 1)
		}
	}
}
func (s *surfaceSession) dragLive(d *dragState) bool {
	if d == nil || s.seat.epoch != d.epoch || s.seat.client != d.origin || s.seat.window != d.originWindow || s.seat.revision != d.originRevision || !s.clients[d.origin] || d.origin.surfaces[d.originSurface.id] != d.originSurface || !d.originSurface.outputVisible() || !d.origin.selectionDevices[d.originDevice] {
		return false
	}
	if d.source != nil && d.origin.selectionSources[d.source.id] != d.source {
		return false
	}
	_, _, e := s.pointerWindow(d.epoch, d.originWindow, d.originRevision)
	return e == nil
}
func (s *surfaceSession) reconcileDrag() {
	d := s.drag
	if d == nil {
		return
	}
	if !s.dragLive(d) {
		s.endDrag(false, true)
		return
	}
	if d.target != nil && !s.dragTargetLive(d) {
		s.endDrag(false, true)
		return
	}
	if d.dropped {
		return
	}
	// Stacking or input regions can change without changing the canvas
	// revision. A stationary pointer must not retain an offer to a surface
	// no longer under it. Do not generate duplicate motion on every commit.
	c, r, e := s.pointerWindow(d.epoch, d.targetWindow, d.targetRevision)
	if e != nil {
		s.endDrag(false, true)
		return
	}
	h, ok := c.hit(r, d.press.x, d.press.y)
	if !ok || (d.source == nil && c != d.origin) || len(c.selectionDevices) == 0 {
		h = surfaceHit{}
	}
	if h.surface != d.hit.surface || (h.surface != nil && c != d.target) {
		if e = s.dragMotion(d.epoch, d.targetWindow, d.targetRevision, d.press.x, d.press.y); e != nil {
			s.endDrag(false, true)
		}
	}
}
func (s *surfaceSession) dragTargetLive(d *dragState) bool {
	if d.target == nil || d.hit.surface == nil {
		return false
	}
	c, r, e := s.pointerWindow(d.epoch, d.targetWindow, d.targetRevision)
	return e == nil && c == d.target && c.selectionDevices[d.device] && c.surfaces[d.hit.surface.id] == d.hit.surface && d.hit.surface.outputVisible() && d.hit.surface.root() == r
}
func (c *CoreClient) startDrag(r *Request) error {
	s := c.session
	p := &s.seat
	v := r.Values
	origin := c.surfaces[v[1].Word]
	press := p.dragPress
	if p.shellGrab != nil || p.epoch == 0 || p.client != c || !c.selectionDevices[r.Object.ID] || origin == nil || origin != press.surface || !origin.outputVisible() || press.serial == 0 || press.serial != v[3].Word || press.serial != p.pressSerial || time.Since(press.at) > selectionTimeout || p.grab != nil || (s.drag != nil && !s.drag.dropped) {
		return nil
	}
	if press.touch {
		if p.contacts[press.contact] == nil || len(p.contacts) != 1 || len(p.buttons) != 0 {
			return nil
		}
	} else if !p.buttons[press.button] || len(p.buttons) != 1 || len(p.contacts) != 0 {
		return nil
	}
	var src *selectionSource
	if !v[0].Null {
		src = c.selectionSources[v[0].Word]
		if src == nil || src.used || len(src.mimes) == 0 {
			return requestError{1}
		}
	}
	var icon *surfaceResource
	if !v[2].Null {
		icon = c.surfaces[v[2].Word]
		if icon == nil || icon == origin || icon.shellID != 0 || (icon.roleAssigned && !icon.dragIconRole) || len(icon.stack) > 1 || len(icon.pendingStack) > 1 {
			return requestError{0}
		}
	}
	if s.drag != nil {
		s.endDrag(false, true)
	}
	if !press.touch {
		press.x, press.y = p.x, p.y
		if e := p.leave(); e != nil {
			return e
		}
	} else {
		if e := p.cancelTouches(); e != nil {
			return e
		}
	}
	p.clearPress()
	p.selectionSerial = 0
	if src != nil {
		src.used = true
	}
	if icon != nil {
		icon.roleAssigned = true
		icon.dragIconRole = true
	}
	d := &dragState{origin: c, originSurface: origin, originDevice: r.Object.ID, source: src, epoch: p.epoch, originWindow: p.window, originRevision: p.revision, press: press, icon: icon}
	s.drag = d
	if e := s.dragMotion(p.epoch, p.window, p.revision, press.x, press.y); e != nil {
		s.endDrag(false, true)
		return e
	}
	if e := c.renderDragIcon(); e != nil {
		s.endDrag(false, true)
		return e
	}
	return nil
}

// Only the controlling lease can route drag motion. Unlike regular pointer
// focus, a drag may cross a mapped window of the same session while the
// implicit grab stays with its origin. This does not grant normal input or
// clipboard focus to the target. No guest can provide this window identity.
func (s *surfaceSession) dragMotion(epoch, wid, rev uint64, x, y int32) error {
	d := s.drag
	if d == nil || d.dropped || epoch != d.epoch || !s.dragLive(d) {
		return ErrInput
	}
	c, r, e := s.pointerWindow(epoch, wid, rev)
	if e != nil {
		return e
	}
	previousWindow := d.targetWindow
	d.targetWindow, d.targetRevision = wid, rev
	h, ok := c.hit(r, x, y)
	if !ok || (d.source == nil && c != d.origin) {
		h = surfaceHit{}
	}
	var dev uint32
	if h.surface != nil {
		ids := make([]uint32, 0, len(c.selectionDevices))
		for id := range c.selectionDevices {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		if len(ids) > 0 {
			dev = ids[0]
		} else {
			h = surfaceHit{}
		}
	}
	if d.target != c || d.hit.surface != h.surface || d.device != dev {
		hadTarget := d.target != nil
		s.clearDragTarget(d, true)
		if hadTarget {
			if e = d.sourceEvent("target", wordsSelection(0), 1); e != nil {
				s.endDrag(false, true)
				return e
			}
			if e = d.sourceEvent("action", wordsSelection(0), 3); e != nil {
				s.endDrag(false, true)
				return e
			}
		}
		if h.surface != nil {
			d.target = c
			d.hit = h
			d.device = dev
			d.enterSerial = c.nextSerial()
			d.targetWindow = wid
			d.targetRevision = rev
			if d.source != nil {
				version := dataVersion(c, dev)
				id, err := c.d.objects.allocateServerObject("wl_data_offer", version)
				if err != nil {
					s.endDrag(false, true)
					return err
				}
				d.offer = id
				c.selectionOffers[id] = selectionOffer{source: d.source, device: dev, drag: true}
				if e = d.targetEvent(dev, "data_offer", wordsSelection(id)); e != nil {
					s.endDrag(false, true)
					return e
				}
				for _, m := range d.source.mimes {
					if e = d.targetEvent(id, "offer", appendString(nil, m)); e != nil {
						s.endDrag(false, true)
						return e
					}
				}
				if version >= 3 {
					if e = d.targetEvent(id, "source_actions", wordsSelection(d.source.dragActions())); e != nil {
						s.endDrag(false, true)
						return e
					}
				} else {
					d.action = chooseDragAction(d.source.dragActions(), dragCopy, dragCopy)
					if e = d.sourceEvent("action", wordsSelection(d.action), 3); e != nil {
						s.endDrag(false, true)
						return e
					}
				}
			}
			lx, ly, ok := h.local(x, y)
			if !ok {
				s.endDrag(false, true)
				return ErrInput
			}
			if e = d.targetEvent(dev, "enter", pointerWords(d.enterSerial, h.surface.id, uint32(lx), uint32(ly), d.offer)); e != nil {
				s.endDrag(false, true)
				return e
			}
		}
	} else if d.target != nil {
		d.hit = h
		d.targetWindow = wid
		d.targetRevision = rev
		lx, ly, ok := h.local(x, y)
		if !ok {
			return ErrInput
		}
		if e = d.targetEvent(dev, "motion", pointerWords(uint32(time.Since(c.started)/time.Millisecond), uint32(lx), uint32(ly))); e != nil {
			s.endDrag(false, true)
			return e
		}
	}
	d.press.x = x
	d.press.y = y
	if previousWindow != 0 && previousWindow != wid && d.iconImage != nil {
		if e = d.origin.renderDragIcon(); e != nil {
			s.endDrag(false, true)
			return e
		}
	}
	return nil
}
func (s *surfaceSession) dropDrag(epoch, wid, rev uint64) error {
	d := s.drag
	if d == nil || d.dropped || epoch != d.epoch || !s.dragLive(d) {
		return ErrInput
	}
	// A release over another window must follow an authorized motion there.
	if wid != d.targetWindow || rev != d.targetRevision {
		return ErrInput
	}
	if _, _, e := s.pointerWindow(epoch, wid, rev); e != nil {
		return e
	}
	p := &s.seat
	if d.press.touch {
		delete(p.contacts, d.press.contact)
	} else {
		delete(p.buttons, d.press.button)
	}
	p.positioned = false
	p.clearPress()
	if !s.dragTargetLive(d) || (d.source != nil && (d.action == 0 || (dataVersion(d.target, d.offer) >= 3 && d.mime == ""))) {
		s.endDrag(false, true)
		return nil
	}
	if e := d.targetEvent(d.device, "drop", nil); e != nil {
		s.endDrag(false, true)
		return e
	}
	d.dropped = true
	d.wasAsk = d.action == dragAsk
	d.releaseIcon()
	if d.icon != nil {
		if e := d.origin.syncOutputs(); e != nil {
			s.endDrag(false, true)
			return e
		}
	}
	if d.source == nil {
		s.endDrag(true, false)
		return nil
	}
	if e := d.sourceEvent("dnd_drop_performed", nil, 3); e != nil {
		s.endDrag(false, true)
		return e
	}
	return nil
}
func (c *CoreClient) dragOffer(r *Request, o selectionOffer) error {
	s := c.session
	d := s.drag
	id := r.Object.ID
	v := r.Values
	live := d != nil && d.target == c && d.offer == id && o.source != nil && d.source == o.source && s.dragLive(d) && s.dragTargetLive(d)
	switch r.Method {
	case "destroy":
		if live {
			if d.dropped && dataVersion(c, id) < 3 {
				d.pruneTransfers(true)
				s.endDrag(!d.failed, true)
			} else if d.dropped {
				s.endDrag(false, true)
			} else {
				s.clearDragTarget(d, false)
				if e := d.sourceEvent("target", wordsSelection(0), 1); e != nil {
					s.endDrag(false, true)
					return e
				}
				if e := d.sourceEvent("action", wordsSelection(0), 3); e != nil {
					s.endDrag(false, true)
					return e
				}
			}
		}
		delete(c.selectionOffers, id)
		return nil
	case "receive":
		f, e := r.TakeFD(v[1].FDIndex)
		if e != nil {
			return e
		}
		defer f.Close()
		if !live || !o.source.hasMIME(string(v[0].Bytes)) {
			return nil
		}
		d.pruneTransfers(false)
		return s.selection.receive(c, id, o.source, string(v[0].Bytes), f, d)
	case "accept":
		if !live || v[0].Word != d.enterSerial {
			return nil
		}
		if d.dropped && !d.wasAsk {
			return nil
		}
		var mime string
		body := wordsSelection(0)
		if !v[1].Null {
			mime = string(v[1].Bytes)
			if !o.source.hasMIME(mime) {
				mime = ""
			} else {
				body = appendString(nil, mime)
			}
		}
		d.mime = mime
		if e := d.sourceEvent("target", body, 1); e != nil {
			s.endDrag(false, true)
			if c == d.origin {
				return e
			}
		}
		return nil
	case "set_actions":
		mask, pref := v[0].Word, v[1].Word
		if mask & ^dragMask != 0 {
			return requestError{1}
		}
		if pref & ^dragMask != 0 || (pref != 0 && (pref&(pref-1) != 0 || pref&mask == 0)) {
			return requestError{2}
		}
		if !live {
			return nil
		}
		if d.dropped && (!d.wasAsk || pref == 0 || pref == dragAsk || pref&d.source.dragActions() == 0) {
			return requestError{2}
		}
		action := chooseDragAction(d.source.dragActions(), mask, pref)
		if d.action == action {
			return nil
		}
		d.action = action
		if d.dropped {
			return nil
		} // final ask action sent immediately before finish
		if e := d.targetEvent(id, "action", wordsSelection(action)); e != nil {
			s.endDrag(false, true)
			return e
		}
		if e := d.sourceEvent("action", wordsSelection(action), 3); e != nil {
			s.endDrag(false, true)
			if c == d.origin {
				return e
			}
		}
		return nil
	case "finish":
		if !live || !d.dropped || d.mime == "" || (d.action != dragCopy && d.action != dragMove) {
			return requestError{0}
		}
		d.pruneTransfers(true)
		if d.failed {
			s.endDrag(false, true)
			return nil
		}
		if d.wasAsk {
			if e := d.sourceEvent("action", wordsSelection(d.action), 3); e != nil {
				s.endDrag(false, true)
				return e
			}
		}
		s.endDrag(true, true)
		return nil
	}
	return ErrProtocol
}

// The drag icon uses the existing budgeted renderer; it never becomes a
// window or input target. Only cursor-compatible icons are exposed through
// the existing cursor contract; a full-size drag overlay is not in this wire version.
func (c *CoreClient) renderDragIcon() error {
	d := c.session.drag
	if d == nil || d.origin != c || d.dropped {
		return nil
	}
	d.releaseIcon()
	icon := d.icon
	if icon == nil || icon.source == nil || c.surfaces[icon.id] != icon {
		return nil
	}
	layer, e := layerForChild(icon, 0, 0)
	if e != nil {
		return e
	}
	w, h := layer.Destination.Width, layer.Destination.Height
	g := common.Geometry{RootWidth: w, RootHeight: h, Canvas: common.Rect{Width: w, Height: h}, Scale: c.session.output.scale, Revision: 1}
	pw, ph, _, e := g.PhysicalSize()
	if e != nil || pw > 128 || ph > 128 || d.iconX > 0 || d.iconY > 0 || d.iconX < -128 || d.iconY < -128 {
		return c.syncOutputs()
	}
	hx, hy := (-d.iconX*int64(g.Scale)+119)/120, (-d.iconY*int64(g.Scale)+119)/120
	if hx >= int64(pw) || hy >= int64(ph) {
		return c.syncOutputs()
	}
	pipe := c.session.pipeline
	pipe.mu.Lock()
	l, e := pipe.renderer.Compose(c.session.ctx, nga.Scene{WindowID: d.targetWindow, FrameID: icon.frame, Geometry: g, Layers: []nga.Layer{layer}}, nil)
	pipe.mu.Unlock()
	if e == common.ErrBudget {
		return c.syncOutputs()
	}
	if e != nil {
		return e
	}
	d.iconImage = l
	if e = c.presented(icon); e != nil {
		return e
	}
	return c.syncOutputs()
}
