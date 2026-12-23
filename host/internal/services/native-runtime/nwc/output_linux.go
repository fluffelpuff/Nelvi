//go:build linux

package nwc

import (
	"sort"

	"nelvi.host/internal/services/native-runtime/common"
)

// A virtual output belongs to the session, not a particular Wayland client.
// v1 starts at 1x; no physical monitor or host output is exposed.
type virtualOutput struct{ width, height, scale uint32 }

func defaultOutput() virtualOutput {
	return virtualOutput{common.DefaultOutputWidth, common.DefaultOutputHeight, common.ScaleUnit}
}
func (o virtualOutput) logicalSize(scale uint32) (int64, int64) {
	if scale == 0 {
		return 0, 0
	}
	return int64(o.width) * common.ScaleUnit / int64(scale), int64(o.height) * common.ScaleUnit / int64(scale)
}

// Output v3 is enabled only with the full supported ABI. An older or empty
// dependency catalog (e.g. a synthetic shell fixture) cannot advertise it.
func checkOutputProfile(c *Catalog) error {
	p := c.interfaces["wl_output"]
	if p == nil || p.Version < 3 {
		return nil
	}
	type signature struct {
		name       string
		since      uint32
		destructor bool
		kinds      []ArgKind
	}
	match := func(actual []MessageSpec, want []signature) bool {
		n := 0
		for _, m := range actual {
			if m.Since > 3 {
				continue
			}
			if n >= len(want) {
				return false
			}
			s := want[n]
			n++
			if m.Name != s.name || m.Since != s.since || m.Destructor != s.destructor || len(m.Args) != len(s.kinds) {
				return false
			}
			for i, a := range m.Args {
				if a.Kind != s.kinds[i] || a.Interface != "" || a.Nullable {
					return false
				}
			}
		}
		return n == len(want)
	}
	if !match(p.Requests, []signature{{"release", 3, true, nil}}) || !match(p.Events, []signature{
		{"geometry", 1, false, []ArgKind{IntArg, IntArg, IntArg, IntArg, IntArg, StringArg, StringArg, IntArg}},
		{"mode", 1, false, []ArgKind{UintArg, IntArg, IntArg, IntArg}},
		{"done", 2, false, nil}, {"scale", 2, false, []ArgKind{IntArg}},
	}) {
		return ErrProtocol
	}
	return nil
}
func (c *CoreClient) outputBound(id uint32) error {
	obj, ok := c.d.objects.Object(id)
	if !ok {
		return ErrProtocol
	}
	o := c.session.output
	// Physical size is unknown for the headless output; subpixel unknown.
	b := make([]byte, 20)
	b = appendString(b, "Nelvi")
	b = appendString(b, "Virtual output")
	b = appendWord(b, 0)
	if e := c.d.sendEvent(id, "geometry", b, nil); e != nil {
		return e
	}
	b = appendWord(nil, 3)
	b = appendWord(b, o.width)
	b = appendWord(b, o.height)
	b = appendWord(b, 60000)
	if e := c.d.sendEvent(id, "mode", b, nil); e != nil {
		return e
	}
	if obj.Version >= 2 {
		if e := c.d.sendEvent(id, "scale", appendWord(nil, (o.scale+common.ScaleUnit-1)/common.ScaleUnit), nil); e != nil {
			return e
		}
		if e := c.d.sendEvent(id, "done", nil, nil); e != nil {
			return e
		}
	}
	c.outputs[id] = true
	return nil
}
func (s *surfaceResource) outputVisible() bool {
	if s.dragIconRole {
		d := s.session.drag
		return d != nil && !d.dropped && d.icon == s && d.iconImage != nil
	}
	if s.cursorRole {
		return s.session.seat.cursor.surface == s && s.session.seat.cursor.image != nil
	}
	for s != nil {
		if s.popup != nil {
			if !s.popupMapped() {
				return false
			}
			s = s.popup.parent
			continue
		}
		if s.sub != nil {
			if s.source == nil || s.sub.parent == nil {
				return false
			}
			parent := s.sub.parent
			found := false
			for _, p := range parent.stack {
				if p.child == s {
					found = true
					break
				}
			}
			if !found {
				return false
			}
			s = parent
			continue
		}
		return s.role != nil && s.windowID != 0 && !s.shellState.minimized
	}
	return false
}

// Runs in the serialized client dispatch loop. Per-binding memberships avoid
// duplicate enter/leave events and handle late output binds and output release.
func (c *CoreClient) syncOutputs() error {
	if len(c.outputs) == 0 {
		return nil
	}
	ids := make([]uint32, 0, len(c.surfaces))
	for id := range c.surfaces {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	outputs := make([]uint32, 0, len(c.outputs))
	for id := range c.outputs {
		outputs = append(outputs, id)
	}
	sort.Slice(outputs, func(i, j int) bool { return outputs[i] < outputs[j] })
	for _, id := range ids {
		s := c.surfaces[id]
		visible := s.outputVisible()
		for _, out := range outputs {
			entered := s.outputs[out]
			if entered == visible {
				continue
			}
			name := "leave"
			if visible {
				name = "enter"
			}
			if e := c.d.sendEvent(id, name, appendWord(nil, out), nil); e != nil {
				return e
			}
			if visible {
				if s.outputs == nil {
					s.outputs = map[uint32]bool{}
				}
				s.outputs[out] = true
			} else {
				delete(s.outputs, out)
			}
		}
	}
	return nil
}

// setClientOutput is an authenticated attachment command, not a Wayland
// client's request. Logical dimensions are authoritative; client DPR is a
// hint, not permission to allocate a larger framebuffer. Render at 1x until
// a separately negotiated adaptive scale is available.
func (s *surfaceSession) setClientOutput(epoch uint64, width, height, dpr uint32) error {
	s.events.Lock()
	defer s.events.Unlock()
	if epoch == 0 || epoch != s.seat.epoch || !common.ValidPhysicalSize(int(width), int(height)) || dpr < common.ScaleUnit || dpr > common.MaxScale {
		return ErrInput
	}
	s.clientDPR = dpr
	if s.output.width == width && s.output.height == height {
		return nil
	}
	// Leave headroom for source, old composition, new composition and ACK-held
	// base. Never allocate or change application geometry solely on a client hint.
	bytes := uint64(width) * uint64(height) * common.BytesPerPixel
	if bytes*5 > common.GraphicsBudget {
		return ErrInput
	}
	s.output = virtualOutput{width, height, common.ScaleUnit}
	for c := range s.clients {
		for id := range c.outputs {
			obj, ok := c.d.objects.Object(id)
			if !ok {
				continue
			}
			b := appendWord(nil, 3)
			b = appendWord(b, width)
			b = appendWord(b, height)
			b = appendWord(b, 60000)
			if e := c.d.sendEvent(id, "mode", b, nil); e != nil {
				_ = c.d.wire.conn.Close()
				break
			}
			if obj.Version >= 2 {
				if e := c.d.sendEvent(id, "done", nil, nil); e != nil {
					_ = c.d.wire.conn.Close()
					break
				}
			}
		}
		for _, r := range c.tops {
			if r.role == nil || (!r.shellState.requested.fullscreen && !r.shellState.requested.maximized) {
				continue
			}
			if e := c.configureShellChange(r); e != nil {
				break
			}
		}
	}
	return nil
}
