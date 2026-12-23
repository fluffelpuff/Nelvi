//go:build linux

package nwc

import (
	"context"
	"errors"
	"nelvi.host/internal/services/native-runtime/ngs"
	"net"
	"sort"
	"strings"
	"unicode/utf8"
)

// NGSAttachment is supplied only by the trusted bootstrap after manager
// authorization and fencing. Closing Conn revokes the attachment. The epoch
// must come from the generation-owned manager allocator, never the guest.
type NGSAttachment struct {
	Conn  net.Conn
	Epoch uint64
}

// ServeCoreListenerWithNGS serializes trusted attachments on the existing
// compositor. A stream disconnect does not close the Wayland listener.
func ServeCoreListenerWithNGS(ctx context.Context, listener *net.UnixListener, catalog *Catalog, uid, gid uint32, layout string, attachments <-chan NGSAttachment) error {
	if attachments == nil {
		return ErrProtocol
	}
	return serveCoreListener(ctx, listener, catalog, uid, gid, layout, attachments, nil)
}

func wireText(s string) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "?"), "\x00", "")
	if len(s) > 1024 {
		s = s[:1024]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	return s
}

type graphicsSource struct{ s *surfaceSession }

func (g graphicsSource) Begin(epoch uint64) error { return g.s.beginInputLease(epoch) }
func (g graphicsSource) End(epoch uint64) error   { return g.s.endInputLease(epoch) }
func (g graphicsSource) Capture() ([]ngs.Image, error) {
	s := g.s
	s.events.Lock()
	defer s.events.Unlock()
	images := map[uint64]ngs.Image{}
	fail := func(e error) ([]ngs.Image, error) {
		for _, i := range images {
			_ = i.Lease.Release()
		}
		return nil, e
	}
	for c := range s.clients {
		for _, r := range c.tops {
			if r.windowID == 0 || r.role == nil {
				continue
			}
			l, e := s.pipeline.Frame(r.windowID)
			if e != nil {
				return fail(e)
			}
			m, e := l.Metadata()
			if e != nil {
				_ = l.Release()
				return fail(e)
			}
			w := r.shellState
			d := ngs.Window{ID: r.windowID, Geometry: m.Geometry, X: w.x, Y: w.y, Decoration: uint8(w.committed.decoration), State: 1, Title: wireText(r.title), AppID: wireText(r.appID)}
			if w.parent != nil {
				d.Parent = w.parent.windowID
			}
			if w.committed.maximized {
				d.State |= 2
			}
			if w.committed.fullscreen {
				d.State |= 4
			}
			if w.minimized {
				d.State |= 8
			}
			if s.seat.root == r && !w.minimized {
				d.State |= 16
			}
			images[d.ID] = ngs.Image{Window: d, Lease: l}
		}
	}
	ids := make([]uint64, 0, len(images))
	for id := range images {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]ngs.Image, 0, len(ids))
	seen := map[uint64]bool{0: true}
	visiting := map[uint64]bool{}
	var visit func(uint64) error
	visit = func(id uint64) error {
		if seen[id] {
			return nil
		}
		if visiting[id] {
			return ErrProtocol
		}
		visiting[id] = true
		i := images[id]
		if _, ok := images[i.Window.Parent]; !ok {
			i.Window.Parent = 0
		}
		if e := visit(i.Window.Parent); e != nil {
			return e
		}
		seen[id] = true
		out = append(out, i)
		return nil
	}
	for _, id := range ids {
		if e := visit(id); e != nil {
			return fail(e)
		}
	}
	return out, nil
}
func (g graphicsSource) Command(epoch uint64, c ngs.Command) error {
	s := g.s
	id, rev := c.Window, c.Revision
	var e error
	switch c.Type {
	case ngs.OutputGeometry:
		e = s.setClientOutput(epoch, c.Width, c.Height, c.Scale)
	case ngs.Resize:
		e = s.resizeWindow(epoch, id, rev, c.Width, c.Height, c.Scale)
	case ngs.WindowAction:
		switch c.Kind {
		case 1:
			e = s.focusInput(epoch, id, rev)
		case 2:
			e = s.closeWindow(epoch, id, rev)
		case 3:
			e = s.setWindowMode(epoch, id, rev, false, true)
		case 4:
			e = s.restoreWindow(epoch, id, rev)
		case 5:
			e = s.minimizeWindow(epoch, id, rev)
		case 6:
			e = s.setWindowMode(epoch, id, rev, true, true)
		case 7:
			e = s.setWindowMode(epoch, id, rev, true, false)
		}
	case ngs.Input:
		switch c.Kind {
		case 1:
			e = s.pointerMotion(epoch, id, rev, c.X, c.Y)
		case 2:
			e = s.pointerButton(epoch, id, rev, uint32(c.Code), c.Down)
		case 3:
			e = s.pointerAxis(epoch, id, rev, c.X, c.Y)
		case 4:
			e = s.keyboardKey(epoch, id, rev, uint32(c.Code), c.Down)
		case 5:
			e = s.touchDown(epoch, id, rev, c.TouchID, c.X, c.Y)
		case 6:
			e = s.touchMotion(epoch, id, rev, c.TouchID, c.X, c.Y)
		case 7:
			e = s.touchUp(epoch, id, rev, c.TouchID)
		case 8:
			e = s.touchCancel(epoch, id, rev)
		case 9:
			e = s.blurInput(epoch, id, rev)
		}
	default:
		return ErrProtocol
	}
	if errors.Is(e, ErrInput) {
		if c.Fence != 0 {
			return ngs.ErrControlRejected
		}
		return nil
	}
	return e
}

func (g graphicsSource) CaptureCursor(epoch uint64) (ngs.CursorImage, error) {
	s := g.s
	s.events.Lock()
	wid, rev := s.seat.window, s.seat.revision
	if d := s.drag; d != nil && !d.dropped && d.targetWindow != 0 {
		wid, rev = d.targetWindow, d.targetRevision
	}
	s.events.Unlock()
	if wid == 0 || rev == 0 {
		return ngs.CursorImage{}, nil
	}
	l, x, y, hidden, shape, e := s.cursorFrame(epoch, wid, rev)
	if errors.Is(e, ErrInput) {
		return ngs.CursorImage{}, nil
	}
	if e != nil {
		return ngs.CursorImage{}, e
	}
	if l == nil {
		if shape != 0 {
			return ngs.CursorImage{Window: wid, Shape: shape}, nil
		}
		if hidden {
			return ngs.CursorImage{Window: wid}, nil
		}
		return ngs.CursorImage{}, nil
	}
	m, e := l.Metadata()
	if e != nil {
		_ = l.Release()
		return ngs.CursorImage{}, e
	}
	w, h, _, e := m.Geometry.PhysicalSize()
	if e != nil || w > 128 || h > 128 || uint32(x) >= w || uint32(y) >= h {
		_ = l.Release()
		return ngs.CursorImage{}, nil
	}
	return ngs.CursorImage{Window: wid, X: x, Y: y, Lease: l}, nil
}
