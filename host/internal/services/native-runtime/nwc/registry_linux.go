//go:build linux

package nwc

import (
	"fmt"
	"strings"
)

type registryGlobal struct {
	id      uint32
	name    string
	version uint32
}

// One inventory is used for both advertisement and bind authorization. The
// additional live interfaces are enabled only by the verified managed bootstrap,
// never by the intentionally incomplete unit-test catalogs.
func (c *CoreClient) registryGlobals() []registryGlobal {
	g := []registryGlobal{{1, "wl_shm", 1}}
	if c.compositor {
		g = append(g, registryGlobal{2, "wl_compositor", 4})
	}
	if c.subcompositor {
		g = append(g, registryGlobal{3, "wl_subcompositor", 1})
	}
	if c.output {
		g = append(g, registryGlobal{4, "wl_output", 3})
	}
	for i, name := range []string{"wp_viewporter", "wp_fractional_scale_manager_v1"} {
		if c.d.objects.catalog.interfaces[name] != nil {
			g = append(g, registryGlobal{uint32(5 + i), name, 1})
		}
	}
	if c.session.managedProfile {
		for _, global := range managedGlobals {
			if p := c.d.objects.catalog.interfaces[global.name]; p != nil && p.Version >= global.version {
				g = append(g, global)
			}
		}
	}
	return g
}

var managedGlobals = []registryGlobal{{7, "xdg_wm_base", 3}, {8, "wl_seat", 5}, {9, "wl_data_device_manager", 3}, {10, "zxdg_decoration_manager_v1", 1}, {11, "wp_cursor_shape_manager_v1", 1}}

// Pinned upstream descriptors supply the wire signatures. Verify the supported
// opcode prefixes as well as the version of every live global and child, so
// an incomplete fixture cannot satisfy the production launch gate.
func checkManagedProfile(c *Catalog) error {
	if err := checkCoreProfile(c); err != nil {
		return err
	}
	for _, g := range []registryGlobal{{1, "wl_shm", 1}, {2, "wl_compositor", 4}, {3, "wl_subcompositor", 1}, {4, "wl_output", 3}, {5, "wp_viewporter", 1}, {6, "wp_fractional_scale_manager_v1", 1}} {
		if p := c.interfaces[g.name]; p == nil || p.Version < g.version {
			return fmt.Errorf("%w: managed global %s", ErrProtocol, g.name)
		}
	}
	for _, p := range []struct {
		name             string
		version          uint32
		requests, events string
	}{
		{"xdg_wm_base", 3, "destroy create_positioner get_xdg_surface pong", "ping"},
		{"xdg_positioner", 3, "destroy set_size set_anchor_rect set_anchor set_gravity set_constraint_adjustment set_offset set_reactive set_parent_size set_parent_configure", ""},
		{"xdg_surface", 3, "destroy get_toplevel get_popup set_window_geometry ack_configure", "configure"},
		{"xdg_toplevel", 3, "destroy set_parent set_title set_app_id show_window_menu move resize set_max_size set_min_size set_maximized unset_maximized set_fullscreen unset_fullscreen set_minimized", "configure close"},
		{"xdg_popup", 3, "destroy grab reposition", "configure popup_done repositioned"},
		{"wl_seat", 5, "get_pointer get_keyboard get_touch release", "capabilities name"},
		{"wl_pointer", 5, "set_cursor release", "enter leave motion button axis frame axis_source axis_stop axis_discrete"},
		{"wp_cursor_shape_manager_v1", 1, "destroy get_pointer get_tablet_tool_v2", ""},
		{"wp_cursor_shape_device_v1", 1, "destroy set_shape", ""},
		{"wl_keyboard", 5, "release", "keymap enter leave key modifiers repeat_info"},
		{"wl_touch", 5, "release", "down up motion frame cancel"},
		{"wl_data_device_manager", 3, "create_data_source get_data_device", ""},
		{"wl_data_source", 3, "offer destroy set_actions", "target send cancelled dnd_drop_performed dnd_finished action"},
		{"wl_data_device", 3, "start_drag set_selection release", "data_offer enter leave motion drop selection"},
		{"wl_data_offer", 3, "accept receive destroy finish set_actions", "offer source_actions action"},
		{"zxdg_decoration_manager_v1", 1, "destroy get_toplevel_decoration", ""},
		{"zxdg_toplevel_decoration_v1", 1, "destroy set_mode unset_mode", "configure"},
	} {
		spec := c.interfaces[p.name]
		if spec == nil || spec.Version < p.version {
			return fmt.Errorf("%w: managed interface %s", ErrProtocol, p.name)
		}
		for _, pair := range []struct {
			actual []MessageSpec
			names  string
		}{{spec.Requests, p.requests}, {spec.Events, p.events}} {
			want := strings.Fields(pair.names)
			n := 0
			for _, m := range pair.actual {
				if m.Since <= p.version {
					if n >= len(want) || m.Name != want[n] {
						return fmt.Errorf("%w: managed opcode %s", ErrProtocol, p.name)
					}
					n++
				}
			}
			if n != len(want) {
				return fmt.Errorf("%w: incomplete managed interface %s", ErrProtocol, p.name)
			}
		}
	}
	return nil
}

func (c *CoreClient) seatBound(id uint32) error {
	if c.session.keyboard == nil {
		return ErrInput
	}
	if err := c.d.sendEvent(id, "capabilities", appendWord(nil, 7), nil); err != nil {
		return err
	}
	obj, _ := c.d.objects.Object(id)
	if obj.Version >= 2 {
		return c.d.sendEvent(id, "name", appendString(nil, "nelvi-seat"), nil)
	}
	return nil
}
