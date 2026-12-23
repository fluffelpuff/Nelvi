// Package ngs implements the private ordered NGS v1 stream. Browser signaling
// and manager authentication belong to their existing owning boundaries.
package ngs

import (
	"encoding/binary"
	"errors"
	"io"
	"nelvi.host/internal/services/native-runtime/common"
	"strings"
	"unicode/utf8"
)

const (
	Snapshot uint16 = 16 + iota
	WindowCreate
	WindowUpdate
	WindowDestroy
	FrameFull
	FrameDamage
	FrameAck
	Cursor
	Input
	Resize
	Resync
	WindowAction
	StateReady
)
const (
	RGBA           uint32 = 1
	PNG            uint32 = 2
	Touch          uint32 = 4
	RTC            uint32 = 8
	Zlib           uint32 = 16
	Viewport       uint32 = 32
	OutputGeometry uint16 = 38
)

var le = binary.LittleEndian
var ErrProtocol = common.ErrWire
var ErrControlRejected = errors.New("native graphics: control rejected")

type Window struct {
	ID, Parent   uint64
	Geometry     common.Geometry
	X, Y         int32
	Decoration   uint8
	State        uint16
	Title, AppID string
}

func validText(s string) bool {
	return len(s) <= 1024 && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}
func (w Window) Validate() error {
	if w.ID == 0 || w.Parent == w.ID || w.Decoration > 2 || w.State&^31 != 0 || !validText(w.Title) || !validText(w.AppID) {
		return ErrProtocol
	}
	_, _, _, e := w.Geometry.PhysicalSize()
	return e
}
func (w Window) Append(b []byte) ([]byte, error) {
	if e := w.Validate(); e != nil {
		return nil, e
	}
	g := w.Geometry
	for _, v := range []uint64{w.ID, w.Parent, g.Revision} {
		b = le.AppendUint64(b, v)
	}
	for _, v := range []uint32{uint32(w.X), uint32(w.Y), g.RootWidth, g.RootHeight, g.Scale, uint32(g.Canvas.X), uint32(g.Canvas.Y), g.Canvas.Width, g.Canvas.Height} {
		b = le.AppendUint32(b, v)
	}
	b = append(b, w.Decoration)
	b = le.AppendUint16(b, w.State)
	for _, s := range []string{w.Title, w.AppID} {
		b = le.AppendUint16(b, uint16(len(s)))
		b = append(b, s...)
	}
	return b, nil
}
func EncodeSnapshot(windows []Window) ([]byte, error) {
	if len(windows) > common.MaxWindows {
		return nil, ErrProtocol
	}
	b := le.AppendUint16(nil, uint16(len(windows)))
	seen := map[uint64]bool{0: true}
	for _, w := range windows {
		if seen[w.ID] || !seen[w.Parent] {
			return nil, ErrProtocol
		}
		var e error
		b, e = w.Append(b)
		if e != nil {
			return nil, e
		}
		seen[w.ID] = true
	}
	return b, nil
}

// Command is a strictly decoded C->S private message. Browser-only RTC
// messages and server messages are never accepted on this stream.
type Command struct {
	Type                                    uint16
	Window, Revision, Frame, Request, Nonce uint64
	Kind                                    uint8
	Fence                                   uint64
	X, Y                                    int32
	Code                                    uint16
	Down                                    bool
	TouchID, Width, Height, Scale           uint32
}

func clientLength(t uint16, n uint32) bool {
	switch t {
	case common.NGSPrivateFence:
		return n == 8
	case common.NGSPrivateControl:
		return n == 19 || n == 38
	case common.MessageHello:
		return n == 8 || n == 20
	case OutputGeometry:
		return n == 12
	case common.MessagePing, common.MessagePong, Resync:
		return n == 8
	case FrameAck:
		return n == 24
	case Resize:
		return n == 28
	case WindowAction:
		return n == 9
	case Input:
		return n >= 17 && n <= 29
	default:
		return false
	}
}
func ReadClient(r io.Reader) (common.Header, []byte, error) {
	h, e := common.ReadHeader(r, common.NGS, common.MaxNGSClientMessage-common.HeaderSize)
	if e != nil {
		return h, nil, e
	}
	if !clientLength(h.Type, h.Length) {
		return h, nil, ErrProtocol
	}
	b := make([]byte, h.Length)
	_, e = io.ReadFull(r, b)
	return h, b, e
}
func Hello(b []byte) (uint32, error) {
	if (len(b) != 8 && len(b) != 20) || le.Uint16(b) != 1 || le.Uint16(b[2:]) != 1 {
		return 0, ErrProtocol
	}
	c := le.Uint32(b[4:])
	if c&RGBA == 0 || c&^uint32(127) != 0 || (c&Viewport != 0) != (len(b) == 20) {
		return 0, ErrProtocol
	}
	if c&Viewport != 0 {
		if _, e := DecodeCommand(OutputGeometry, b[8:]); e != nil {
			return 0, e
		}
	}
	allowed := RGBA | Touch | Zlib | Viewport
	if motionAvailable && !motionDisabledAtStartup.Load() {
		allowed |= Motion
	}
	return c & allowed, nil
}
func Welcome(c uint32) []byte {
	b := make([]byte, 8)
	le.PutUint16(b, 1)
	le.PutUint32(b[4:], c)
	return b
}
func DecodeCommand(t uint16, b []byte) (Command, error) {
	c := Command{Type: t}
	bad := func() (Command, error) { return Command{}, ErrProtocol }
	if !clientLength(t, uint32(len(b))) || t == common.MessageHello {
		return bad()
	}
	if t == common.NGSPrivateFence {
		c.Fence = le.Uint64(b)
		if c.Fence == 0 {
			return bad()
		}
		return c, nil
	}
	if t == common.NGSPrivateControl {
		fence, typ := le.Uint64(b), le.Uint16(b[8:])
		if fence == 0 || (typ != Resize && typ != WindowAction) {
			return bad()
		}
		inner, e := DecodeCommand(typ, b[10:])
		if e != nil {
			return bad()
		}
		inner.Fence = fence
		return inner, nil
	}
	if t == common.MessagePing || t == common.MessagePong {
		c.Nonce = le.Uint64(b)
		return c, nil
	}
	if t == OutputGeometry {
		c.Width, c.Height, c.Scale = le.Uint32(b), le.Uint32(b[4:]), le.Uint32(b[8:])
		if !common.ValidPhysicalSize(int(c.Width), int(c.Height)) || c.Scale < common.ScaleUnit || c.Scale > common.MaxScale {
			return bad()
		}
		return c, nil
	}
	c.Window = le.Uint64(b)
	if t == Resync {
		return c, nil
	}
	if c.Window == 0 {
		return bad()
	}
	switch t {
	case FrameAck:
		c.Revision = le.Uint64(b[8:])
		c.Frame = le.Uint64(b[16:])
		if c.Revision == 0 || c.Frame == 0 {
			return bad()
		}
	case Resize:
		c.Request = le.Uint64(b[8:])
		c.Width = le.Uint32(b[16:])
		c.Height = le.Uint32(b[20:])
		c.Scale = le.Uint32(b[24:])
		if c.Request == 0 || c.Width == 0 || c.Height == 0 || c.Scale < 120 || c.Scale > 480 {
			return bad()
		}
	case WindowAction:
		c.Kind = b[8]
		if c.Kind < 1 || c.Kind > 7 {
			return bad()
		}
	case Input:
		c.Revision = le.Uint64(b[8:])
		c.Kind = b[16]
		p := b[17:]
		if c.Revision == 0 {
			return bad()
		}
		switch c.Kind {
		case 1, 3:
			if len(p) != 8 {
				return bad()
			}
			c.X = int32(le.Uint32(p))
			c.Y = int32(le.Uint32(p[4:]))
		case 2, 4:
			if len(p) != 3 || p[2] > 1 {
				return bad()
			}
			c.Code = le.Uint16(p)
			c.Down = p[2] == 1
			if c.Kind == 2 && (c.Code < 272 || c.Code > 276) || c.Kind == 4 && (c.Code < 1 || c.Code > 767) {
				return bad()
			}
		case 5, 6:
			if len(p) != 12 {
				return bad()
			}
			c.TouchID = le.Uint32(p)
			c.X = int32(le.Uint32(p[4:]))
			c.Y = int32(le.Uint32(p[8:]))
		case 7:
			if len(p) != 4 {
				return bad()
			}
			c.TouchID = le.Uint32(p)
		case 8, 9:
			if len(p) != 0 {
				return bad()
			}
		default:
			return bad()
		}
	}
	return c, nil
}
func writeExact(w io.Writer, b []byte) error {
	if len(b) == 0 {
		return nil
	}
	n, e := w.Write(b)
	if e != nil {
		return e
	}
	if n != len(b) {
		return io.ErrShortWrite
	}
	return nil
}

type Writer struct {
	w          io.Writer
	epoch, seq uint64
}

func NewWriter(w io.Writer, epoch uint64) *Writer { return &Writer{w: w, epoch: epoch, seq: 1} }
func (w *Writer) header(t uint16, n uint32) error {
	if w.seq == 0 {
		return ErrProtocol
	}
	h, e := (common.Header{Protocol: common.NGS, Type: t, Length: n, Epoch: w.epoch, Sequence: w.seq}).Marshal()
	if e != nil {
		return e
	}
	if e = writeExact(w.w, h[:]); e != nil {
		return e
	}
	w.seq++
	return nil
}
func (w *Writer) Message(t uint16, b []byte) error {
	if uint64(len(b)) > common.MaxNGSPayload {
		return ErrProtocol
	}
	if e := w.header(t, uint32(len(b))); e != nil {
		return e
	}
	return writeExact(w.w, b)
}
