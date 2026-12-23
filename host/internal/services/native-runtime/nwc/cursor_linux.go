//go:build linux

package nwc

import (
	"nelvi.host/internal/services/native-runtime/common"
	"nelvi.host/internal/services/native-runtime/nga"
)

// Cursor state belongs to the active pointer focus, not to an application
// window. The pixels are produced by the same budgeted renderer as windows.
type cursorState struct {
	surface        *surfaceResource
	hotX, hotY     int64 // logical coordinates; may be outside the buffer in Wayland
	pixelX, pixelY uint16
	image          *common.Lease
	hidden         bool
	shape          uint16
}

func (c *CoreClient) setCursorShape(r *Request) error {
	if len(r.Values) != 2 {
		return ErrProtocol
	}
	serial, shape := r.Values[0].Word, r.Values[1].Word
	// Cursor shape v1 values; v2-only values are not advertised.
	if shape < 1 || shape > 34 {
		return requestError{1}
	}
	pointer := c.cursorDevices[r.Object.ID]
	p := &c.session.seat
	if pointer == 0 || !c.pointers[pointer] || p.client != c || p.focus.surface == nil || p.epoch == 0 || p.enterSerials[pointer] == 0 || p.enterSerials[pointer] != serial {
		return nil
	}
	p.clearCursor()
	p.cursor.shape = uint16(shape)
	return c.syncOutputs()
}

func (p *inputSeat) clearCursor() {
	if p.cursor.image != nil {
		_ = p.cursor.image.Release()
	}
	p.cursor = cursorState{}
}
func (p *inputSeat) renderCursor() error {
	cur := &p.cursor
	if cur.image != nil {
		_ = cur.image.Release()
		cur.image = nil
	}
	s := cur.surface
	if p.client == nil || p.root == nil || p.root.role == nil || p.focus.surface == nil || s == nil || s.source == nil || p.client.surfaces[s.id] != s {
		return nil
	}
	layer, e := layerForChild(s, 0, 0)
	if e != nil {
		return e
	}
	w, h := layer.Destination.Width, layer.Destination.Height
	if cur.hotX < 0 || cur.hotY < 0 || cur.hotX >= int64(w) || cur.hotY >= int64(h) {
		return nil
	}
	frame, e := s.session.pipeline.Frame(p.root.windowID)
	if e != nil {
		return e
	}
	metadata, e := frame.Metadata()
	_ = frame.Release()
	if e != nil {
		return e
	}
	scale := metadata.Geometry.Scale
	g := common.Geometry{RootWidth: w, RootHeight: h, Canvas: common.Rect{Width: w, Height: h}, Scale: scale, Revision: 1}
	pw, ph, _, e := g.PhysicalSize()
	if e != nil || pw > 128 || ph > 128 {
		return nil
	}
	// Same ceil edge conversion as the graphics pipeline; an out-of-range
	// hotspot cannot be expressed by the NGS cursor contract.
	hx, hy := (cur.hotX*int64(scale)+119)/120, (cur.hotY*int64(scale)+119)/120
	if hx >= int64(pw) || hy >= int64(ph) {
		return nil
	}
	pipe := s.session.pipeline
	pipe.mu.Lock()
	defer pipe.mu.Unlock()
	if pipe.closed {
		return nga.ErrClosed
	}
	l, e := pipe.renderer.Compose(s.session.ctx, nga.Scene{WindowID: p.window, FrameID: s.frame, Geometry: g, Layers: []nga.Layer{layer}}, nil)
	if e == common.ErrBudget {
		return nil
	}
	if e != nil {
		return e
	}
	cur.image = l
	cur.pixelX, cur.pixelY = uint16(hx), uint16(hy)
	return nil
}
func (c *CoreClient) setCursor(r *Request) error {
	p := &c.session.seat
	if p.client != c || p.focus.surface == nil || p.epoch == 0 || p.enterSerials[r.Object.ID] == 0 || p.enterSerials[r.Object.ID] != r.Values[0].Word {
		return nil
	}
	if r.Values[1].Null {
		p.clearCursor()
		p.cursor.hidden = true
		return c.syncOutputs()
	}
	s := c.surfaces[r.Values[1].Word]
	if s == nil {
		return ErrSurface
	}
	if s.shellID != 0 || (s.roleAssigned && !s.cursorRole) || len(s.stack) > 1 || len(s.pendingStack) > 1 {
		return requestError{0}
	}
	s.roleAssigned, s.cursorRole = true, true
	p.clearCursor()
	p.cursor.surface = s
	p.cursor.hotX, p.cursor.hotY = int64(int32(r.Values[2].Word)), int64(int32(r.Values[3].Word))
	if e := p.renderCursor(); e != nil {
		return e
	}
	if p.cursor.image != nil {
		if e := c.presented(s); e != nil {
			return e
		}
	}
	return c.syncOutputs()
}

// Caller owns returned lease. Distinguish an explicit hide from the default
// client pointer. No Wayland object identity crosses the stream boundary.
func (s *surfaceSession) cursorFrame(epoch, wid, rev uint64) (*common.Lease, uint16, uint16, bool, uint16, error) {
	s.events.Lock()
	defer s.events.Unlock()
	c, r, e := s.pointerWindow(epoch, wid, rev)
	if e != nil {
		return nil, 0, 0, false, 0, e
	}
	if d := s.drag; d != nil && !d.dropped {
		if !s.dragLive(d) || d.targetWindow != wid || d.targetRevision != rev {
			return nil, 0, 0, false, 0, ErrInput
		}
		if d.iconImage == nil {
			return nil, 0, 0, false, 0, nil
		}
		l, e := d.iconImage.Acquire()
		m, e := l.Metadata()
		if e != nil {
			_ = l.Release()
			return nil, 0, 0, false, 0, e
		}
		scale := int64(m.Geometry.Scale)
		return l, uint16((-d.iconX*scale + 119) / 120), uint16((-d.iconY*scale + 119) / 120), false, 0, e
	}
	p := &s.seat
	if p.client != c || p.root != r || p.revision != rev {
		return nil, 0, 0, false, 0, ErrInput
	}
	if p.cursor.image == nil {
		return nil, 0, 0, p.focus.surface != nil && (p.cursor.hidden || p.cursor.surface != nil && p.cursor.surface.source == nil), p.cursor.shape, nil
	}
	l, e := p.cursor.image.Acquire()
	return l, p.cursor.pixelX, p.cursor.pixelY, false, 0, e
}
