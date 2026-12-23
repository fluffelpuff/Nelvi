package ws

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"time"
)

var errNativeEnvelope = errors.New("malformed native envelope")

const nativeHeader = 32

// nativeEnvelopeHeader validates the native private hop's structural contract
// before payload allocation. Domain authorization and decoding stay at their
// existing owners. Browser-only signaling must never be transparently bridged.
func nativeEnvelopeHeader(h []byte, protocol string, fromClient bool) (int, error) {
	if len(h) != nativeHeader {
		return 0, errNativeEnvelope
	}
	magic := "NGS1"
	max := uint32(32 << 20)
	if protocol == "nelvi-nms-v1" {
		magic = "NMS1"
		max = 8192
	} else if protocol != "nelvi-ngs-v1" {
		return 0, errNativeEnvelope
	}
	if fromClient && magic == "NGS1" {
		max = 65536 - nativeHeader
	}
	le := binary.LittleEndian
	t, n, epoch, seq := le.Uint16(h[6:]), le.Uint32(h[12:]), le.Uint64(h[16:]), le.Uint64(h[24:])
	if string(h[:4]) != magic || le.Uint16(h[4:]) != 1 || le.Uint32(h[8:]) != 0 || n > max {
		return 0, errNativeEnvelope
	}
	valid := false
	switch t {
	case 1:
		valid = fromClient && (n == 8 || (magic == "NGS1" && n == 20)) && epoch == 0 && seq == 0
	case 2:
		valid = !fromClient && n == 8 && epoch != 0 && seq == 1
	case 3:
		valid = !fromClient && n >= 4 && n <= 4100
	case 4, 5:
		valid = n == 8
	default:
		if magic == "NGS1" {
			if fromClient {
				switch t {
				case 22:
					valid = n == 24
				case 24:
					valid = n >= 17 && n <= 29
				case 25:
					valid = n == 28
				case 26:
					valid = n == 8
				case 27:
					valid = n == 9
				case 38:
					valid = n == 12
				}
			} else {
				switch t {
				case 16:
					valid = n >= 2 && n <= 64*(63+2048+4)+2
				case 17, 18:
					valid = n >= 67 && n <= 67+2048
				case 19:
					valid = n == 8
				case 20:
					valid = n >= 41
				case 21:
					valid = n >= 59
				case 23:
					valid = n >= 21 && n <= 21+128*128*4
				case 28:
					valid = n == 0
				}
			}
		} else {
			if fromClient {
				switch t {
				case 18:
					valid = n == 0
				case 20, 22:
					valid = n == 8
				case 21:
					valid = n == 1936
				}
			} else {
				switch t {
				case 16:
					valid = n == 8
				case 17:
					valid = n == 3848 || (n >= 9 && n <= 1283)
				case 19:
					valid = n == 11
				case 23:
					valid = n == 9
				}
			}
		}
	}
	if !valid || t != 1 && (epoch == 0 || seq == 0) {
		return 0, errNativeEnvelope
	}
	return int(n), nil
}

// BridgeNativeEnvelopes preserves exactly one private envelope per binary WS
// message. It is an internal adapter for the PCM/ordered graphics workstand,
// with the NGS browser control barrier in bridgeNGSAttachment. No RFB downgrade.
// The caller must pass the already pinned and admitted full-duplex private hop.
func BridgeNativeEnvelopes(ctx context.Context, conn *Conn, private net.Conn) error {
	if ctx == nil || conn == nil || private == nil || conn.nativeProtocol == "" {
		return errNativeEnvelope
	}
	if conn.nativeProtocol == "nelvi-ngs-v1" {
		return bridgeNGSAttachment(ctx, conn, private)
	}
	done := make(chan error, 2)
	protocol := conn.nativeProtocol
	go func() {
		for {
			data, e := conn.ReadBinary()
			if e != nil {
				done <- e
				return
			}
			if len(data) < nativeHeader {
				done <- errNativeEnvelope
				return
			}
			n, e := nativeEnvelopeHeader(data[:nativeHeader], protocol, true)
			if e != nil || len(data) != nativeHeader+n {
				done <- errNativeEnvelope
				return
			}
			_ = private.SetWriteDeadline(time.Now().Add(5 * time.Second))
			written, e := private.Write(data)
			if e != nil || written != len(data) {
				if e == nil {
					e = io.ErrShortWrite
				}
				done <- e
				return
			}
		}
	}()
	go func() {
		for {
			var h [nativeHeader]byte
			_ = private.SetReadDeadline(time.Now().Add(30 * time.Second))
			if _, e := io.ReadFull(private, h[:]); e != nil {
				done <- e
				return
			}
			n, e := nativeEnvelopeHeader(h[:], protocol, false)
			if e != nil {
				done <- e
				return
			}
			b := make([]byte, nativeHeader+n)
			copy(b, h[:])
			if _, e = io.ReadFull(private, b[nativeHeader:]); e != nil {
				done <- e
				return
			}
			if e = conn.WriteBinary(b); e != nil {
				done <- e
				return
			}
		}
	}()
	var e error
	received := 0
	select {
	case <-ctx.Done():
		e = ctx.Err()
	case e = <-done:
		received = 1
	}
	// Close underlying sockets immediately rather than waiting on the writer's
	// mutex while cancellation is blocked behind a full kernel send buffer.
	_ = private.Close()
	_ = conn.conn.Close()
	for received < 2 {
		<-done
		received++
	}
	_ = conn.Close()
	return e
}
