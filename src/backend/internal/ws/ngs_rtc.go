package ws

import (
	"context"
	"errors"
	"time"
)

const (
	ngsPrivateFence   uint16 = 0x8002
	ngsPrivateFenced  uint16 = 0x8003
	ngsPrivateControl uint16 = 0x8004
	ngsPrivateApplied uint16 = 0x8005
	ngsRTCChunk              = 16352
)

var errNGSRTC = errors.New("native RTC transport failed")

// The peer belongs to one admitted attachment. No browser SDP or candidate
// data crosses into the native manager. The ordinary product route never
// constructs a peer until its independently verified ingress is implemented.
type ngsPeer interface {
	Answer(context.Context, string) (string, error)
	Ready() bool
	Send(context.Context, uint16, []byte) error
	Input() <-chan []byte
	Failed() <-chan struct{}
	Close()
}

func ngsMessage(t uint16, epoch, seq uint64, p []byte) []byte {
	b := make([]byte, 32+len(p))
	copy(b, "NGS1")
	ngsLE.PutUint16(b[4:], 1)
	ngsLE.PutUint16(b[6:], t)
	ngsLE.PutUint32(b[12:], uint32(len(p)))
	ngsLE.PutUint64(b[16:], epoch)
	ngsLE.PutUint64(b[24:], seq)
	copy(b[32:], p)
	return b
}

// One reliable, strictly contiguous input transfer. Current wire commands
// all fit in a single NGC1 chunk; no unbounded fragment accumulation.
func ngsRTCInput(b []byte, epoch, seq uint64) ([]byte, error) {
	if len(b) < 64 || len(b) > 16384 || string(b[:4]) != "NGC1" || ngsLE.Uint64(b[4:]) != epoch || ngsLE.Uint64(b[12:]) != seq || ngsLE.Uint32(b[20:]) != uint32(len(b)-32) || ngsLE.Uint32(b[24:]) != 0 || ngsLE.Uint32(b[28:]) != uint32(len(b)-32) {
		return nil, errNativeEnvelope
	}
	p := b[32:]
	t := ngsLE.Uint16(p[6:])
	if string(p[:4]) != "NGS1" || ngsLE.Uint16(p[4:]) != 1 || ngsLE.Uint32(p[8:]) != 0 || ngsLE.Uint32(p[12:]) != uint32(len(p)-32) || ngsLE.Uint64(p[16:]) != epoch || ngsLE.Uint64(p[24:]) != seq {
		return nil, errNativeEnvelope
	}
	if t == 35 {
		if len(p) != 40 || ngsLE.Uint64(p[32:]) == 0 {
			return nil, errNativeEnvelope
		}
	} else if t == 24 {
		n, e := nativeEnvelopeHeader(p[:32], "nelvi-ngs-v1", true)
		if e != nil || n != len(p)-32 {
			return nil, errNativeEnvelope
		}
	} else {
		return nil, errNativeEnvelope
	}
	return p, nil
}

func ngsFragments(ctx context.Context, b []byte, emit func(context.Context, []byte) error) error {
	if len(b) < 32 || len(b) > 32+(32<<20) {
		return errNativeEnvelope
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for offset := 0; offset < len(b); offset += ngsRTCChunk {
		if e := ctx.Err(); e != nil {
			return e
		}
		n := min(ngsRTCChunk, len(b)-offset)
		chunk := make([]byte, 32+n)
		copy(chunk, "NGC1")
		copy(chunk[4:20], b[16:32])
		ngsLE.PutUint32(chunk[20:], uint32(len(b)))
		ngsLE.PutUint32(chunk[24:], uint32(offset))
		ngsLE.PutUint32(chunk[28:], uint32(n))
		copy(chunk[32:], b[offset:offset+n])
		if e := emit(ctx, chunk); e != nil {
			return e
		}
	}
	return nil
}
