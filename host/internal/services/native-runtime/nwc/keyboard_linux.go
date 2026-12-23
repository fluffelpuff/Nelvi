//go:build linux

package nwc

import (
	"os"
	"runtime"
	"sort"
	"syscall"
	"unsafe"
)

// Only the explicitly enabled, header-checked XKB build installs this factory.
// A build without it never advertises or admits a keyboard.
type keyboardEngine interface {
	keymap() []byte
	valid(uint32) bool
	update(uint32, bool)
	modifiers() [4]uint32
	close()
}

var newKeyboardEngine func(string) (keyboardEngine, error)

// A fresh sealed anonymous file per event prevents a guest changing the keymap
// used by another resource. No writable filesystem path or host clipboard.
func keymapFile(data []byte) (*os.File, error) {
	if len(data) == 0 || len(data) > 1<<20 || data[len(data)-1] != 0 {
		return nil, ErrInput
	}
	var nr uintptr
	switch runtime.GOARCH {
	case "amd64":
		nr = 319
	case "arm64":
		nr = 279
	default:
		return nil, ErrInput
	}
	name := []byte("nelvi-xkb\x00")
	fd, _, errno := syscall.Syscall(nr, uintptr(unsafe.Pointer(&name[0])), 3, 0) // MFD_CLOEXEC|MFD_ALLOW_SEALING
	runtime.KeepAlive(name)
	if errno != 0 {
		return nil, errno
	}
	f := os.NewFile(fd, "nelvi-xkb")
	if f == nil {
		_ = syscall.Close(int(fd))
		return nil, ErrInput
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return nil, err
	}
	if _, _, errno = syscall.Syscall(syscall.SYS_FCNTL, fd, 1033, 15); errno != 0 {
		_ = f.Close()
		return nil, errno
	} // seal write, grow, shrink, seals
	if _, err := f.Seek(0, 0); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func (c *CoreClient) keyboardBound(id uint32) error {
	k := c.session.keyboard
	if k == nil {
		return ErrInput
	}
	data := k.keymap()
	f, e := keymapFile(data)
	if e != nil {
		return e
	}
	defer f.Close()
	if e = c.d.sendEvent(id, "keymap", pointerWords(1, uint32(len(data))), []*os.File{f}); e != nil {
		return e
	}
	obj, _ := c.d.objects.Object(id)
	if obj.Version >= 4 {
		if e = c.d.sendEvent(id, "repeat_info", pointerWords(25, 600), nil); e != nil {
			return e
		}
	}
	c.keyboards[id] = true
	p := &c.session.seat
	if p.client == c && p.keyFocus != nil {
		return p.keyboardEnter(id)
	}
	return nil
}
func (p *inputSeat) keyboardIDs() []uint32 {
	if p.client == nil {
		return nil
	}
	ids := make([]uint32, 0, len(p.client.keyboards))
	for id := range p.client.keyboards {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}
func (p *inputSeat) keyboardEmit(name string, body []byte) error {
	for _, id := range p.keyboardIDs() {
		if e := p.client.d.sendEvent(id, name, body, nil); e != nil {
			return e
		}
	}
	return nil
}
func (p *inputSeat) keyList() []uint32 {
	keys := make([]uint32, 0, len(p.keys))
	for k := range p.keys {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	return keys
}
func (p *inputSeat) modifierBody(serial uint32) []byte {
	m := p.client.session.keyboard.modifiers()
	return pointerWords(serial, m[0], m[1], m[2], m[3])
}
func (p *inputSeat) keyboardEnter(id uint32) error {
	serial := p.client.nextSerial()
	keys := p.keyList()
	b := pointerWords(serial, p.keyFocus.id, uint32(len(keys)*4))
	b = append(b, pointerWords(keys...)...)
	if e := p.client.d.sendEvent(id, "enter", b, nil); e != nil {
		return e
	}
	return p.client.d.sendEvent(id, "modifiers", p.modifierBody(serial), nil)
}
func (p *inputSeat) releaseKeys() error {
	if p.client == nil || p.client.session.keyboard == nil {
		p.keys = nil
		return nil
	}
	k := p.client.session.keyboard
	var first error
	valid := p.keyFocus != nil && p.client.surfaces[p.keyFocus.id] == p.keyFocus
	for _, key := range p.keyList() {
		k.update(key, false)
		if valid {
			if e := p.keyboardEmit("key", pointerWords(p.client.nextSerial(), p.time(), key, 0)); first == nil {
				first = e
			}
		}
	}
	p.keys = nil
	if valid {
		if e := p.keyboardEmit("modifiers", p.modifierBody(p.client.nextSerial())); first == nil {
			first = e
		}
	}
	return first
}
func (p *inputSeat) leaveKeyboard() error {
	e := p.releaseKeys()
	if p.keyFocus != nil && p.client != nil && p.client.surfaces[p.keyFocus.id] == p.keyFocus {
		if q := p.keyboardEmit("leave", pointerWords(p.client.nextSerial(), p.keyFocus.id)); e == nil {
			e = q
		}
	}
	p.keyFocus = nil
	return e
}
func (p *inputSeat) reconcileKeyboard() error {
	if p.client == nil || p.client.session.keyboard == nil {
		return nil
	}
	target := p.root
	if target == nil || target.windowID == 0 || !target.outputVisible() {
		target = nil
	}
	for grab := p.grab; grab != nil; grab = grab.parent.popup {
		if !grab.dismissed && grab.surface.outputVisible() {
			target = grab.surface
			break
		}
	}
	if target == nil {
		_ = p.client.session.selection.setFocus(nil)
	}
	if target == p.keyFocus {
		return nil
	}
	p.selectionSerial = 0
	if e := p.leaveKeyboard(); e != nil {
		return e
	}
	p.keyFocus = target
	if target != nil {
		if e := p.client.session.selection.setFocus(p.client); e != nil {
			return e
		}
	} else {
		_ = p.client.session.selection.setFocus(nil)
	}
	if target != nil {
		for _, id := range p.keyboardIDs() {
			if e := p.keyboardEnter(id); e != nil {
				return e
			}
		}
	}
	return nil
}
func (s *surfaceSession) keyboardKey(epoch, wid, rev uint64, key uint32, down bool) error {
	s.events.Lock()
	defer s.events.Unlock()
	c, r, e := s.pointerWindow(epoch, wid, rev)
	if e != nil {
		return e
	}
	p := &s.seat
	k := s.keyboard
	if k == nil || p.client != c || p.root != r || p.revision != rev || p.keyFocus == nil || !p.keyFocus.outputVisible() || len(c.keyboards) == 0 || !k.valid(key) || p.keys[key] == down {
		return ErrInput
	}
	if down && len(p.keys) >= 256 {
		return ErrInput
	}
	if p.keys == nil {
		p.keys = map[uint32]bool{}
	}
	before := k.modifiers()
	k.update(key, down)
	state := uint32(0)
	if down {
		state = 1
		p.keys[key] = true
	} else {
		delete(p.keys, key)
	}
	serial := c.nextSerial()
	if e = p.keyboardEmit("key", pointerWords(serial, p.time(), key, state)); e != nil {
		return e
	}
	if before != k.modifiers() {
		if e = p.keyboardEmit("modifiers", p.modifierBody(serial)); e != nil {
			return e
		}
	}
	if down {
		p.recordInputSerial(c, p.keyFocus, serial)
	}
	return nil
}

// ProbeKeyboard exercises the canonical XKB engine and guest-owned keymap
// data, without opening a Wayland socket or accepting a client.
func ProbeKeyboard() error {
	if newKeyboardEngine == nil {
		return ErrInput
	}
	for _, layout := range []string{"us", "de"} {
		k, err := newKeyboardEngine(layout)
		if err != nil {
			return err
		}
		data := k.keymap()
		valid := len(data) > 0 && len(data) <= 1<<20 && data[len(data)-1] == 0
		k.close()
		if !valid {
			return ErrInput
		}
	}
	return nil
}
