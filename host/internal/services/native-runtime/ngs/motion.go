package ngs

import (
	"errors"
	"nelvi.host/internal/services/native-runtime/common"
	"sync/atomic"
)

const Motion uint32 = 64
const maxMotionPacket = 512 << 10
const motionStorage = 32 << 20

var errMotion = errors.New("NGS motion codec unavailable or unsuitable")
var motionDisabledAtStartup atomic.Bool

type motionEncoder interface {
	Encode([]byte, uint32, uint32) ([]byte, bool, error)
	Close()
}
type motionLane struct {
	enc           motionEncoder
	release       func()
	id, rev       uint64
	width, height uint32
}

func (m *motionLane) close() {
	if m.enc != nil {
		m.enc.Close()
		m.enc = nil
	}
	if m.release != nil {
		m.release()
		m.release = nil
	}
	m.id = 0
}
func motionSize(w, h uint32) (uint32, uint32) {
	if w > 1280 {
		h = uint32(uint64(h) * 1280 / uint64(w))
		w = 1280
	}
	if h > 720 {
		w = uint32(uint64(w) * 720 / uint64(h))
		h = 720
	}
	return w &^ 1, h &^ 1
}
func (m *motionLane) send(w *Writer, b *common.Budget, l *common.Lease, p Plan) (sent bool, err error) {
	ew, eh := motionSize(p.Width, p.Height)
	if ew < 64 || eh < 64 {
		return false, nil
	}
	if m.enc == nil || m.id != p.Meta.WindowID || m.rev != p.Meta.Geometry.Revision || m.width != ew || m.height != eh {
		m.close()
		m.release, err = b.ReserveExternal(motionStorage)
		if err != nil {
			return false, nil
		}
		m.enc, err = newMotionEncoder(ew, eh)
		if err != nil {
			m.close()
			return false, nil
		}
		m.id = p.Meta.WindowID
		m.rev = p.Meta.Geometry.Revision
		m.width = ew
		m.height = eh
	}
	n := uint64(p.Width) * uint64(p.Height) * 4
	err = b.WithScratch(n+maxMotionPacket, func(s []byte) error {
		raw := s[:n]
		if _, e := l.ReadAt(raw, 0); e != nil {
			return e
		}
		for i := 3; i < len(raw); i += 4 {
			if raw[i] != 255 {
				return errMotion
			}
		}
		packet, key, e := m.enc.Encode(raw, p.Width, p.Height)
		if e != nil {
			return e
		}
		if len(packet) == 0 || len(packet) > maxMotionPacket {
			return errMotion
		}
		h := le.AppendUint64(nil, p.Meta.WindowID)
		h = le.AppendUint64(h, p.Meta.Geometry.Revision)
		h = le.AppendUint64(h, p.WireID)
		h = le.AppendUint32(h, p.Width)
		h = le.AppendUint32(h, p.Height)
		h = append(h, 4)
		h = le.AppendUint32(h, uint32(len(packet)+5))
		if key {
			h = append(h, 1)
		} else {
			h = append(h, 0)
		}
		h = le.AppendUint16(h, uint16(ew))
		h = le.AppendUint16(h, uint16(eh))
		sent = true
		if e = w.header(FrameFull, uint32(len(h)+len(packet))); e != nil {
			return e
		}
		if e = writeExact(w.w, h); e != nil {
			return e
		}
		return writeExact(w.w, packet)
	})
	if !sent {
		m.close()
		return false, nil
	}
	return sent, err
}

// ProbeMotionEncoder exercises the same factory and encoding path used by
// negotiated motion. A missing or unsuitable encoder is never a graphics
// startup failure. The compositor performs this once before accepting peers.
func ProbeMotionEncoder() error {
	e, err := newMotionEncoder(64, 64)
	if err != nil {
		return err
	}
	defer e.Close()
	raw := make([]byte, 64*64*4)
	for i := 3; i < len(raw); i += 4 {
		raw[i] = 255
	}
	packet, key, err := e.Encode(raw, 64, 64)
	if err != nil || len(packet) == 0 || !key || packet[0]&1 != 0 {
		return errMotion
	}
	return nil
}

// DisableMotion affects only this release-owned compositor process, before
// its first peer is admitted; all mandatory lossless encodings remain enabled.
func DisableMotion() { motionDisabledAtStartup.Store(true) }
