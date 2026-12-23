//go:build linux

package nwc

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// Selection is entirely session-local; managed registry admission requires the upstream profile.
const (
	maxSelectionMIMEs     = 64
	maxSelectionMIMEBytes = 256
	maxSelectionTransfers = 4
	maxSelectionBytes     = 4 << 20
	selectionTimeout      = 5 * time.Second
)

type selectionSource struct {
	client     *CoreClient
	id         uint32
	mimes      []string
	used       bool
	actions    uint32
	actionsSet bool
}
type selectionOffer struct {
	source *selectionSource
	device uint32
	drag   bool
}
type selectionTransfer struct {
	source   *selectionSource
	receiver *CoreClient
	offer    uint32
	cancel   context.CancelFunc
	done     chan struct{}
	drag     *dragState
	result   atomic.Uint32 // 0 pending, 1 fully written, 2 failed; published before closing the pipe
}
type selectionState struct {
	source    *selectionSource
	focus     *CoreClient
	transfers []*selectionTransfer
}

// All selection metadata is serialized by surfaceSession.events. Transfer
// workers own only private pipe descriptors and a bounded ephemeral buffer.
func (s *selectionState) cancelTransfers(match func(*selectionTransfer) bool) {
	kept := s.transfers[:0]
	for _, t := range s.transfers {
		if match(t) {
			t.cancel()
			<-t.done
			continue
		}
		select {
		case <-t.done:
		default:
			kept = append(kept, t)
		}
	}
	s.transfers = kept
}
func (s *selectionState) invalidate(c *CoreClient) {
	if c == nil {
		return
	}
	s.cancelTransfers(func(t *selectionTransfer) bool { return t.receiver == c && t.drag == nil })
	for id, o := range c.selectionOffers {
		if !o.drag {
			c.selectionOffers[id] = selectionOffer{}
		}
	}
}
func (s *selectionState) clear() {
	s.cancelTransfers(func(t *selectionTransfer) bool { return t.drag == nil })
	s.invalidate(s.focus)
	old := s.source
	s.source = nil
	if old != nil && old.client.selectionSources[old.id] == old {
		if e := old.client.d.sendEvent(old.id, "cancelled", nil, nil); e != nil {
			_ = old.client.d.Close()
		}
	}
}
func (s *selectionState) disconnect(c *CoreClient) {
	s.cancelTransfers(func(t *selectionTransfer) bool { return t.receiver == c || t.source.client == c })
	if s.focus == c {
		s.invalidate(c)
		s.focus = nil
	}
	if s.source != nil && s.source.client == c {
		s.source = nil
		if s.focus != nil {
			s.invalidate(s.focus)
			if e := s.publish(s.focus); e != nil {
				_ = s.focus.d.Close()
			}
		}
	}
}
func (s *selectionState) setFocus(c *CoreClient) error {
	if s.focus == c {
		return nil
	}
	s.invalidate(s.focus)
	s.focus = c
	if c != nil {
		if e := s.publish(c); e != nil {
			s.invalidate(c)
			s.focus = nil
			_ = c.d.Close()
			return e
		}
	}
	return nil
}
func (s *selectionState) publish(c *CoreClient) error {
	ids := make([]uint32, 0, len(c.selectionDevices))
	for id := range c.selectionDevices {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		if e := s.publishDevice(c, id); e != nil {
			return e
		}
	}
	return nil
}
func (s *selectionState) publishDevice(c *CoreClient, device uint32) error {
	if s.focus != c {
		return nil
	}
	if s.source == nil {
		return c.d.sendEvent(device, "selection", wordsSelection(0), nil)
	}
	obj, ok := c.d.objects.Object(device)
	if !ok {
		return ErrProtocol
	}
	id, e := c.d.objects.allocateServerObject("wl_data_offer", obj.Version)
	if e != nil {
		return e
	}
	c.selectionOffers[id] = selectionOffer{source: s.source, device: device}
	if e = c.d.sendEvent(device, "data_offer", wordsSelection(id), nil); e != nil {
		return e
	}
	for _, m := range s.source.mimes {
		if e = c.d.sendEvent(id, "offer", appendString(nil, m), nil); e != nil {
			return e
		}
	}
	return c.d.sendEvent(device, "selection", wordsSelection(id), nil)
}
func wordsSelection(n uint32) []byte { return appendWord(nil, n) }
func validSelectionMIME(m string) bool {
	if len(m) == 0 || len(m) > maxSelectionMIMEBytes {
		return false
	}
	for _, r := range m {
		if r < 32 || r == 127 {
			return false
		}
	}
	return true
}
func (s *selectionSource) hasMIME(m string) bool {
	for _, v := range s.mimes {
		if v == m {
			return true
		}
	}
	return false
}
func (c *CoreClient) selectionHandle(r *Request) error {
	id, v := r.Object.ID, r.Values
	s := &c.session.selection
	if r.Object.Interface == "wl_data_offer" {
		if o, ok := c.selectionOffers[id]; ok && o.drag {
			return c.dragOffer(r, o)
		}
	}
	switch r.Object.Interface + "." + r.Method {
	case "wl_data_device.start_drag":
		return c.startDrag(r)
	case "wl_data_source.set_actions":
		src := c.selectionSources[id]
		if src == nil || src.used || src.actionsSet {
			return requestError{1}
		}
		if v[0].Word & ^dragMask != 0 {
			return requestError{0}
		}
		src.actions = v[0].Word
		src.actionsSet = true
		return nil
	case "wl_data_offer.finish":
		return requestError{0}
	case "wl_data_offer.set_actions":
		return requestError{3}
	case "wl_data_device_manager.create_data_source":
		next, e := constructor(r, "wl_data_source")
		if e != nil {
			return e
		}
		c.selectionSources[next] = &selectionSource{client: c, id: next}
		return nil
	case "wl_data_device_manager.get_data_device":
		next, e := constructor(r, "wl_data_device")
		if e != nil {
			return e
		}
		c.selectionDevices[next] = true
		return nil
	case "wl_data_source.offer":
		src := c.selectionSources[id]
		m := string(v[0].Bytes)
		if src == nil || src.used || !validSelectionMIME(m) {
			return ErrProtocol
		}
		if src.hasMIME(m) {
			return nil
		}
		if len(src.mimes) >= maxSelectionMIMEs {
			return ErrProtocol
		}
		src.mimes = append(src.mimes, m)
		return nil
	case "wl_data_source.destroy":
		src := c.selectionSources[id]
		if src == nil {
			return ErrProtocol
		}
		if d := c.session.drag; d != nil && d.source == src {
			c.session.endDrag(false, false)
		}
		delete(c.selectionSources, id)
		if s.source == src {
			s.clear()
			if s.focus != nil {
				recipient := s.focus
				if e := s.publish(recipient); e != nil {
					if recipient == c {
						return e
					}
					s.invalidate(recipient)
					s.focus = nil
					_ = recipient.d.Close()
				}
			}
		}
		return nil
	case "wl_data_device.release":
		if d := c.session.drag; d != nil && ((d.origin == c && d.originDevice == id) || (d.target == c && d.device == id)) {
			c.session.endDrag(false, true)
		}
		delete(c.selectionDevices, id)
		for oid, o := range c.selectionOffers {
			if o.device == id {
				s.cancelTransfers(func(t *selectionTransfer) bool { return t.receiver == c && t.offer == oid })
				c.selectionOffers[oid] = selectionOffer{drag: o.drag}
			}
		}
		return nil
	case "wl_data_device.set_selection":
		p := &c.session.seat
		if !c.selectionDevices[id] || s.focus != c || p.client != c || p.epoch == 0 || p.keyFocus == nil || !p.keyFocus.outputVisible() || v[1].Word == 0 || v[1].Word != p.selectionSerial || time.Since(p.selectionTime) > selectionTimeout {
			return nil
		}
		var src *selectionSource
		if !v[0].Null {
			src = c.selectionSources[v[0].Word]
			if src == nil || src.used || src.actionsSet || len(src.mimes) == 0 {
				return requestError{1}
			}
			src.used = true
		}
		p.selectionSerial = 0
		s.clear()
		s.source = src
		return s.publish(c)
	case "wl_data_offer.accept":
		// Selection accept is advisory; it does not grant transfer authority.
		o, ok := c.selectionOffers[id]
		if !ok {
			return ErrProtocol
		}
		if o.source == nil {
			return nil
		}
		if !v[1].Null && !o.source.hasMIME(string(v[1].Bytes)) {
			return ErrProtocol
		}
		return nil
	case "wl_data_offer.receive":
		f, e := r.TakeFD(v[1].FDIndex)
		if e != nil {
			return e
		}
		defer f.Close()
		o, ok := c.selectionOffers[id]
		if !ok || o.source == nil || o.source != s.source || s.focus != c || c.session.seat.epoch == 0 || c.session.seat.client != c || c.session.seat.keyFocus == nil || !c.session.seat.keyFocus.outputVisible() || !o.source.hasMIME(string(v[0].Bytes)) {
			return nil
		}
		return s.receive(c, id, o.source, string(v[0].Bytes), f, nil)
	case "wl_data_offer.destroy":
		if _, ok := c.selectionOffers[id]; !ok {
			return ErrProtocol
		}
		s.cancelTransfers(func(t *selectionTransfer) bool { return t.receiver == c && t.offer == id })
		delete(c.selectionOffers, id)
		return nil
	default:
		// No incomplete drag protocol is exposed as a real advertised global.
		return ErrProtocol
	}
}

// Only anonymous write-end pipes are admitted. Reopening the exact FD gives
// the relay an independent file description: a guest cannot remove its
// O_NONBLOCK via fcntl on a duplicate. Never open a guest-provided pathname.
func selectionPipe(f *os.File) (int, error) {
	fd := int(f.Fd())
	var a, b syscall.Stat_t
	if e := syscall.Fstat(fd, &a); e != nil || a.Mode&syscall.S_IFMT != syscall.S_IFIFO {
		return -1, ErrProtocol
	}
	flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFL, 0)
	if errno != 0 || flags&syscall.O_ACCMODE != syscall.O_WRONLY {
		return -1, ErrProtocol
	}
	path := fmt.Sprintf("/proc/self/fd/%d", fd)
	link, e := os.Readlink(path)
	if e != nil || !strings.HasPrefix(link, "pipe:[") {
		return -1, ErrProtocol
	}
	out, e := syscall.Open(path, syscall.O_WRONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if e != nil {
		return -1, e
	}
	if e = syscall.Fstat(out, &b); e != nil || a.Dev != b.Dev || a.Ino != b.Ino || b.Mode&syscall.S_IFMT != syscall.S_IFIFO {
		syscall.Close(out)
		return -1, ErrProtocol
	}
	return out, nil
}
func (s *selectionState) receive(c *CoreClient, offer uint32, src *selectionSource, mime string, f *os.File, drag *dragState) error {
	s.cancelTransfers(func(*selectionTransfer) bool { return false })
	if len(s.transfers) >= maxSelectionTransfers {
		if drag != nil {
			drag.failed = true
		}
		return nil
	}
	out, e := selectionPipe(f)
	if e != nil {
		if drag != nil {
			drag.failed = true
		}
		return nil
	}
	var pipe [2]int
	if e = syscall.Pipe2(pipe[:], syscall.O_CLOEXEC); e != nil {
		syscall.Close(out)
		return e
	}
	if e = syscall.SetNonblock(pipe[0], true); e != nil {
		syscall.Close(pipe[0])
		syscall.Close(pipe[1])
		syscall.Close(out)
		return e
	}
	writer := os.NewFile(uintptr(pipe[1]), "selection-source")
	ctx, cancel := context.WithTimeout(c.session.ctx, selectionTimeout)
	if e = src.client.d.sendEvent(src.id, "send", appendString(nil, mime), []*os.File{writer}); e != nil {
		if drag != nil {
			drag.failed = true
		}
		cancel()
		writer.Close()
		syscall.Close(pipe[0])
		syscall.Close(out)
		_ = src.client.d.Close()
		return nil
	}
	writer.Close()
	t := &selectionTransfer{source: src, receiver: c, offer: offer, cancel: cancel, done: make(chan struct{}), drag: drag}
	s.transfers = append(s.transfers, t)
	if drag != nil {
		drag.transfers = append(drag.transfers, t)
	}
	go func() {
		defer close(t.done)
		defer cancel()
		defer syscall.Close(out)
		defer syscall.Close(pipe[0])
		if relaySelection(ctx, pipe[0], out) {
			t.result.Store(1)
		} else {
			t.result.Store(2)
		}
	}()
	return nil
}
func selectionWait(ctx context.Context) bool {
	timer := time.NewTimer(5 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// Do not expose a partial oversized payload. At most 4 MiB + one overflow
// byte are held per transfer, and none is persisted or logged.
func relaySelection(ctx context.Context, in, out int) bool {
	buf := make([]byte, maxSelectionBytes+1)
	n := 0
	for ctx.Err() == nil {
		got, e := syscall.Read(in, buf[n:])
		if got > 0 {
			n += got
			if n > maxSelectionBytes {
				return false
			}
		}
		if e == syscall.EINTR {
			continue
		}
		if e == syscall.EAGAIN {
			if !selectionWait(ctx) {
				return false
			}
			continue
		}
		if e != nil {
			return false
		}
		if got == 0 {
			break
		}
	}
	if ctx.Err() != nil {
		return false
	}
	off := 0
	for off < n && ctx.Err() == nil {
		wrote, e := syscall.Write(out, buf[off:n])
		if wrote > 0 {
			off += wrote
		}
		if e == syscall.EINTR {
			continue
		}
		if e == syscall.EAGAIN {
			if !selectionWait(ctx) {
				return false
			}
			continue
		}
		if e != nil || wrote == 0 {
			return false
		}
	}
	return off == n && ctx.Err() == nil
}
