package ws

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"time"
)

// R3's browser control barrier is local to the authenticated adapter. The
// manager sees only its existing ordered NGS messages. No RTC capability is
// advertised without a verified peer and ingress.
const ngsBarrierTimeout = 5 * time.Second
const ngsPrivateStart uint16 = 0x8001
const ngsControlQueue = 64 + 8 // snapshot frame ACKs plus bounded control traffic

var ngsLE = binary.LittleEndian

type ngsWindowCut struct {
	revision, frame uint64
	mapped, acked   bool
}

type ngsAttachment struct {
	mu                           sync.Mutex
	changed                      chan struct{}
	epoch, metadata, metadataAck uint64
	offered                      uint32
	allowRTC, rtc, offerSeen     bool
	fence                        uint64
	fenceState                   uint8
	fenceDeadline                time.Time
	attempt                      uint64
	confirmed, snapshot, ready   bool
	windows                      map[uint64]ngsWindowCut
}

func newNGSAttachment() *ngsAttachment {
	return &ngsAttachment{changed: make(chan struct{}), windows: make(map[uint64]ngsWindowCut)}
}

// Select an admitted transport. This is a real, local R3
// decision, never an offer of RTC without an attached peer.
func (a *ngsAttachment) selectTransport(seq uint64) ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.epoch == 0 || a.attempt != 0 {
		return nil, errNativeEnvelope
	}
	var nonce [8]byte
	if _, e := rand.Read(nonce[:]); e != nil {
		return nil, e
	}
	a.attempt = ngsLE.Uint64(nonce[:])
	if a.attempt == 0 {
		return nil, errNativeEnvelope
	}
	b := make([]byte, 43)
	copy(b, "NGS1")
	ngsLE.PutUint16(b[4:], 1)
	ngsLE.PutUint16(b[6:], 31)
	ngsLE.PutUint32(b[12:], 11)
	ngsLE.PutUint64(b[16:], a.epoch)
	ngsLE.PutUint64(b[24:], seq)
	copy(b[32:], nonce[:]) // WS, no media admission, no relay
	a.rtc = a.allowRTC && a.offered&8 != 0
	if a.rtc {
		b[40] = 1
	}
	return b, nil
}
func (a *ngsAttachment) signal() { close(a.changed); a.changed = make(chan struct{}) }
func (a *ngsAttachment) wait(ctx context.Context, timeout time.Duration, pred func() bool) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		a.mu.Lock()
		ok, changed := pred(), a.changed
		a.mu.Unlock()
		if ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return errNativeEnvelope
		case <-changed:
		}
	}
}

// Read only the identity and state fields of the canonical window descriptor.
// The two bounded strings determine the next descriptor boundary; full domain
// validation is still owned by NWC and NGW.
func ngsDescriptor(b []byte) (uint64, ngsWindowCut, int, error) {
	if len(b) < 67 {
		return 0, ngsWindowCut{}, 0, errNativeEnvelope
	}
	id, rev := ngsLE.Uint64(b), ngsLE.Uint64(b[16:])
	state := ngsLE.Uint16(b[61:])
	n := 63
	for i := 0; i < 2; i++ {
		if len(b)-n < 2 {
			return 0, ngsWindowCut{}, 0, errNativeEnvelope
		}
		size := int(ngsLE.Uint16(b[n:]))
		n += 2
		if size > 1024 || len(b)-n < size {
			return 0, ngsWindowCut{}, 0, errNativeEnvelope
		}
		n += size
	}
	if id == 0 || rev == 0 || state&^uint16(31) != 0 {
		return 0, ngsWindowCut{}, 0, errNativeEnvelope
	}
	return id, ngsWindowCut{revision: rev, mapped: state&1 != 0}, n, nil
}

// Must run before sending the metadata/frame, so an immediate browser ACK
// cannot race registration. The caller waits for metadata ACK without holding
// the lock or reading another private frame into memory.
func (a *ngsAttachment) server(b []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	t, epoch, seq := ngsLE.Uint16(b[6:]), ngsLE.Uint64(b[16:]), ngsLE.Uint64(b[24:])
	p := b[32:]
	if t == 2 {
		if a.epoch != 0 || ngsLE.Uint16(p) != 1 || ngsLE.Uint16(p[2:]) != 0 {
			return errNativeEnvelope
		}
		caps := ngsLE.Uint32(p[4:])
		if caps&1 == 0 || caps&^uint32(117) != 0 || caps&^a.offered != 0 {
			return errNativeEnvelope
		}
		a.epoch = epoch
		return nil
	}
	if a.epoch == 0 || epoch != a.epoch {
		return errNativeEnvelope
	}
	if !a.confirmed {
		return errNativeEnvelope
	}
	switch t {
	case 16:
		if a.snapshot {
			return errNativeEnvelope
		}
		count := int(ngsLE.Uint16(p))
		p = p[2:]
		if count > 64 {
			return errNativeEnvelope
		}
		for i := 0; i < count; i++ {
			id, w, n, e := ngsDescriptor(p)
			if e != nil {
				return e
			}
			if _, ok := a.windows[id]; ok {
				return errNativeEnvelope
			}
			a.windows[id] = w
			p = p[n:]
		}
		if len(p) != 0 {
			return errNativeEnvelope
		}
		a.snapshot = true
		a.metadata = seq
	case 17, 18:
		if !a.ready {
			return errNativeEnvelope
		}
		id, w, n, e := ngsDescriptor(p)
		if e != nil || n != len(p) {
			return errNativeEnvelope
		}
		old, ok := a.windows[id]
		if (t == 17 && ok) || (t == 18 && !ok) || len(a.windows) >= 64 && !ok || ok && w.revision < old.revision {
			return errNativeEnvelope
		}
		if ok && w.revision == old.revision {
			w.frame, w.acked = old.frame, old.acked
		}
		a.windows[id] = w
		a.metadata = seq
	case 19:
		if !a.ready {
			return errNativeEnvelope
		}
		id := ngsLE.Uint64(p)
		if _, ok := a.windows[id]; !ok {
			return errNativeEnvelope
		}
		delete(a.windows, id)
	case 20, 21:
		id, rev, frame := ngsLE.Uint64(p), ngsLE.Uint64(p[8:]), ngsLE.Uint64(p[16:])
		w, ok := a.windows[id]
		if !a.snapshot || !ok || rev != w.revision || frame <= w.frame || a.metadata != a.metadataAck || (!a.ready && t != 20) {
			return errNativeEnvelope
		}
		w.frame, w.acked = frame, false
		a.windows[id] = w
	case 28:
		if !a.snapshot || a.ready {
			return errNativeEnvelope
		}
	}
	return nil
}
func (a *ngsAttachment) initialAcknowledged() bool {
	if !a.snapshot || a.metadata != a.metadataAck {
		return false
	}
	for _, w := range a.windows {
		if w.mapped && !w.acked {
			return false
		}
	}
	return true
}

// Consume browser-local ACKs; validate epoch and current frame before allowing
// the initial readiness barrier to open. Stale frame ACKs are harmless but
// never advance readiness. Input is disabled until the fresh snapshot cut.
func (a *ngsAttachment) client(b []byte) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t := ngsLE.Uint16(b[6:])
	p := b[32:]
	if t == 1 {
		if ngsLE.Uint16(p) != 1 || ngsLE.Uint16(p[2:]) != 1 {
			return false, errNativeEnvelope
		}
		caps := ngsLE.Uint32(p[4:])
		if caps&1 == 0 || caps&^uint32(127) != 0 || (caps&32 != 0) != (len(p) == 20) {
			return false, errNativeEnvelope
		}
		a.offered = caps & 117
		if a.allowRTC {
			a.offered |= caps & 8
		}
		ngsLE.PutUint32(p[4:], a.offered&117)
		return true, nil
	}
	if a.epoch == 0 || ngsLE.Uint64(b[16:]) != a.epoch {
		return false, errNativeEnvelope
	}
	if t == 32 {
		if a.attempt == 0 || a.confirmed || ngsLE.Uint64(p) != a.attempt || (p[8] == 1) != a.rtc || p[8] > 1 || p[9] != 0 {
			return false, errNativeEnvelope
		}
		a.confirmed = true
		a.signal()
		return false, nil
	}
	if !a.confirmed {
		return false, errNativeEnvelope
	}
	switch t {
	case 33:
		seq := ngsLE.Uint64(p)
		if seq == 0 || seq > a.metadata || (seq > a.metadataAck && seq != a.metadata) {
			return false, errNativeEnvelope
		}
		if seq == a.metadata && seq != a.metadataAck {
			a.metadataAck = seq
			a.signal()
		}
		return false, nil
	case 22:
		id, rev, frame := ngsLE.Uint64(p), ngsLE.Uint64(p[8:]), ngsLE.Uint64(p[16:])
		w, ok := a.windows[id]
		if id == 0 || rev == 0 || frame == 0 {
			return false, errNativeEnvelope
		}
		if !ok || rev < w.revision || frame < w.frame {
			return false, nil
		}
		if rev != w.revision || frame != w.frame {
			return false, errNativeEnvelope
		}
		if w.acked {
			return false, nil
		}
		w.acked = true
		a.windows[id] = w
		a.signal()
	case 38:
		if !a.ready || a.offered&32 == 0 || a.fenceState != 0 {
			return false, errNativeEnvelope
		}
	case 24, 25, 27:
		if !a.ready {
			return false, errNativeEnvelope
		}
	case 26:
		// Initial frames are full; a resync during the initial barrier must use a
		// fresh attachment rather than deadlocking the paused private reader.
		if !a.ready {
			return false, errNativeEnvelope
		}
	}
	return true, nil
}

// bridgeNGSAttachment is the shared browser-facing WS transport adapter. It
// keeps independent browser/private sequence spaces even in WS mode, strips
// local metadata ACKs, and never forwards browser signaling to the manager.
// Only the already authenticated and pinned caller may enter this function.
func bridgeNGSAttachment(ctx context.Context, c *Conn, p net.Conn) error {
	return bridgeNGSWithPeer(ctx, c, p, nil)
}

func bridgeNGSWithPeer(ctx context.Context, c *Conn, p net.Conn, peer ngsPeer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	a := newNGSAttachment()
	a.allowRTC = peer != nil
	done := make(chan error, 4)
	q := make(chan []byte, ngsControlQueue)
	browser := make(chan []byte, 1)
	var rtcInput <-chan []byte
	var rtcFailed <-chan struct{}
	if peer != nil {
		rtcInput = peer.Input()
		rtcFailed = peer.Failed()
		defer peer.Close()
	}
	// One writer lock also owns the WS sequence. Metadata is registered before
	// a write, and all private and RTC sequence spaces remain independent.
	var wsMu sync.Mutex
	var wsSeq uint64
	emit := func(t uint16, payload []byte) error {
		wsMu.Lock()
		defer wsMu.Unlock()
		if wsSeq == ^uint64(0) {
			return errNativeEnvelope
		}
		wsSeq++
		return c.WriteBinary(ngsMessage(t, a.epoch, wsSeq, payload))
	}
	go func() {
		for {
			b, e := c.ReadBinary()
			if e != nil {
				done <- e
				return
			}
			select {
			case browser <- b:
			case <-ctx.Done():
				done <- ctx.Err()
				return
			}
		}
	}()
	go func() {
		var browserSeq, privateSeq, inputSeq uint64
		hello := false
		forward := func(b []byte) error {
			if ngsLE.Uint16(b[6:]) != 1 {
				if privateSeq == ^uint64(0) {
					return errNativeEnvelope
				}
				privateSeq++
				ngsLE.PutUint64(b[24:], privateSeq)
			}
			select {
			case q <- b:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			default:
				return errNativeEnvelope
			}
		}
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		handle := func(b []byte, rtc bool) error {
			if rtc {
				a.mu.Lock()
				active := a.rtc && a.confirmed && a.ready
				epoch := a.epoch
				fenced := a.fenceState != 0
				a.mu.Unlock()
				if !active || fenced || inputSeq == ^uint64(0) {
					return errNGSRTC
				}
				inputSeq++
				var e error
				b, e = ngsRTCInput(b, epoch, inputSeq)
				if e != nil {
					return errNGSRTC
				}
				t := ngsLE.Uint16(b[6:])
				if t == 35 {
					fence := ngsLE.Uint64(b[32:])
					a.mu.Lock()
					if fence <= a.fence {
						a.mu.Unlock()
						return errNGSRTC
					}
					a.fence = fence
					a.fenceState = 1
					a.fenceDeadline = time.Now().Add(5 * time.Second)
					a.mu.Unlock()
					ngsLE.PutUint16(b[6:], ngsPrivateFence)
					return forward(b)
				}
				ok, e := a.client(b)
				if e != nil || !ok {
					return errNGSRTC
				}
				return forward(b)
			}
			if len(b) < 32 {
				return errNativeEnvelope
			}
			t := ngsLE.Uint16(b[6:])
			seq := ngsLE.Uint64(b[24:])
			n := len(b) - 32
			switch t {
			case 29, 32, 33:
				if string(b[:4]) != "NGS1" || ngsLE.Uint16(b[4:]) != 1 || ngsLE.Uint32(b[8:]) != 0 || ngsLE.Uint32(b[12:]) != uint32(n) || ngsLE.Uint64(b[16:]) == 0 || seq == 0 {
					return errNativeEnvelope
				}
				if (t == 29 && (n < 13 || n > 49164 || ngsLE.Uint32(b[40:]) != uint32(n-12))) || (t == 32 && n != 10) || (t == 33 && n != 8) {
					return errNativeEnvelope
				}
			default:
				expected, e := nativeEnvelopeHeader(b[:32], "nelvi-ngs-v1", true)
				if e != nil || expected != n {
					return errNativeEnvelope
				}
			}
			if !hello {
				if t != 1 {
					return errNativeEnvelope
				}
				hello = true
			} else {
				if t == 1 || browserSeq == ^uint64(0) || seq != browserSeq+1 {
					return errNativeEnvelope
				}
				browserSeq = seq
			}
			if t == 29 {
				a.mu.Lock()
				valid := a.rtc && !a.confirmed && !a.offerSeen && ngsLE.Uint64(b[16:]) == a.epoch && ngsLE.Uint64(b[32:]) == a.attempt
				if valid {
					a.offerSeen = true
				}
				a.mu.Unlock()
				if !valid {
					return errNativeEnvelope
				}
				sdp, e := peer.Answer(ctx, string(b[44:]))
				if e != nil {
					return errNGSRTC
				}
				payload := ngsLE.AppendUint64(nil, ngsLE.Uint64(b[32:]))
				payload = ngsLE.AppendUint32(payload, uint32(len(sdp)))
				payload = append(payload, sdp...)
				return emit(30, payload)
			}
			a.mu.Lock()
			mode := a.rtc
			offer := a.offerSeen
			a.mu.Unlock()
			if t == 32 && mode {
				if !offer {
					return errNativeEnvelope
				}
				deadline := time.NewTimer(10 * time.Second)
				defer deadline.Stop()
				for !peer.Ready() {
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-rtcFailed:
						return errNGSRTC
					case <-deadline.C:
						return errNGSRTC
					case <-time.After(5 * time.Millisecond):
					}
				}
			}
			if mode && t == 24 {
				return errNGSRTC
			}
			ok, e := a.client(b)
			if e != nil {
				return e
			}
			if t == 32 {
				if privateSeq != 0 {
					return errNativeEnvelope
				}
				ngsLE.PutUint16(b[6:], ngsPrivateStart)
				b[40] = 0 // private hop remains ordered and transport-neutral
				ok = true
			}
			if mode && (t == 25 || t == 27) {
				a.mu.Lock()
				if a.fenceState != 2 || time.Now().After(a.fenceDeadline) {
					a.mu.Unlock()
					return errNGSRTC
				}
				fence := a.fence
				a.fenceState = 3
				a.fenceDeadline = time.Now().Add(5 * time.Second)
				a.mu.Unlock()
				payload := ngsLE.AppendUint64(nil, fence)
				payload = ngsLE.AppendUint16(payload, t)
				payload = append(payload, b[32:]...)
				b = ngsMessage(ngsPrivateControl, a.epoch, 0, payload)
			}
			if !ok {
				return nil
			}
			return forward(b)
		}
		for {
			select {
			case <-ctx.Done():
				done <- ctx.Err()
				return
			case <-rtcFailed:
				a.mu.Lock()
				selected := a.rtc
				a.mu.Unlock()
				if selected {
					done <- errNGSRTC
					return
				}
				rtcFailed = nil
			case <-ticker.C:
				a.mu.Lock()
				expired := a.fenceState != 0 && time.Now().After(a.fenceDeadline)
				a.mu.Unlock()
				if expired {
					done <- errNGSRTC
					return
				}
			case b := <-browser:
				if e := handle(b, false); e != nil {
					done <- e
					return
				}
			case b := <-rtcInput:
				if e := handle(b, true); e != nil {
					done <- e
					return
				}
			}
		}
	}()
	go func() {
		for {
			select {
			case <-ctx.Done():
				done <- ctx.Err()
				return
			case b := <-q:
				_ = p.SetWriteDeadline(time.Now().Add(ngsBarrierTimeout))
				n, e := p.Write(b)
				if e == nil && n != len(b) {
					e = io.ErrShortWrite
				}
				if e != nil {
					done <- e
					return
				}
			}
		}
	}()
	go func() {
		var seq, fullSeq, damageSeq uint64
		run := func() error {
			for {
				var h [32]byte
				_ = p.SetReadDeadline(time.Now().Add(30 * time.Second))
				if _, e := io.ReadFull(p, h[:]); e != nil {
					return e
				}
				t := ngsLE.Uint16(h[6:])
				n, e := nativeEnvelopeHeader(h[:], "nelvi-ngs-v1", false)
				if t == ngsPrivateFenced || t == ngsPrivateApplied {
					n = 8
					if t == ngsPrivateApplied {
						n = 9
					}
					if string(h[:4]) != "NGS1" || ngsLE.Uint16(h[4:]) != 1 || ngsLE.Uint32(h[8:]) != 0 || ngsLE.Uint32(h[12:]) != uint32(n) || ngsLE.Uint64(h[16:]) != a.epoch {
						return errNativeEnvelope
					}
					e = nil
				}
				if e != nil || seq == ^uint64(0) || ngsLE.Uint64(h[24:]) != seq+1 {
					return errNativeEnvelope
				}
				seq++
				b := make([]byte, 32+n)
				copy(b, h[:])
				if _, e = io.ReadFull(p, b[32:]); e != nil {
					return e
				}
				a.mu.Lock()
				mode := a.rtc
				a.mu.Unlock()
				if t == ngsPrivateFenced || t == ngsPrivateApplied {
					a.mu.Lock()
					fence := ngsLE.Uint64(b[32:])
					valid := mode && a.ready && fence == a.fence && !time.Now().After(a.fenceDeadline)
					typ := uint16(36)
					if t == ngsPrivateFenced {
						valid = valid && a.fenceState == 1
						if valid {
							a.fenceState = 2
							a.fenceDeadline = time.Now().Add(5 * time.Second)
						}
					} else {
						typ = 37
						valid = valid && a.fenceState == 3 && b[40] <= 1
						if valid {
							a.fenceState = 0
						}
					}
					a.mu.Unlock()
					if !valid {
						return errNGSRTC
					}
					if e = emit(typ, b[32:]); e != nil {
						return e
					}
					continue
				}
				if mode && (t == 20 || t == 21) {
					if t == 20 {
						if fullSeq == ^uint64(0) {
							return errNGSRTC
						}
						fullSeq++
						ngsLE.PutUint64(b[24:], fullSeq)
					} else {
						if damageSeq == ^uint64(0) {
							return errNGSRTC
						}
						damageSeq++
						ngsLE.PutUint64(b[24:], damageSeq)
					}
					if e = a.server(b); e != nil {
						return e
					}
					if t == 21 {
						notice := append([]byte(nil), b[32:64]...)
						notice = ngsLE.AppendUint64(notice, damageSeq)
						notice = ngsLE.AppendUint32(notice, uint32(len(b)))
						if e = emit(34, notice); e != nil {
							return e
						}
					}
					if e = peer.Send(ctx, t, b); e != nil {
						return errNGSRTC
					}
					continue
				}
				wsMu.Lock()
				if wsSeq == ^uint64(0) {
					wsMu.Unlock()
					return errNativeEnvelope
				}
				wsSeq++
				ngsLE.PutUint64(b[24:], wsSeq)
				e = a.server(b)
				if e != nil {
					wsMu.Unlock()
					return e
				}
				if t == 2 {
					a.mu.Lock()
					if a.allowRTC && a.offered&8 != 0 {
						ngsLE.PutUint32(b[36:], ngsLE.Uint32(b[36:])|8)
					}
					a.mu.Unlock()
				}
				if t == 28 {
					if e = a.wait(ctx, ngsBarrierTimeout, a.initialAcknowledged); e != nil {
						wsMu.Unlock()
						return e
					}
					a.mu.Lock()
					a.ready = true
					a.mu.Unlock()
				}
				e = c.WriteBinary(b)
				if e == nil && t == 2 {
					wsSeq++
					var selection []byte
					selection, e = a.selectTransport(wsSeq)
					if e == nil {
						e = c.WriteBinary(selection)
					}
				}
				wsMu.Unlock()
				if e != nil {
					return e
				}
				if t == 2 {
					if e = a.wait(ctx, 35*time.Second, func() bool { return a.confirmed }); e != nil {
						a.mu.Lock()
						mode = a.rtc
						a.mu.Unlock()
						if mode && ctx.Err() == nil {
							return errNGSRTC
						}
						return e
					}
				}
				if t == 16 || t == 17 || t == 18 {
					if e = a.wait(ctx, ngsBarrierTimeout, func() bool { return a.metadata == a.metadataAck }); e != nil {
						return e
					}
				}
			}
		}
		done <- run()
	}()
	var e error
	received := 0
	select {
	case <-ctx.Done():
		e = ctx.Err()
	case e = <-done:
		received = 1
	}
	allowFallback := ctx.Err() == nil
	cancel()
	_ = p.Close()
	if e == errNGSRTC && allowFallback { // only explicit transport failure; never generic auth/protocol failures
		_ = c.conn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond))
		_ = c.CloseWith(1013, "RTC transport unavailable")
	}
	_ = c.conn.Close()
	if peer != nil {
		peer.Close()
	}
	for received < 4 {
		<-done
		received++
	}
	_ = c.Close()
	return e
}
