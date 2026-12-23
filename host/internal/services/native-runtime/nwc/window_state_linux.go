//go:build linux

package nwc

import "nelvi.host/internal/services/native-runtime/common"

// Shell state is negotiated, not inferred from requested buffer dimensions.
// This state is owned by the same session event lock as the surface tree.
const (
	decorationClient uint32 = 1
	decorationServer uint32 = 2
	stateMaximized   uint32 = 1
	stateFullscreen  uint32 = 2
	stateResizing    uint32 = 3
	stateActivated   uint32 = 4
)

type shellConfiguration struct {
	width, height         uint32
	scale                 uint32
	maximized, fullscreen bool
	activated, resizing   bool
	anchorX, anchorY      bool
	right, bottom         int64
	placement             *placementToken
	restorePosition       bool
	restoreX, restoreY    int32
	decoration            uint32
}

type shellState struct {
	parent                    *surfaceResource
	requested                 shellConfiguration
	acknowledged, committed   shellConfiguration
	outstanding               map[uint32]shellConfiguration
	order                     []uint32
	decorationID              uint32
	decorationSent            uint32
	decorationSerial          uint32
	decorationReady           bool
	minimized, deferred       bool
	x, y                      int32
	normalX, normalY          int32
	normalWidth, normalHeight uint32
	hasNormal                 bool
	placement                 *placementToken
}

func (w *shellState) resetMapping() {
	// Decoration object survives unmapping; negotiate again on remap.
	id := w.decorationID
	parent := w.parent
	mode := w.requested.decoration
	*w = shellState{parent: parent, decorationID: id, requested: shellConfiguration{decoration: mode}}
}

func (w *shellState) record(serial uint32, cfg shellConfiguration) {
	if w.outstanding == nil {
		w.outstanding = make(map[uint32]shellConfiguration)
	}
	w.outstanding[serial] = cfg
	w.order = append(w.order, serial)
}

func (w *shellState) acknowledge(serial uint32) {
	for i, n := range w.order {
		if n != serial {
			continue
		}
		w.acknowledged = w.outstanding[n]
		for _, old := range w.order[:i+1] {
			if old == w.decorationSerial {
				w.decorationReady = true
			}
		}
		for _, old := range w.order[:i+1] {
			delete(w.outstanding, old)
		}
		w.order = append(w.order[:0], w.order[i+1:]...)
		return
	}
}

func (c *CoreClient) shellConfiguration(s *surfaceResource) shellConfiguration {
	cfg := s.shellState.requested
	if cfg.scale == 0 {
		cfg.scale = c.session.output.scale
	}
	w, h := c.session.output.logicalSize(cfg.scale)
	if cfg.fullscreen || cfg.maximized {
		cfg.width, cfg.height = uint32(w), uint32(h)
	}
	if !cfg.fullscreen {
		cfg.width = constrainWindowSize(cfg.width, s.minW, s.maxW, uint32(w))
		cfg.height = constrainWindowSize(cfg.height, s.minH, s.maxH, uint32(h))
	}
	if cfg.fullscreen {
		cfg.maximized = false
	}
	if cfg.decoration == 0 {
		if s.shellState.decorationID != 0 {
			cfg.decoration = decorationServer
		} else {
			cfg.decoration = decorationClient
		}
	}
	return cfg
}

// Zero keeps XDG's client-selected size. The physical output limit takes
// precedence over guest minimum-size hints that cannot fit on the output.
func constrainWindowSize(size uint32, lower, upper int32, limit uint32) uint32 {
	if size == 0 {
		return 0
	}
	if lower > 0 && size < uint32(lower) {
		size = uint32(lower)
	}
	if upper > 0 && size > uint32(upper) {
		size = uint32(upper)
	}
	return min(size, limit)
}

// resizeWindow is the internal, serialized entry point for the future manager
// adapter. Like input, it requires the active epoch and an actual mapped
// window revision. A configure is an intent, not publication of a new frame.
func (s *surfaceSession) resizeWindow(epoch, wid, rev uint64, width, height, scale uint32) error {
	s.events.Lock()
	defer s.events.Unlock()
	c, root, err := s.windowResource(epoch, wid, rev)
	if err != nil {
		return err
	}
	if width == 0 || height == 0 || scale < common.ScaleUnit || scale > common.MaxScale {
		return ErrInput
	}
	if root.shellState.requested.restorePosition || s.seat.shellGrab != nil && s.seat.shellGrab.root == root {
		return ErrInput
	}
	// An unresponsive application must not accumulate unbounded configure
	// state. Reject further intents while its existing queue is full.
	root.role.mu.Lock()
	full := len(root.role.configures) >= maxOutstandingConfigures
	root.role.mu.Unlock()
	if full {
		return ErrInput
	}
	previous := root.shellState.requested
	root.shellState.requested.width = width
	root.shellState.requested.height = height
	root.shellState.requested.scale = scale
	root.shellState.requested.anchorX, root.shellState.requested.anchorY = false, false
	root.shellState.requested.restorePosition = false
	root.shellState.placement = &placementToken{}
	root.shellState.requested.placement = root.shellState.placement
	if err = c.configureShellChange(root); err != nil {
		root.shellState.requested = previous
		// A failed wire write may have emitted a partial configure. Retire
		// the peer rather than continue with an ambiguous configure state.
		_ = c.d.wire.conn.Close()
		return err
	}
	return nil
}

// Closing a presentation requests xdg_toplevel.close; it never terminates
// the app, removes the mapped image, or revokes another window's identity.
func (s *surfaceSession) closeWindow(epoch, wid, rev uint64) error {
	s.events.Lock()
	defer s.events.Unlock()
	c, root, err := s.windowResource(epoch, wid, rev)
	if err != nil {
		return err
	}
	return c.d.sendEvent(root.topID, "close", nil, nil)
}

func (c *CoreClient) configureShellChange(s *surfaceResource) error {
	if s.role == nil {
		return ErrSurface
	}
	// Do not send initial configure before the initial empty commit.
	if !s.role.initialRequested {
		return nil
	}
	if len(s.shellState.order) >= maxOutstandingConfigures {
		s.shellState.deferred = true
		return nil
	}
	s.shellState.deferred = false
	if e := c.configureRoot(s); e != nil {
		_ = c.d.wire.conn.Close()
		return e
	}
	return nil
}

func (c *CoreClient) setToplevelParent(s, parent *surfaceResource) error {
	for p := parent; p != nil; p = p.shellState.parent {
		if p == s {
			return objectRequestError{s.topID, 1}
		}
	}
	s.shellState.parent = parent
	return nil
}

// A child toplevel is independent. Reparent it to its grandparent when its
// parent unmaps/dies; it is never composited or killed as a popup.
func (c *CoreClient) detachToplevelParent(s *surfaceResource) {
	for _, child := range c.tops {
		if child.shellState.parent == s {
			child.shellState.parent = s.shellState.parent
		}
	}
	s.shellState.parent = nil
}

func (c *CoreClient) windowStateHandle(r *Request) error {
	s := c.tops[r.Object.ID]
	if s == nil || s.role == nil {
		return ErrSurface
	}
	switch r.Method {
	case "set_parent":
		var parent *surfaceResource
		if id := r.Values[0].Word; id != 0 {
			parent = c.tops[id]
			if parent == nil || parent.role == nil || parent == s {
				return ErrSurface
			}
			if parent.windowID == 0 {
				parent = nil
			}
		}
		return c.setToplevelParent(s, parent)
	case "set_maximized":
		return c.applyWindowMode(s, false, true)
	case "unset_maximized":
		return c.applyWindowMode(s, false, false)
	case "set_fullscreen":
		if id := r.Values[0].Word; id != 0 && !c.outputs[id] {
			return ErrSurface
		}
		return c.applyWindowMode(s, true, true)
	case "set_minimized":
		return c.session.minimizeToplevel(c, s)
	case "move", "resize", "show_window_menu":
		return c.beginShellAction(s, r)
	case "unset_fullscreen":
		return c.applyWindowMode(s, true, false)
	default:
		return ErrProtocol
	}
}

// The compositor owns the decoration policy for clients that negotiate XDG
// decorations. Clients without the extension retain their own content.
func (c *CoreClient) decorationHandle(r *Request) error {
	id := r.Object.ID
	switch r.Object.Interface + "." + r.Method {
	case "zxdg_decoration_manager_v1.destroy":
		return nil
	case "zxdg_decoration_manager_v1.get_toplevel_decoration":
		s := c.tops[r.Values[1].Word]
		if s == nil || s.role == nil {
			return ErrSurface
		}
		if s.shellState.decorationID != 0 {
			return objectRequestError{id, 1}
		}
		if s.role.source != nil || s.role.pending != nil || s.attachment != nil {
			return objectRequestError{id, 0}
		}
		next, e := constructor(r, "zxdg_toplevel_decoration_v1")
		if e != nil {
			return e
		}
		s.shellState.decorationID = next
		s.shellState.decorationReady = false
		s.shellState.requested.decoration = decorationServer
		c.decorations[next] = s
		return nil
	case "zxdg_toplevel_decoration_v1.destroy", "zxdg_toplevel_decoration_v1.set_mode", "zxdg_toplevel_decoration_v1.unset_mode":
		s := c.decorations[id]
		if s == nil || s.role == nil {
			return ErrSurface
		}
		w := &s.shellState
		if r.Method == "destroy" {
			delete(c.decorations, id)
			w.decorationID, w.decorationSent, w.decorationSerial = 0, 0, 0
			w.decorationReady = false
			w.requested.decoration = decorationClient
		} else if r.Method == "unset_mode" {
			w.requested.decoration = decorationServer
		} else {
			mode := r.Values[0].Word
			if mode != decorationClient && mode != decorationServer {
				return objectRequestError{id, 3}
			}
			// Client preference is advisory; Nelvi supplies the external chrome.
			w.requested.decoration = decorationServer
		}
		return c.configureShellChange(s)
	}
	return ErrProtocol
}
