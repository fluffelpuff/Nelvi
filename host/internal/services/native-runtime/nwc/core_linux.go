//go:build linux

package nwc

import (
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
)

// requestError carries the error code of the request object's interface.
// Diagnostics are deliberately static; guest strings never enter errors.
type requestError struct{ code uint32 }

func (e requestError) Error() string { return "native graphics: Wayland request rejected" }

type objectRequestError struct{ object, code uint32 }

func (e objectRequestError) Error() string { return "native graphics: Wayland object request rejected" }

func appendWord(b []byte, v uint32) []byte { return binary.NativeEndian.AppendUint32(b, v) }
func appendString(b []byte, s string) []byte {
	n := len(s) + 1
	b = appendWord(b, uint32(n))
	b = append(b, s...)
	return append(b, make([]byte, ((n+3)&^3)-len(s))...)
}

// Events are looked up in the same immutable binding catalog as requests.
// Only live, version-eligible targets and exact wire signatures are accepted.
func (d *Dispatcher) sendEvent(id uint32, name string, body []byte, files []*os.File) error {
	obj, ok := d.objects.Object(id)
	if !ok {
		return ErrProtocol
	}
	for i, ev := range d.objects.catalog.interfaces[obj.Interface].Events {
		if ev.Name != name {
			continue
		}
		if ev.Since > obj.Version {
			return ErrProtocol
		}
		_, n, err := DecodeArguments(body, ev.Args)
		if err != nil || n != len(files) {
			return ErrProtocol
		}
		return d.wire.Send(Message{Object: id, Opcode: uint16(i), Body: body}, files)
	}
	return ErrProtocol
}
func (d *Dispatcher) protocolError(id, code uint32, detail string) error {
	return d.sendEvent(1, "error", appendString(appendWord(appendWord(nil, id), code), detail), nil)
}

// CoreClient implements display, registry, SHM and the core surface protocol
// on a real validated Unix connection. It is not the complete NWC profile.
// Managed shell and seat advertisement requires the validated managed profile.
// Test catalogs must never be shipped as upstream bindings.
type CoreClient struct {
	d                      *Dispatcher
	pools                  map[uint32]*SHMPool
	buffers                map[uint32]*PoolBuffer
	session                *surfaceSession
	ownedSession           bool
	started                time.Time
	surfaces               map[uint32]*surfaceResource
	regions                map[uint32]surfaceRegion
	shells, tops           map[uint32]*surfaceResource
	compositor             bool
	subcompositor          bool
	output                 bool
	outputs                map[uint32]bool
	subs                   map[uint32]*subsurfaceResource
	positioners            map[uint32]popupPositioner
	popups                 map[uint32]*popupResource
	pointers               map[uint32]bool
	cursorDevices          map[uint32]uint32
	touches                map[uint32]bool
	keyboards              map[uint32]bool
	selectionSources       map[uint32]*selectionSource
	selectionDevices       map[uint32]bool
	selectionOffers        map[uint32]selectionOffer
	viewports, fractionals map[uint32]*surfaceResource
	decorations            map[uint32]*surfaceResource
}

// Ensure this handler's supported profile matches the catalog before serving.
// This also rejects truncated catalogs which omit supported requests/events.
func checkCoreProfile(c *Catalog) error {
	if c == nil {
		return ErrProtocol
	}
	if err := checkViewportProfile(c); err != nil {
		return err
	}
	if err := checkOutputProfile(c); err != nil {
		return err
	}
	type contract struct {
		name             string
		version          uint32
		requests, events []string
	}
	signatures := map[string]string{
		"wl_display.sync": "new_id:wl_callback", "wl_display.get_registry": "new_id:wl_registry",
		"wl_display.error": "object,uint,string", "wl_display.delete_id": "uint",
		"wl_registry.bind": "uint,new_id", "wl_registry.global": "uint,string,uint", "wl_registry.global_remove": "uint",
		"wl_callback.done": "!uint", "wl_shm.create_pool": "new_id:wl_shm_pool,fd,int", "wl_shm.format": "uint",
		"wl_shm_pool.create_buffer": "new_id:wl_buffer,int,int,int,int,uint", "wl_shm_pool.destroy": "!", "wl_shm_pool.resize": "int",
		"wl_buffer.destroy": "!", "wl_buffer.release": "",
		"wl_compositor.create_surface": "new_id:wl_surface", "wl_compositor.create_region": "new_id:wl_region",
		"wl_surface.destroy": "!", "wl_surface.attach": "object:wl_buffer?,int,int", "wl_surface.damage": "int,int,int,int", "wl_surface.frame": "new_id:wl_callback", "wl_surface.set_opaque_region": "object:wl_region?", "wl_surface.set_input_region": "object:wl_region?", "wl_surface.commit": "", "wl_surface.set_buffer_transform": "int", "wl_surface.set_buffer_scale": "int", "wl_surface.damage_buffer": "int,int,int,int", "wl_surface.enter": "object:wl_output", "wl_surface.leave": "object:wl_output",
		"wl_subcompositor.destroy": "!", "wl_subcompositor.get_subsurface": "new_id:wl_subsurface,object:wl_surface,object:wl_surface",
		"wl_subsurface.destroy": "!", "wl_subsurface.set_position": "int,int", "wl_subsurface.place_above": "object:wl_surface", "wl_subsurface.place_below": "object:wl_surface", "wl_subsurface.set_sync": "", "wl_subsurface.set_desync": "",
		"wl_region.destroy": "!", "wl_region.add": "int,int,int,int", "wl_region.subtract": "int,int,int,int",
	}
	profiles := []contract{
		{"wl_display", 1, []string{"sync", "get_registry"}, []string{"error", "delete_id"}},
		{"wl_registry", 1, []string{"bind"}, []string{"global", "global_remove"}},
		{"wl_callback", 1, nil, []string{"done"}},
		{"wl_shm", 1, []string{"create_pool"}, []string{"format"}},
		{"wl_shm_pool", 1, []string{"create_buffer", "destroy", "resize"}, nil},
		{"wl_buffer", 1, []string{"destroy"}, []string{"release"}},
	}
	if c.interfaces["wl_compositor"] != nil {
		profiles = append(profiles, contract{"wl_compositor", 4, []string{"create_surface", "create_region"}, nil}, contract{"wl_surface", 4, []string{"destroy", "attach", "damage", "frame", "set_opaque_region", "set_input_region", "commit", "set_buffer_transform", "set_buffer_scale", "damage_buffer"}, []string{"enter", "leave"}}, contract{"wl_region", 1, []string{"destroy", "add", "subtract"}, nil})
	}
	if c.interfaces["wl_subcompositor"] != nil {
		if c.interfaces["wl_compositor"] == nil {
			return ErrProtocol
		}
		profiles = append(profiles, contract{"wl_subcompositor", 1, []string{"destroy", "get_subsurface"}, nil}, contract{"wl_subsurface", 1, []string{"destroy", "set_position", "place_above", "place_below", "set_sync", "set_desync"}, nil})
	}
	for _, p := range profiles {
		s := c.interfaces[p.name]
		if s == nil || s.Version < p.version {
			return fmt.Errorf("%w: missing core interface %s", ErrProtocol, p.name)
		}
		for _, set := range []struct {
			actual []MessageSpec
			names  []string
		}{{s.Requests, p.requests}, {s.Events, p.events}} {
			n := 0
			for _, m := range set.actual {
				if m.Since <= p.version {
					if n >= len(set.names) || m.Name != set.names[n] {
						return ErrProtocol
					}
					since := uint32(1)
					if p.name == "wl_surface" {
						switch m.Name {
						case "set_buffer_transform":
							since = 2
						case "set_buffer_scale":
							since = 3
						case "damage_buffer":
							since = 4
						}
					}
					if m.Since != since {
						return ErrProtocol
					}
					parts := make([]string, 0, len(m.Args))
					for _, a := range m.Args {
						part := string(a.Kind)
						if a.Interface != "" {
							part += ":" + a.Interface
						}
						if a.Nullable {
							part += "?"
						}
						parts = append(parts, part)
					}
					sig := strings.Join(parts, ",")
					if m.Destructor {
						sig = "!" + sig
					}
					if sig != signatures[p.name+"."+m.Name] {
						return ErrProtocol
					}
					n++
				}
			}
			if n != len(set.names) {
				return ErrProtocol
			}
		}
	}
	return nil
}
func NewCoreClient(conn *net.UnixConn, c *Catalog) (*CoreClient, error) {
	s, e := newSurfaceSession()
	if e != nil {
		return nil, e
	}
	client, e := newCoreClient(conn, c, s)
	if e != nil {
		_ = s.close()
		return nil, e
	}
	client.ownedSession = true
	return client, nil
}
func newCoreClient(conn *net.UnixConn, c *Catalog, s *surfaceSession) (*CoreClient, error) {
	if err := checkCoreProfile(c); err != nil {
		return nil, err
	}
	w, err := NewWire(conn)
	if err != nil {
		return nil, err
	}
	d, err := NewDispatcher(w, c)
	if err != nil {
		return nil, err
	}
	d.managedDiagnostics = s.managedProfile
	client := &CoreClient{d: d, keyboards: map[uint32]bool{}, pointers: map[uint32]bool{}, touches: map[uint32]bool{}, pools: map[uint32]*SHMPool{}, buffers: map[uint32]*PoolBuffer{}, session: s, started: time.Now(), surfaces: map[uint32]*surfaceResource{}, regions: map[uint32]surfaceRegion{}, shells: map[uint32]*surfaceResource{}, tops: map[uint32]*surfaceResource{}, compositor: c.interfaces["wl_compositor"] != nil, subcompositor: c.interfaces["wl_subcompositor"] != nil, subs: map[uint32]*subsurfaceResource{}, positioners: map[uint32]popupPositioner{}, popups: map[uint32]*popupResource{}, output: c.interfaces["wl_output"] != nil && c.interfaces["wl_output"].Version >= 3, outputs: map[uint32]bool{}}
	s.events.Lock()
	client.viewports = make(map[uint32]*surfaceResource)
	client.decorations = make(map[uint32]*surfaceResource)
	client.fractionals = make(map[uint32]*surfaceResource)
	client.selectionSources = make(map[uint32]*selectionSource)
	client.selectionDevices = make(map[uint32]bool)
	client.selectionOffers = make(map[uint32]selectionOffer)
	s.clients[client] = true
	s.events.Unlock()
	return client, nil
}

// Close runs after the serialized request loop exits, including on malformed
// requests. Pool resources may outlive their pool object but never the client.
func (c *CoreClient) Close() error {
	c.session.events.Lock()
	defer c.session.events.Unlock()
	if d := c.session.drag; d != nil && (d.origin == c || d.target == c) {
		c.session.endDrag(false, d.origin != c)
	}
	c.session.selection.disconnect(c)
	c.session.seat.dropClient(c)
	delete(c.session.clients, c)
	for id, s := range c.surfaces {
		s.close()
		delete(c.surfaces, id)
	}
	if c.ownedSession {
		_ = c.session.close()
	}
	for id, b := range c.buffers {
		b.Destroy()
		delete(c.buffers, id)
	}
	for id, p := range c.pools {
		p.Destroy()
		delete(c.pools, id)
	}
	return c.d.Close()
}
func (c *CoreClient) DispatchOne() error {
	return c.d.dispatchOne(c.handle, func(r *Request) error {
		if e := c.after(r); e != nil {
			return e
		}
		switch r.Object.Interface {
		case "wl_surface", "wl_subcompositor", "wl_subsurface", "xdg_surface", "xdg_toplevel", "xdg_popup", "wl_registry":
			if c.session.seat.client == c {
				if e := c.session.seat.reconcile(c.session); e != nil {
					return e
				}
			}
			c.session.reconcileDrag()
			if e := c.syncFractionalScales(); e != nil {
				return e
			}
			return c.syncOutputs()
		}
		return nil
	}, true, func() func() { c.session.events.Lock(); return c.session.events.Unlock })
}
func constructor(r *Request, iface string) (uint32, error) {
	if len(r.Constructors) != 1 || r.Constructors[0].Interface != iface {
		return 0, ErrProtocol
	}
	return r.Constructors[0].ID, nil
}
func (c *CoreClient) handle(r *Request) error {
	v := r.Values
	id := r.Object.ID
	switch r.Object.Interface + "." + r.Method {
	case "wl_display.sync":
		_, e := constructor(r, "wl_callback")
		return e
	case "wl_display.get_registry":
		_, e := constructor(r, "wl_registry")
		return e
	case "wl_registry.bind":
		if len(v) != 3 {
			return ErrProtocol
		}
		for _, g := range c.registryGlobals() {
			if v[0].Word == g.id && string(v[1].Bytes) == g.name && v[1].Word >= 1 && v[1].Word <= g.version {
				_, e := constructor(r, g.name)
				return e
			}
		}
		return requestError{0}
	case "wl_output.release":
		if !c.outputs[id] {
			return ErrProtocol
		}
		delete(c.outputs, id)
		for _, s := range c.surfaces {
			delete(s.outputs, id)
		}
		return nil
	case "wl_shm.create_pool":
		if len(v) != 3 {
			return ErrProtocol
		}
		next, e := constructor(r, "wl_shm_pool")
		if e != nil {
			return e
		}
		f, e := r.TakeFD(v[1].FDIndex)
		if e != nil {
			return e
		}
		p, e := NewSHMPool(f, int32(v[2].Word))
		if e != nil {
			return requestError{2}
		}
		c.pools[next] = p
		return nil
	case "wl_shm_pool.create_buffer":
		if len(v) != 6 || c.pools[id] == nil {
			return ErrProtocol
		}
		next, e := constructor(r, "wl_buffer")
		if e != nil {
			return e
		}
		format := SHMFormat(v[5].Word)
		if format != ARGB8888 && format != XRGB8888 {
			return requestError{0}
		}
		b, e := c.pools[id].CreateBuffer(next, int32(v[1].Word), int32(v[2].Word), int32(v[3].Word), int32(v[4].Word), format)
		if e != nil {
			return requestError{1}
		}
		c.buffers[next] = b
		return nil
	case "wl_shm_pool.resize":
		if len(v) != 1 || c.pools[id] == nil {
			return ErrProtocol
		}
		if e := c.pools[id].Resize(int32(v[0].Word)); e != nil {
			return requestError{2}
		}
		return nil
	case "wl_shm_pool.destroy":
		if c.pools[id] == nil || !r.Destructor {
			return ErrProtocol
		}
		c.pools[id].Destroy()
		delete(c.pools, id)
		return nil
	case "wl_buffer.destroy":
		if c.buffers[id] == nil || !r.Destructor {
			return ErrProtocol
		}
		c.buffers[id].Destroy()
		delete(c.buffers, id)
		return nil
	default:
		switch r.Object.Interface {
		case "wp_viewporter", "wp_viewport", "wp_fractional_scale_manager_v1", "wp_fractional_scale_v1":
			return c.viewportHandle(r)
		case "wl_data_device_manager", "wl_data_source", "wl_data_device", "wl_data_offer":
			return c.selectionHandle(r)
		case "wl_seat", "wl_pointer", "wl_touch", "wl_keyboard", "wp_cursor_shape_manager_v1", "wp_cursor_shape_device_v1":
			return c.pointerHandle(r)
		case "wl_compositor", "wl_surface", "wl_region":
			err := c.surfaceHandle(r)
			if ve, ok := err.(viewportCommitError); ok {
				if s := c.surfaces[id]; s != nil && s.viewportID != 0 {
					return objectRequestError{s.viewportID, uint32(ve)}
				}
			}
			return err
		case "wl_subcompositor", "wl_subsurface":
			return c.subHandle(r)
		case "zxdg_decoration_manager_v1", "zxdg_toplevel_decoration_v1":
			return c.decorationHandle(r)
		case "xdg_positioner":
			return c.positionerHandle(r)
		case "xdg_popup":
			return c.popupHandle(r)
		case "xdg_wm_base", "xdg_surface", "xdg_toplevel":
			return c.shellHandle(r)
		}
		return requestError{1}
	}
}
func (c *CoreClient) after(r *Request) error {
	// Constructors now exist in the object table before emitting events.
	switch r.Object.Interface + "." + r.Method {
	case "zxdg_decoration_manager_v1.get_toplevel_decoration":
		return c.configureShellChange(c.decorations[r.Constructors[0].ID])
	case "wp_fractional_scale_manager_v1.get_fractional_scale":
		return c.syncFractionalScales()
	case "wl_data_device_manager.get_data_device":
		return c.session.selection.publishDevice(c, r.Constructors[0].ID)
	case "wl_seat.get_keyboard":
		return c.keyboardBound(r.Constructors[0].ID)
	case "wl_seat.get_pointer":
		return c.pointerBound(r.Constructors[0].ID)
	case "wl_seat.get_touch":
		c.touches[r.Constructors[0].ID] = true
		return nil
	case "wl_display.sync":
		id := r.Constructors[0].ID
		if err := c.d.sendEvent(id, "done", appendWord(nil, c.nextSerial()), nil); err != nil {
			return err
		}
		return c.d.DeleteClientObject(id)
	case "wl_display.get_registry":
		id := r.Constructors[0].ID
		for _, g := range c.registryGlobals() {
			if e := c.d.sendEvent(id, "global", appendWord(appendString(appendWord(nil, g.id), g.name), g.version), nil); e != nil {
				return e
			}
		}
	case "wl_registry.bind":
		if r.Constructors[0].Interface == "wl_seat" {
			return c.seatBound(r.Constructors[0].ID)
		}
		if r.Constructors[0].Interface == "wl_output" {
			return c.outputBound(r.Constructors[0].ID)
		}
		if r.Constructors[0].Interface != "wl_shm" {
			return nil
		}
		id := r.Constructors[0].ID
		for _, f := range []SHMFormat{ARGB8888, XRGB8888} {
			if err := c.d.sendEvent(id, "format", appendWord(nil, uint32(f)), nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// ServeCoreConnection runs the implemented subset until the client disconnects.
// It owns conn, and the trusted caller must have admitted the local peer. A
// bounded write deadline prevents a non-reading client from hanging cleanup.
// This is an internal server entry, not an activated runtime listener.
func ServeCoreConnection(conn *net.UnixConn, catalog *Catalog) error {
	if conn == nil {
		return ErrProtocol
	}
	defer conn.Close()
	c, err := NewCoreClient(conn, catalog)
	if err != nil {
		return err
	}
	defer c.Close()
	for {
		// Wire.Send sets its own deadline at the actual write, not before blocking
		// on the next request. Read lifetime is owned by the caller.
		if err = c.DispatchOne(); err != nil {
			return err
		}
	}
}

const coreWriteTimeout = 5 * time.Second
