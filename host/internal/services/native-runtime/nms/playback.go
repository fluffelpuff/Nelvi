// Package nms implements the private NMS1 PCM and Opus playback transport. Admission,
// peer proof, audio device provisioning and microphone authority remain with
// Runtime Manager. This internal path deliberately cannot activate capture.
package nms

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"time"

	"nelvi.host/internal/services/native-runtime/common"
)

const (
	AudioFormat     uint16 = 16
	AudioOut        uint16 = 17
	MicRequest      uint16 = 18
	MicState        uint16 = 19
	MicStart        uint16 = 20
	AudioIn         uint16 = 21
	MicStop         uint16 = 22
	AudioReset      uint16 = 23
	PCMPlayback     uint32 = 1
	PCMFrameSamples        = 960
	PCMOutputBytes         = 3840
	PCMInputBytes          = 1920
)

var le = binary.LittleEndian

// PlaybackSource reads exact, 20 ms stereo PCM frames from an already owned
// private audio pump. A canceled context must interrupt the read. No paths,
// process handles or authority are supplied by the receiver.
type PlaybackSource interface {
	ReadPCM(context.Context, []byte) (uint64, error)
}

func readClient(conn net.Conn) (common.Header, []byte, error) {
	h, e := common.ReadHeader(conn, common.NMS, common.MaxNMSPayload)
	if e != nil {
		return h, nil, e
	}
	switch h.Type {
	case common.MessageHello, common.MessagePing, common.MessagePong, MicStart, MicStop:
		if h.Length != 8 {
			return h, nil, common.ErrWire
		}
	case MicRequest:
		if h.Length != 0 {
			return h, nil, common.ErrWire
		}
	case AudioIn:
		if h.Length != 16+PCMInputBytes {
			return h, nil, common.ErrWire
		}
	default:
		return h, nil, common.ErrWire
	}
	b := make([]byte, h.Length)
	_, e = io.ReadFull(conn, b)
	return h, b, e
}
func exactWrite(w io.Writer, b []byte) error {
	n, e := w.Write(b)
	if e == nil && n != len(b) {
		return io.ErrShortWrite
	}
	return e
}

// ServePlayback consumes the exact already-admitted private connection. PCM or Opus
// playback is negotiated. No audio capture or capability can be enabled by HELLO.
// Closing transport detaches playback, never stops the Native App Container.
func ServePlayback(ctx context.Context, conn net.Conn, epoch uint64, src PlaybackSource) error {
	return servePlayback(ctx, conn, epoch, src, newOpusEncoder)
}

func servePlayback(ctx context.Context, conn net.Conn, epoch uint64, src PlaybackSource, makeOpus func() (opusEncoder, error)) error {
	if conn == nil {
		return common.ErrWire
	}
	defer conn.Close()
	if ctx == nil || epoch == 0 || src == nil {
		return common.ErrWire
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if e := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); e != nil {
		return e
	}
	h, b, e := readClient(conn)
	if e != nil {
		return e
	}
	if h.Type != common.MessageHello || le.Uint16(b) != 1 || le.Uint16(b[2:]) != 1 || le.Uint32(b[4:])&1 == 0 || le.Uint32(b[4:])&^uint32(7) != 0 {
		return common.ErrWire
	}
	codec := PCMPlayback
	var encoder opusEncoder
	if le.Uint32(b[4:])&OpusPlayback != 0 {
		encoder, _ = makeOpus()
		if encoder != nil {
			codec = OpusPlayback
			defer encoder.Close()
		}
	}
	seq := uint64(1)
	send := func(t uint16, p []byte) error {
		if seq == 0 {
			return common.ErrWire
		}
		h, e := (common.Header{Protocol: common.NMS, Type: t, Length: uint32(len(p)), Epoch: epoch, Sequence: seq}).Marshal()
		if e != nil {
			return e
		}
		if e = conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); e != nil {
			return e
		}
		if e = exactWrite(conn, h[:]); e != nil {
			return e
		}
		if e = exactWrite(conn, p); e != nil {
			return e
		}
		seq++
		return nil
	}
	welcome := make([]byte, 8)
	le.PutUint16(welcome, 1)
	le.PutUint32(welcome[4:], PCMPlayback|codec)
	if e = send(common.MessageWelcome, welcome); e != nil {
		return e
	}
	format := le.AppendUint32(nil, 48000)
	format = append(format, 2, byte(codec), 16, 20)
	if e = send(AudioFormat, format); e != nil {
		return e
	}
	ordered, _ := common.NewOrderedSequence(epoch, 1)
	type incoming struct {
		h common.Header
		b []byte
		e error
	}
	input := make(chan incoming)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		for {
			_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
			h, b, e := readClient(conn)
			if e == nil {
				e = ordered.Advance(h)
			}
			select {
			case input <- incoming{h, b, e}:
			case <-ctx.Done():
				return
			}
			if e != nil {
				return
			}
		}
	}()
	type output struct {
		index uint64
		data  [PCMOutputBytes]byte
		e     error
	}
	audio := make(chan output)
	audioDone := make(chan struct{})
	go func() {
		defer close(audioDone)
		for {
			var p output
			p.index, p.e = src.ReadPCM(ctx, p.data[:])
			select {
			case audio <- p:
			case <-ctx.Done():
				return
			}
			if p.e != nil {
				return
			}
		}
	}()
	defer func() { cancel(); _ = conn.Close(); <-readDone; <-audioDone }()
	heart := time.NewTicker(10 * time.Second)
	defer heart.Stop()
	lastPong := time.Now()
	var nonce, next uint64
	var have bool
	var sent [60]time.Time
	count, head := 0, 0
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case v := <-input:
			if v.e != nil {
				return v.e
			}
			switch v.h.Type {
			case common.MessagePing:
				if e = send(common.MessagePong, v.b); e != nil {
					return e
				}
			case common.MessagePong:
				if nonce == 0 || le.Uint64(v.b) != nonce {
					return common.ErrWire
				}
				lastPong = time.Now()
			case MicRequest:
				if e = send(MicState, []byte{3, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0}); e != nil {
					return e
				}
			// The disabled capability is authoritative: no PCM write, grant or source
			// creation can result from any microphone message on this attachment.
			case MicStop:
				if le.Uint64(v.b) == 0 {
					return common.ErrWire
				}
			default:
				return common.ErrWire
			}
		case p := <-audio:
			if p.e != nil {
				return p.e
			}
			if p.index%PCMFrameSamples != 0 || p.index > ^uint64(0)-PCMFrameSamples || (have && p.index < next) {
				return common.ErrWire
			}
			now := time.Now()
			if count == len(sent) && now.Sub(sent[head]) < time.Second {
				return common.ErrWire
			}
			sent[head] = now
			head = (head + 1) % len(sent)
			if count < len(sent) {
				count++
			}
			if (!have && p.index != 0) || (have && p.index != next) {
				reset := le.AppendUint64([]byte{1}, p.index)
				if e = send(AudioReset, reset); e != nil {
					return e
				}
			}
			data := p.data[:]
			if encoder != nil {
				data, e = encoder.Encode(data)
				if e != nil {
					return e
				}
				if len(data) == 0 || len(data) > MaxOpusPacket {
					return common.ErrWire
				}
			}
			payload := make([]byte, 8+len(data))
			le.PutUint64(payload, p.index)
			copy(payload[8:], data)
			if e = send(AudioOut, payload); e != nil {
				return e
			}
			next = p.index + PCMFrameSamples
			have = true
		case now := <-heart.C:
			if now.Sub(lastPong) >= 30*time.Second {
				return common.ErrWire
			}
			nonce++
			if nonce == 0 {
				return common.ErrWire
			}
			if e = send(common.MessagePing, le.AppendUint64(nil, nonce)); e != nil {
				return e
			}
		}
	}
}

// ProbeOpusEncoder is used by the target-image self-test, not as a mandatory
// session gate. Playback continues to negotiate PCM when Opus cannot open.
func ProbeOpusEncoder() error {
	e, err := newOpusEncoder()
	if err != nil {
		return err
	}
	defer e.Close()
	packet, err := e.Encode(make([]byte, PCMOutputBytes))
	if err != nil {
		return err
	}
	if len(packet) == 0 || len(packet) > MaxOpusPacket {
		return common.ErrWire
	}
	return nil
}
