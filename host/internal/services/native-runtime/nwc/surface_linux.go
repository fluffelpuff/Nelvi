//go:build linux

package nwc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"nelvi.host/internal/services/native-runtime/common"
	"nelvi.host/internal/services/native-runtime/nga"
)

// One pipeline and surface inventory per listener/runtime generation, not per
// client. Wayland IDs remain client-local and are never window credentials.
type surfaceSession struct {
	managedProfile bool
	mu             sync.Mutex
	events         sync.Mutex
	clients        map[*CoreClient]bool
	seat           inputSeat
	selection      selectionState
	drag           *dragState
	keyboard       keyboardEngine
	serial         uint32
	pipeline       *Pipeline
	live           int
	output         virtualOutput
	clientDPR      uint32
	lastBudgetLog  time.Time
	ctx            context.Context
}

func newSurfaceSession() (*surfaceSession, error) { return newSurfaceSessionWithLayout("us") }
func newSurfaceSessionWithLayout(layout string) (*surfaceSession, error) {
	if layout != "us" && layout != "de" {
		return nil, ErrInput
	}
	p, e := NewSoftwarePipeline()
	if e != nil {
		return nil, e
	}
	s := &surfaceSession{pipeline: p, ctx: context.Background(), output: defaultOutput(), clients: make(map[*CoreClient]bool)}
	if newKeyboardEngine != nil {
		s.keyboard, e = newKeyboardEngine(layout)
		if e != nil {
			_ = p.Close()
			return nil, e
		}
	}
	return s, nil
}
func (s *surfaceSession) close() error {
	s.endDrag(false, true)
	s.selection.clear()
	if s.keyboard != nil {
		s.keyboard.close()
		s.keyboard = nil
	}
	return s.pipeline.Close()
}
func (s *surfaceSession) reserve() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.live >= common.MaxSurfaces {
		return false
	}
	s.live++
	return true
}
func (s *surfaceSession) release() { s.mu.Lock(); defer s.mu.Unlock(); s.live-- }

type regionOp struct {
	rect     common.Rect
	subtract bool
}
type surfaceRegion struct {
	ops []regionOp
	set bool
}

const maxRegionOperations = 64

// State is copied on set_region, so later modification/destruction of the
// region object cannot change the pending or committed surface.
type surfaceState struct {
	scale            int32
	viewport         viewportState
	transform        nga.Transform
	opaque, input    surfaceRegion
	offsetX, offsetY int32
}
type surfaceResource struct {
	id                                                 uint32
	session                                            *surfaceSession
	pending, current                                   surfaceState
	pendingAttach                                      bool
	awaitingReplacement                                bool // dropped attach; never reinterpret an older buffer using its new state
	attachment                                         *SHMAttachment
	source                                             *common.Lease // unroled surface only; never exported as a window
	frame                                              uint64
	callbacks, waiting                                 []uint32
	shellID, topID                                     uint32
	wmID                                               uint32
	role                                               *Toplevel
	roleAssigned                                       bool
	shellState                                         shellState
	cursorRole                                         bool
	dragIconRole                                       bool
	popup                                              *popupResource
	popups                                             []*popupResource
	popupOrder                                         []*popupResource // creation order on the owning root only
	subRole                                            bool
	sub                                                *subsurfaceResource
	stack, pendingStack                                []childPlacement
	cache                                              *cachedSurface
	windowID                                           uint64
	title, appID                                       string
	minW, minH, maxW, maxH                             int32
	pendingMinW, pendingMinH, pendingMaxW, pendingMaxH int32
	geometry, pendingGeometry                          common.Rect
	geometrySet                                        bool
	outputs                                            map[uint32]bool
	viewportID                                         uint32
	fractionalID                                       uint32
	fractionalScaleSent                                uint32
	effectiveGeometry                                  common.Rect
	hits, nextHits                                     []surfaceHit
}

func newSurfaceResource(id uint32, s *surfaceSession) (*surfaceResource, error) {
	if !s.reserve() {
		return nil, ErrSurface
	}
	state := surfaceState{scale: 1}
	return &surfaceResource{id: id, session: s, pending: state, current: state, stack: []childPlacement{{}}, pendingStack: []childPlacement{{}}}, nil
}
func (s *surfaceResource) close() {
	s.hits, s.nextHits = nil, nil
	s.discardCache()
	s.attachment.Release()
	s.attachment = nil
	if s.source != nil {
		_ = s.source.Release()
		s.source = nil
	}
	if s.role != nil {
		_ = s.role.Close()
		s.role = nil
	}
	s.session.release()
}
func (s *surfaceResource) attach(b *PoolBuffer, x, y int32) error {
	var next *SHMAttachment
	if b != nil {
		var e error
		next, e = b.Attach()
		if e != nil {
			return e
		}
	}
	s.attachment.Release()
	s.attachment = next
	s.pendingAttach = true
	s.pending.offsetX = x
	s.pending.offsetY = y
	return nil
}

// commit performs a real copy for an unroled surface, but only the shell role
// can publish a Workspace window. Callback delivery is deferred until a real
// composition; a roleless surface never claims to have been presented.
func (s *surfaceResource) commit() (CommitResult, error) {
	if s.shellID != 0 && s.role == nil && s.popup == nil {
		return CommitResult{}, ErrSurface
	}
	if s.role != nil {
		if s.shellState.decorationID != 0 && s.pendingAttach && s.attachment != nil && !s.shellState.decorationReady {
			return CommitResult{}, ErrSurface
		}
		// Root-only rendering does not yet support moving buffer origins.
		// Do not publish incorrect geometry while that role is incomplete.
		if s.pendingAttach && (s.pending.offsetX != 0 || s.pending.offsetY != 0) {
			return CommitResult{}, ErrSurface
		}
		if (s.pendingMaxW != 0 && s.pendingMinW > s.pendingMaxW) || (s.pendingMaxH != 0 && s.pendingMinH > s.pendingMaxH) {
			return CommitResult{}, ErrSurface
		}
		if e := s.role.SetBufferScale(s.pending.scale); e != nil {
			return CommitResult{}, e
		}
		s.role.mu.Lock()
		s.role.pendingViewport = s.pending.viewport
		s.role.mu.Unlock()
		if e := s.role.SetTransform(s.pending.transform); e != nil {
			return CommitResult{}, e
		}
		// Scale belongs to the acknowledged configure, not the most recent
		// resize request. Publish only through a successful composed commit.
		scale := s.shellState.acknowledged.scale
		if scale == 0 {
			scale = s.session.output.scale
		}
		if e := s.role.SetOutputScale(scale); e != nil {
			return CommitResult{}, e
		}
		if s.pendingAttach {
			if e := s.role.attachReference(s.attachment); e != nil {
				return CommitResult{}, e
			}
			s.attachment = nil
			s.pendingAttach = false
		}
		previousGeometry := s.geometry
		restorePresentation := s.presentationCheckpoint()
		if s.geometrySet {
			s.geometry = s.pendingGeometry
		}
		res, e := s.role.commitScene(s.session.ctx, s.scene)
		if e != nil {
			s.geometry = previousGeometry
			restorePresentation()
			return res, e
		}
		s.current = s.pending
		if res.Composed {
			s.shellState.committed = s.shellState.acknowledged
			s.applyPresentationCommit()
		}
		s.minW, s.minH, s.maxW, s.maxH = s.pendingMinW, s.pendingMinH, s.pendingMaxW, s.pendingMaxH

		if res.Unmapped {
			s.shellState.resetMapping()
			s.windowID = 0
			s.hits, s.nextHits = nil, nil
			s.effectiveGeometry = common.Rect{}
		} else if res.Composed {
			s.windowID = res.WindowID
		}
		if s.geometrySet {
			s.geometry = s.pendingGeometry
			s.geometrySet = false
		}
		return res, nil
	}
	source := s.source
	var imported *common.Lease
	var release uint32
	if s.pendingAttach {
		source = nil
		if s.attachment != nil {
			if s.frame == ^uint64(0) {
				return CommitResult{}, ErrSurface
			}
			var e error
			imported, release, e = s.attachment.Import(s.session.pipeline, uint64(s.id), s.frame+1)
			if e != nil {
				return CommitResult{}, e
			}
			source = imported
		}
	}
	if source != nil {
		if _, err := surfaceLayer(source, s.pending.scale, s.pending.transform, s.pending.viewport); err != nil {
			if imported != nil {
				_ = imported.Release()
			}
			return CommitResult{}, err
		}
	}
	if s.pendingAttach {
		if s.source != nil {
			_ = s.source.Release()
		}
		s.source = source
		s.attachment.Release()
		s.attachment = nil
		s.pendingAttach = false
		if imported != nil {
			s.frame++
		}
	}
	s.current = s.pending

	return CommitResult{ReleaseBuffer: release}, nil
}

// Scene construction updates effective shell geometry before composition. A
// failed composition must not change hit testing or the visible geometry.
func (s *surfaceResource) presentationCheckpoint() func() {
	type entry struct {
		surface  *surfaceResource
		geometry common.Rect
		hits     []surfaceHit
	}
	entries := []entry{{s, s.effectiveGeometry, s.nextHits}}
	for _, p := range s.popupOrder {
		entries = append(entries, entry{p.surface, p.surface.effectiveGeometry, p.surface.nextHits})
	}
	return func() {
		for _, v := range entries {
			v.surface.effectiveGeometry, v.surface.nextHits = v.geometry, v.hits
		}
	}
}

func (s *surfaceResource) logPresentationPressure(err error) {
	if time.Since(s.session.lastBudgetLog) >= time.Second {
		s.session.lastBudgetLog = time.Now()
		reason := "budget"
		if errors.Is(err, errPresentationLimit) {
			reason = "envelope"
		}
		fmt.Fprintf(os.Stderr, "NWC_PRESENTATION_DEFERRED reason=%s used=%d limit=%d window=%d surface=%d\n", reason, s.session.pipeline.Used(), common.GraphicsBudget, s.windowID, s.id)
	}
}

// Frame callbacks permit the client to schedule another frame; they do not
// certify presentation. Complete them on a dropped frame without publishing
// new hit regions or a new window revision.
func (c *CoreClient) finishFrameCallbacks(ids []uint32) error {
	stamp := uint32(time.Since(c.started) / time.Millisecond)
	for _, cb := range ids {
		if e := c.d.sendEvent(cb, "done", appendWord(nil, stamp), nil); e != nil {
			return e
		}
		if e := c.d.DeleteClientObject(cb); e != nil {
			return e
		}
	}
	return nil
}

func (c *CoreClient) completeDeferredCallbacks(s *surfaceResource) error {
	if e := c.finishFrameCallbacks(s.waiting); e != nil {
		return e
	}
	s.waiting = nil
	for _, p := range s.stack {
		if p.child != nil {
			if e := c.completeDeferredCallbacks(p.child); e != nil {
				return e
			}
		}
	}
	for _, p := range s.popups {
		if p.surface.popupMapped() {
			if e := c.completeDeferredCallbacks(p.surface); e != nil {
				return e
			}
		}
	}
	return nil
}

func (c *CoreClient) dropPresentation(s *surfaceResource, replacement bool, reason error) error {
	var id uint32
	if s.role != nil {
		id = s.role.discardBudgetedCommit()
	} else {
		id = s.attachment.discard()
		s.attachment = nil
	}
	s.pendingAttach = false
	s.awaitingReplacement = s.awaitingReplacement || replacement
	if id != 0 {
		if e := c.d.sendEvent(id, "release", nil, nil); e != nil {
			return e
		}
	}
	if e := c.finishFrameCallbacks(s.callbacks); e != nil {
		return e
	}
	s.callbacks = nil
	if e := c.completeDeferredCallbacks(s); e != nil {
		return e
	}
	s.logPresentationPressure(reason)
	return nil
}
func (c *CoreClient) nextSerial() uint32 {
	c.session.serial++
	if c.session.serial == 0 {
		c.session.serial++
	}
	return c.session.serial
}
func (c *CoreClient) destroyCallbacks(ids []uint32) error {
	for _, id := range ids {
		if e := c.d.DeleteClientObject(id); e != nil {
			return e
		}
	}
	return nil
}
func (c *CoreClient) surfaceHandle(r *Request) error {
	id, v := r.Object.ID, r.Values
	switch r.Object.Interface + "." + r.Method {
	case "wl_compositor.create_surface":
		next, e := constructor(r, "wl_surface")
		if e != nil {
			return e
		}
		s, e := newSurfaceResource(next, c.session)
		if e != nil {
			return e
		}
		c.surfaces[next] = s
		return nil
	case "wl_compositor.create_region":
		next, e := constructor(r, "wl_region")
		if e != nil {
			return e
		}
		c.regions[next] = surfaceRegion{set: true}
		return nil
	case "wl_region.destroy":
		delete(c.regions, id)
		return nil
	case "wl_region.add", "wl_region.subtract":
		region, ok := c.regions[id]
		if !ok {
			return ErrProtocol
		}
		w, h := int32(v[2].Word), int32(v[3].Word)
		if w <= 0 || h <= 0 {
			return nil
		}
		// Bound stored rectangle complexity. Regions are retained as ordered
		// Boolean operations, not rasterized into an attacker-sized pixel mask.
		if len(region.ops) >= maxRegionOperations {
			return ErrSurface
		}
		region.ops = append(region.ops, regionOp{common.Rect{X: int32(v[0].Word), Y: int32(v[1].Word), Width: uint32(w), Height: uint32(h)}, r.Method == "subtract"})
		c.regions[id] = region
		return nil
	}
	s := c.surfaces[id]
	if s == nil {
		return ErrProtocol
	}
	switch r.Method {
	case "destroy":
		if d := c.session.drag; d != nil && d.icon == s {
			d.releaseIcon()
			d.icon = nil
		}
		if c.session.seat.cursor.surface == s {
			c.session.seat.clearCursor()
		}
		if s.shellID != 0 {
			return ErrSurface
		}
		if s.cache != nil {
			if e := c.destroyCallbacks(s.cache.callbacks); e != nil {
				return e
			}
		}
		if e := c.destroyCallbacks(append(s.waiting, s.callbacks...)); e != nil {
			return e
		}
		var root *surfaceResource
		if s.sub != nil {
			if s.sub.parent != nil {
				root = s.sub.parent.root()
				s.sub.parent.unlinkChild(s)
			}
			s.sub.child = nil
			s.sub.parent = nil
			s.sub = nil
		}
		for _, sub := range c.subs {
			if sub.parent == s {
				sub.parent = nil
			}
		}
		if s.viewportID != 0 {
			c.viewports[s.viewportID] = nil
		}
		if s.fractionalID != 0 {
			c.fractionals[s.fractionalID] = nil
		}
		s.close()
		delete(c.surfaces, id)
		if root != nil {
			return c.redraw(root)
		}
	case "attach":
		var b *PoolBuffer
		if !v[0].Null {
			b = c.buffers[v[0].Word]
			if b == nil {
				return ErrSurface
			}
		}
		return s.attach(b, int32(v[1].Word), int32(v[2].Word))
	case "damage", "damage_buffer":
		// Conservative whole-surface redraw on commit, including empty damage.
		// No damage coordinate is used as an allocation size.
	case "frame":
		next, e := constructor(r, "wl_callback")
		if e != nil {
			return e
		}
		s.callbacks = append(s.callbacks, next)
	case "set_opaque_region", "set_input_region":
		var copy surfaceRegion
		if !v[0].Null {
			reg, ok := c.regions[v[0].Word]
			if !ok {
				return ErrSurface
			}
			copy = surfaceRegion{set: true, ops: reg.ops[:len(reg.ops):len(reg.ops)]}
		}
		if r.Method == "set_opaque_region" {
			s.pending.opaque = copy
		} else {
			s.pending.input = copy
		}
	case "set_buffer_scale":
		if int32(v[0].Word) <= 0 {
			return requestError{0}
		}
		s.pending.scale = int32(v[0].Word)
	case "set_buffer_transform":
		if v[0].Word > uint32(nga.Flipped270) {
			return requestError{1}
		}
		s.pending.transform = nga.Transform(v[0].Word)
	case "commit":
		// A discarded buffer cannot subsequently be committed by reference.
		// Wait for a new attach (including explicit null to unmap).
		if s.awaitingReplacement && !s.pendingAttach {
			if e := c.finishFrameCallbacks(s.callbacks); e != nil {
				return e
			}
			s.callbacks = nil
			return nil
		}
		replacement := s.pendingAttach
		if s.effectiveSync() {
			res, e := s.cacheCommit()
			if recoverablePresentation(e) {
				return c.dropPresentation(s, replacement, e)
			}
			if e != nil {
				return e
			}
			s.awaitingReplacement = false
			if res.ReleaseBuffer != 0 {
				return c.d.sendEvent(res.ReleaseBuffer, "release", nil, nil)
			}
			return nil
		}
		s.applyCache()
		s.stack = cloneStack(s.pendingStack)
		s.applyChildren()
		cursorMoved := s.pendingAttach
		cursorDX, cursorDY := s.pending.offsetX, s.pending.offsetY
		var res CommitResult
		var e error
		if s.popup != nil {
			res, e = c.commitPopup(s)
		} else {
			res, e = s.commit()
		}
		if recoverablePresentation(e) {
			return c.dropPresentation(s, replacement, e)
		}
		if e != nil {
			return e
		}
		s.awaitingReplacement = false
		s.waiting = append(s.waiting, s.callbacks...)
		s.callbacks = nil
		if res.ReleaseBuffer != 0 {
			if e = c.d.sendEvent(res.ReleaseBuffer, "release", nil, nil); e != nil {
				return e
			}
		}
		if s.dragIconRole {
			if d := c.session.drag; d != nil && d.icon == s {
				if cursorMoved {
					x, y := d.iconX+int64(cursorDX), d.iconY+int64(cursorDY)
					if x < -1<<31 || x > 1<<31-1 || y < -1<<31 || y > 1<<31-1 {
						c.session.endDrag(false, true)
						return ErrSurface
					}
					d.iconX, d.iconY = x, y
				}
				return c.renderDragIcon()
			}
			return nil
		}
		if s.cursorRole {
			p := &c.session.seat
			if p.cursor.surface == s {
				if cursorMoved {
					p.cursor.hotX -= int64(cursorDX)
					p.cursor.hotY -= int64(cursorDY)
				}
				if e = p.renderCursor(); e != nil {
					return e
				}
				if p.cursor.image != nil {
					return c.presented(s)
				}
			}
			return nil
		}
		if res.Unmapped {
			c.detachToplevelParent(s)
			if e = c.dismissChildren(s); e != nil {
				return e
			}
		}
		if s.popup != nil {
			if e = c.refreshPopups(s); e != nil {
				return e
			}
			return c.redraw(s.root())
		}
		if res.NeedsConfigure {
			if e = c.configureRoot(s); e != nil {
				return e
			}
		}
		if res.Composed {
			if e = c.refreshPopups(s); e != nil {
				return e
			}
			return c.presented(s)
		}
		if s.sub != nil && s.sub.parent != nil {
			return c.redraw(s.root())
		}
	default:
		return ErrProtocol
	}
	return nil
}

// Shell requests share the managed registry and the per-client dispatcher.
func (c *CoreClient) shellHandle(r *Request) error {
	id, v := r.Object.ID, r.Values
	switch r.Object.Interface + "." + r.Method {
	case "xdg_wm_base.pong":
		return nil
	case "xdg_wm_base.destroy":
		for _, s := range c.shells {
			if s.wmID == id {
				return requestError{1}
			}
		}
		return nil
	case "xdg_wm_base.create_positioner":
		next, e := constructor(r, "xdg_positioner")
		if e != nil {
			return e
		}
		c.positioners[next] = popupPositioner{}
		return nil
	case "xdg_surface.get_popup":
		s := c.shells[id]
		parent := c.shells[v[1].Word]
		pos, ok := c.positioners[v[2].Word]
		if s == nil || s.roleAssigned || parent == nil || parent == s || !parent.shellMapped() || !ok {
			return ErrSurface
		}
		if pos.width <= 0 || pos.height <= 0 || pos.anchorRect.Width == 0 || pos.anchorRect.Height == 0 {
			return objectRequestError{s.wmID, 5}
		}
		next, e := constructor(r, "xdg_popup")
		if e != nil {
			return e
		}
		p := &popupResource{id: next, surface: s, parent: parent, root: parent.root(), positioner: pos}
		s.popup = p
		s.roleAssigned = true
		parent.popups = append(parent.popups, p)
		root := p.root
		root.popupOrder = append(root.popupOrder, p)
		c.popups[next] = p
		return nil
	case "xdg_wm_base.get_xdg_surface":
		next, e := constructor(r, "xdg_surface")
		if e != nil {
			return e
		}
		s := c.surfaces[v[1].Word]
		if s == nil || s.shellID != 0 || s.roleAssigned || s.source != nil || s.attachment != nil {
			return ErrSurface
		}
		s.shellID = next
		s.wmID = id
		c.shells[next] = s
		return nil
	case "xdg_surface.get_toplevel":
		s := c.shells[id]
		if s == nil || s.role != nil || s.roleAssigned {
			return ErrSurface
		}
		next, e := constructor(r, "xdg_toplevel")
		if e != nil {
			return e
		}
		role, e := NewToplevel(c.session.pipeline, s.id)
		if e != nil {
			return e
		}
		if e := role.SetOutputScale(c.session.output.scale); e != nil {
			return e
		}
		s.role = role
		s.roleAssigned = true
		s.topID = next
		c.tops[next] = s
		return nil
	case "xdg_surface.ack_configure":
		s := c.shells[id]
		if s != nil && s.popup != nil {
			return s.popup.ack(v[0].Word)
		}
		if s == nil || s.role == nil {
			return ErrSurface
		}
		if e := s.role.AckConfigure(v[0].Word); e != nil {
			return e
		}
		s.shellState.acknowledge(v[0].Word)
		if s.shellState.deferred {
			return c.configureShellChange(s)
		}
		return nil
	case "xdg_surface.set_window_geometry":
		s := c.shells[id]
		if s == nil || (s.role == nil && s.popup == nil) || int32(v[2].Word) <= 0 || int32(v[3].Word) <= 0 {
			return ErrSurface
		}
		s.pendingGeometry = common.Rect{X: int32(v[0].Word), Y: int32(v[1].Word), Width: v[2].Word, Height: v[3].Word}
		s.geometrySet = true
		return nil
	case "xdg_surface.destroy":
		s := c.shells[id]
		if s == nil || s.role != nil || s.popup != nil {
			return ErrSurface
		}
		s.shellID = 0
		s.wmID = 0
		delete(c.shells, id)
		return nil
	case "xdg_toplevel.destroy":
		s := c.tops[id]
		if s == nil {
			return ErrSurface
		}
		if s.shellState.decorationID != 0 {
			return objectRequestError{s.shellState.decorationID, 2}
		}
		c.detachToplevelParent(s)
		if e := c.dismissChildren(s); e != nil {
			return e
		}
		if e := s.role.Close(); e != nil {
			return e
		}
		s.role = nil
		s.topID = 0
		s.windowID = 0
		s.hits, s.nextHits = nil, nil
		delete(c.tops, id)
		return nil
	case "xdg_toplevel.set_parent", "xdg_toplevel.set_maximized", "xdg_toplevel.unset_maximized", "xdg_toplevel.set_fullscreen", "xdg_toplevel.unset_fullscreen", "xdg_toplevel.set_minimized", "xdg_toplevel.move", "xdg_toplevel.resize", "xdg_toplevel.show_window_menu":
		return c.windowStateHandle(r)
	case "xdg_toplevel.set_title", "xdg_toplevel.set_app_id":
		s := c.tops[id]
		if s == nil {
			return ErrSurface
		}
		if r.Method == "set_title" {
			s.title = string(v[0].Bytes)
		} else {
			s.appID = string(v[0].Bytes)
		}
		return nil
	case "xdg_toplevel.set_min_size", "xdg_toplevel.set_max_size":
		s := c.tops[id]
		if s == nil || int32(v[0].Word) < 0 || int32(v[1].Word) < 0 {
			return ErrSurface
		}
		if r.Method == "set_min_size" {
			s.pendingMinW, s.pendingMinH = int32(v[0].Word), int32(v[1].Word)
		} else {
			s.pendingMaxW, s.pendingMaxH = int32(v[0].Word), int32(v[1].Word)
		}
		return nil
	}
	return ErrProtocol
}
func (c *CoreClient) configureRoot(s *surfaceResource) error {
	serial := c.nextSerial()
	if e := s.role.Configure(serial); e != nil {
		return e
	}
	cfg := c.shellConfiguration(s)
	s.shellState.record(serial, cfg)
	if e := c.syncFractionalScales(); e != nil {
		return e
	}
	if id := s.shellState.decorationID; id != 0 && cfg.decoration != s.shellState.decorationSent {
		if e := c.d.sendEvent(id, "configure", appendWord(nil, cfg.decoration), nil); e != nil {
			return e
		}
		s.shellState.decorationSent = cfg.decoration
		if s.shellState.decorationSerial == 0 {
			s.shellState.decorationSerial = serial
		}
	}
	var states []byte
	if cfg.fullscreen {
		states = appendWord(states, stateFullscreen)
	} else if cfg.maximized {
		states = appendWord(states, stateMaximized)
	}
	if cfg.resizing {
		states = appendWord(states, stateResizing)
	}
	if cfg.activated {
		states = appendWord(states, stateActivated)
	}
	body := append(pointerWords(cfg.width, cfg.height, uint32(len(states))), states...)
	if e := c.d.sendEvent(s.topID, "configure", body, nil); e != nil {
		return e
	}
	return c.d.sendEvent(s.shellID, "configure", appendWord(nil, serial), nil)
}
