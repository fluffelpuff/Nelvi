package ngs

import (
	"compress/zlib"
	"errors"
	"io"
	"nelvi.host/internal/services/native-runtime/common"
)

var errCompressionNotUseful = errors.New("NGS compression exceeds useful size")

// A fixed-size sink ensures the compressor cannot allocate a full second
// frame or emit partial messages. Incompressible data uses mandatory RGBA.
type boundedSink struct {
	data []byte
	n    int
}

func (s *boundedSink) Write(p []byte) (int, error) {
	if len(p) > len(s.data)-s.n {
		return 0, errCompressionNotUseful
	}
	copy(s.data[s.n:], p)
	s.n += len(p)
	return len(p), nil
}

// Encode independent zlib streams for each rectangle. The original framing,
// ACK IDs, epoch, ordering and canonical pixel representation stay intact.
func (w *Writer) tryCompressed(b *common.Budget, l *common.Lease, p Plan) (bool, error) {
	if p.Length < 1024 {
		return false, nil
	}
	limit := min(uint64(p.Length)*7/8, 8<<20)
	sent := false
	// Include bounded zlib working storage and one scanline in budget admission.
	err := b.WithScratch(limit+uint64(p.Width)*4+(1<<20), func(buf []byte) error {
		sink := &boundedSink{data: buf[:limit]}
		row := buf[limit : limit+uint64(p.Width)*4]
		h := le.AppendUint64(nil, p.Meta.WindowID)
		h = le.AppendUint64(h, p.Meta.Geometry.Revision)
		id := p.WireID
		if id == 0 {
			id = p.Meta.FrameID
		}
		h = le.AppendUint64(h, id)
		rects := p.Rects
		t := FrameDamage
		if p.Base == 0 {
			t = FrameFull
			h = le.AppendUint32(h, p.Width)
			h = le.AppendUint32(h, p.Height)
			rects = []common.Rect{{Width: p.Width, Height: p.Height}}
		} else {
			h = le.AppendUint64(h, p.Base)
			h = le.AppendUint16(h, uint16(len(rects)))
		}
		if _, e := sink.Write(h); e != nil {
			return e
		}
		z, e := zlib.NewWriterLevel(sink, zlib.BestSpeed)
		if e != nil {
			return e
		}
		for _, r := range rects {
			if p.Base != 0 {
				h = h[:0]
				for _, v := range []uint32{uint32(r.X), uint32(r.Y), r.Width, r.Height} {
					h = le.AppendUint32(h, v)
				}
				if _, e = sink.Write(h); e != nil {
					return e
				}
			}
			if _, e = sink.Write([]byte{3, 0, 0, 0, 0}); e != nil {
				return e
			}
			start := sink.n
			z.Reset(sink)
			if e = writeRect(z, l, row, p.Width, r); e != nil {
				return e
			}
			if e = z.Close(); e != nil {
				return e
			}
			if uint64(sink.n-start) >= uint64(r.Width)*uint64(r.Height)*4 {
				return errCompressionNotUseful
			}
			le.PutUint32(sink.data[start-4:start], uint32(sink.n-start))
		}
		sent = true
		if e = w.header(t, uint32(sink.n)); e != nil {
			return e
		}
		return writeExact(w.w, sink.data[:sink.n])
	})
	if !sent && (errors.Is(err, common.ErrBudget) || errors.Is(err, errCompressionNotUseful) || errors.Is(err, io.ErrShortWrite)) {
		return false, nil
	}
	return sent, err
}
