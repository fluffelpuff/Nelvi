//go:build linux

package nwc

import (
	"reflect"
	"sort"
)

// Validate the full extension ABI in the supplied generated catalog.
func viewportSpecs() []InterfaceSpec {
	m := func(name string, d bool, args ...Argument) MessageSpec {
		return MessageSpec{Name: name, Since: 1, Destructor: d, Args: args}
	}
	a := func(k ArgKind, i string) Argument { return Argument{Kind: k, Interface: i} }
	fixed := a(FixedArg, "")
	integer := a(IntArg, "")
	return []InterfaceSpec{
		{Name: "wp_viewporter", Version: 1, Requests: []MessageSpec{m("destroy", true), m("get_viewport", false, a(NewIDArg, "wp_viewport"), a(ObjectArg, "wl_surface"))}},
		{Name: "wp_viewport", Version: 1, Requests: []MessageSpec{m("destroy", true), m("set_source", false, fixed, fixed, fixed, fixed), m("set_destination", false, integer, integer)}},
		{Name: "wp_fractional_scale_manager_v1", Version: 1, Requests: []MessageSpec{m("destroy", true), m("get_fractional_scale", false, a(NewIDArg, "wp_fractional_scale_v1"), a(ObjectArg, "wl_surface"))}},
		{Name: "wp_fractional_scale_v1", Version: 1, Requests: []MessageSpec{m("destroy", true)}, Events: []MessageSpec{m("preferred_scale", false, a(UintArg, ""))}},
	}
}
func checkViewportProfile(c *Catalog) error {
	specs := viewportSpecs()
	for i := 0; i < len(specs); i += 2 {
		manager, child := c.interfaces[specs[i].Name], c.interfaces[specs[i+1].Name]
		if manager == nil && child == nil {
			continue
		}
		for _, want := range specs[i : i+2] {
			got := c.interfaces[want.Name]
			if got == nil || got.Version != 1 {
				return ErrProtocol
			}
			for _, pair := range [][2][]MessageSpec{{got.Requests, want.Requests}, {got.Events, want.Events}} {
				if len(pair[0]) != len(pair[1]) {
					return ErrProtocol
				}
				for j, m := range pair[0] {
					n := pair[1][j]
					if m.Name != n.Name || m.Since != n.Since || m.Destructor != n.Destructor || len(m.Args) != len(n.Args) {
						return ErrProtocol
					}
					if len(m.Args) > 0 && !reflect.DeepEqual(m.Args, n.Args) {
						return ErrProtocol
					}
				}
			}
		}
	}
	return nil
}
func (c *CoreClient) viewportHandle(r *Request) error {
	id, v := r.Object.ID, r.Values
	switch r.Object.Interface + "." + r.Method {
	case "wp_viewporter.destroy", "wp_fractional_scale_manager_v1.destroy":
		return nil
	case "wp_viewporter.get_viewport", "wp_fractional_scale_manager_v1.get_fractional_scale":
		s := c.surfaces[v[1].Word]
		if s == nil {
			return ErrProtocol
		}
		if r.Object.Interface == "wp_viewporter" {
			if s.viewportID != 0 {
				return requestError{0}
			}
			next, e := constructor(r, "wp_viewport")
			if e != nil {
				return e
			}
			s.viewportID = next
			c.viewports[next] = s
		} else {
			if s.fractionalID != 0 {
				return requestError{0}
			}
			next, e := constructor(r, "wp_fractional_scale_v1")
			if e != nil {
				return e
			}
			s.fractionalID = next
			c.fractionals[next] = s
		}
		return nil
	case "wp_viewport.destroy":
		if s := c.viewports[id]; s != nil {
			s.viewportID = 0
			s.pending.viewport = viewportState{}
		}
		delete(c.viewports, id)
		return nil
	case "wp_fractional_scale_v1.destroy":
		if s := c.fractionals[id]; s != nil {
			s.fractionalID = 0
			s.fractionalScaleSent = 0
		}
		delete(c.fractionals, id)
		return nil
	case "wp_viewport.set_source":
		s := c.viewports[id]
		if s == nil {
			return requestError{3}
		}
		x, y, w, h := int32(v[0].Word), int32(v[1].Word), int32(v[2].Word), int32(v[3].Word)
		if x == -256 && y == -256 && w == -256 && h == -256 {
			s.pending.viewport.sourceSet = false
			return nil
		}
		if x < 0 || y < 0 || w <= 0 || h <= 0 {
			return requestError{0}
		}
		p := &s.pending.viewport
		p.sourceSet = true
		p.x, p.y, p.w, p.h = x, y, w, h
		return nil
	case "wp_viewport.set_destination":
		s := c.viewports[id]
		if s == nil {
			return requestError{3}
		}
		w, h := int32(v[0].Word), int32(v[1].Word)
		if w == -1 && h == -1 {
			s.pending.viewport.destinationSet = false
			return nil
		}
		if w <= 0 || h <= 0 {
			return requestError{0}
		}
		p := &s.pending.viewport
		p.destinationSet = true
		p.width, p.height = uint32(w), uint32(h)
		return nil
	}
	return ErrProtocol
}

// Fractional preference follows the owning toplevel, including its popup
// and subsurface tree. It is advisory; the actual published pixel geometry
// remains tied to the acknowledged configure and successful commit.
func (c *CoreClient) syncFractionalScales() error {
	ids := make([]uint32, 0, len(c.fractionals))
	for id := range c.fractionals {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		s := c.fractionals[id]
		if s == nil {
			continue
		}
		scale := c.session.output.scale
		root := s.root()
		if root.role != nil && root.shellState.requested.scale != 0 {
			scale = root.shellState.requested.scale
		}
		if s.fractionalScaleSent == scale {
			continue
		}
		if e := c.d.sendEvent(id, "preferred_scale", appendWord(nil, scale), nil); e != nil {
			return e
		}
		s.fractionalScaleSent = scale
	}
	return nil
}
