package ngs

import (
	"context"
	"errors"
	"nelvi.host/internal/services/native-runtime/common"
	"net"
	"sort"
	"time"
)

type Image struct {
	Window Window
	Lease  *common.Lease
}

// Source is the existing compositor generation. Capture is an atomic cut of
// its inventory, with independent leases. It must not hold locks during I/O.
type Source interface {
	Capture() ([]Image, error)
	Begin(epoch uint64) error
	End(epoch uint64) error
	Command(epoch uint64, c Command) error
}
type outstanding struct {
	window         Window
	base, pending  *common.Lease
	sent           time.Time
	last           uint64
	wireID, baseID uint64
	force          bool
	started        time.Time
	turnaround     time.Duration
	missedACK      int
	motion         bool
	motionDisabled bool
	motionStreak   int
	motionTime     time.Time
	motionCooldown time.Time
}

// Pace the existing single-outstanding-frame path, not a second frame queue.
// ACK turnaround includes encoding and writing the message. It is not input
// latency. Metadata and cursor updates do not inherit this interval.
func (s *outstanding) interval() time.Duration {
	interval := time.Second / common.MaxFPS
	if s.window.State&16 == 0 {
		interval = time.Second / 15
	}
	if adaptive := s.turnaround * 2; adaptive > interval {
		interval = adaptive
	}
	if interval > 250*time.Millisecond {
		interval = 250 * time.Millisecond
	}
	return interval
}

func (s *outstanding) acknowledged(now time.Time) {
	if s.started.IsZero() {
		return
	}
	d := now.Sub(s.started)
	if d < 0 {
		return
	}
	if s.turnaround == 0 {
		s.turnaround = d
	} else {
		s.turnaround = (s.turnaround*7 + d) / 8
	}
}

func (s *outstanding) clear() {
	if s.base != nil {
		_ = s.base.Release()
		s.base = nil
	}
	if s.pending != nil {
		_ = s.pending.Release()
		s.pending = nil
	}
}
func releaseImages(images []Image) {
	for _, i := range images {
		if i.Lease != nil {
			_ = i.Lease.Release()
		}
	}
}

// Serve runs a single already-authorized private attachment, with its epoch
// assigned by the trusted caller. It owns conn, not the application lifecycle.
// This internal endpoint does not admit connections or replace manager fencing.
func Serve(ctx context.Context, conn net.Conn, epoch uint64, src Source, budget *common.Budget) error {
	if conn == nil {
		return ErrProtocol
	}
	defer conn.Close()
	if ctx == nil || epoch == 0 || src == nil || budget == nil {
		return ErrProtocol
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	gateDeadline := time.Now().Add(35 * time.Second)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	h, b, e := ReadClient(conn)
	if e != nil {
		return e
	}
	if h.Type != common.MessageHello {
		return ErrProtocol
	}
	caps, e := Hello(b)
	if e != nil {
		return e
	}
	w := NewWriter(conn, epoch)
	send := func(t uint16, b []byte) error {
		if e := conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); e != nil {
			return e
		}
		return w.Message(t, b)
	}
	if e = send(common.MessageWelcome, Welcome(caps)); e != nil {
		return e
	}
	// No frame leases, ACK deadlines or input authority during negotiation.
	if e = conn.SetReadDeadline(gateDeadline); e != nil {
		return e
	}
	if e = readStartGate(conn, epoch); e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if !time.Now().Before(gateDeadline) {
		return ErrProtocol
	}
	if e = src.Begin(epoch); e != nil {
		return e
	}
	defer src.End(epoch)
	if caps&Viewport != 0 {
		c, err := DecodeCommand(OutputGeometry, b[8:])
		if err != nil {
			return err
		}
		if err = src.Command(epoch, c); err != nil {
			return err
		}
	}
	seq, _ := common.NewOrderedSequence(epoch, 2)
	type incoming struct {
		cmd Command
		err error
	}
	in := make(chan incoming)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
			h, b, e := ReadClient(conn)
			var c Command
			if e == nil {
				c, e = DecodeCommand(h.Type, b)
			}
			if e == nil {
				e = seq.Advance(h)
			}
			select {
			case in <- incoming{c, e}:
			case <-ctx.Done():
				return
			}
			if e != nil {
				return
			}
		}
	}()
	defer func() { cancel(); _ = conn.Close(); <-done }()
	states := map[uint64]*outstanding{}
	var video motionLane
	defer video.close()
	var previousCursor CursorImage
	defer func() {
		if previousCursor.Lease != nil {
			_ = previousCursor.Lease.Release()
		}
	}()
	cursorSent := false
	defer func() {
		for _, s := range states {
			s.clear()
		}
	}()
	frame := func(i Image, s *outstanding, now time.Time) error {
		if s.pending != nil {
			if now.Sub(s.sent) >= 5*time.Second {
				s.missedACK++
				if s.missedACK > 2 {
					return ErrProtocol
				}
				s.clear()
				s.force = true
			} else {
				return nil
			}
		}
		// A minimized window retains its acknowledged base and the compositor's
		// newest snapshot. Initial/full refreshes still establish protocol state.
		if !s.force && (s.window.State&8 != 0 || (!s.started.IsZero() && now.Sub(s.started) < s.interval())) {
			return nil
		}
		m, e := i.Lease.Metadata()
		if e != nil {
			return e
		}
		restore := s.motion && (s.force || s.window.State&16 == 0 || now.Sub(s.motionTime) >= 300*time.Millisecond)
		if !s.force && !restore && m.FrameID <= s.last {
			return nil
		}
		started := time.Now()
		p, e := PlanFrame(budget, i.Lease, s.base, s.force)
		if errors.Is(e, common.ErrBudget) {
			s.clear()
			s.force = true
			return nil
		}
		if e != nil {
			return e
		}
		if p.Length == 0 && !restore {
			s.last = m.FrameID
			return nil
		}
		if e = conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); e != nil {
			return e
		}
		if s.wireID == ^uint64(0) {
			return ErrProtocol
		}
		p.WireID = s.wireID + 1
		p.Compress = caps&Zlib != 0
		large := !s.force && m.FrameID > s.last && p.Length > 0 && uint64(p.Length)*100 >= uint64(p.Width)*uint64(p.Height)*4*35
		eligible := !now.Before(s.motionCooldown) && caps&Motion != 0 && !s.motionDisabled && s.window.Parent == 0 && s.window.State&25 == 17 && large
		if eligible {
			if now.Sub(s.motionTime) > 500*time.Millisecond {
				s.motionStreak = 0
			}
			s.motionStreak++
			s.motionTime = now
		} else {
			s.motionStreak = 0
		}
		sentVideo := false
		if eligible && (s.motion || s.motionStreak >= 3) && (video.id == 0 || video.id == s.window.ID) {
			sentVideo, e = video.send(w, budget, i.Lease, p)
			if e != nil {
				return e
			}
			if !sentVideo {
				s.motionCooldown = now.Add(2 * time.Second)
				s.motionStreak = 0
			}
		}
		if !sentVideo && s.motion {
			if video.id == s.window.ID {
				video.close()
			}
			p, e = PlanFrame(budget, i.Lease, nil, true)
			if e != nil {
				return e
			}
			p.WireID = s.wireID + 1
			p.Compress = caps&Zlib != 0
		}
		s.motion = sentVideo
		if p.Base != 0 {
			p.Base = s.baseID
		}
		if !sentVideo {
			e = w.Frame(budget, i.Lease, p)
		}
		if errors.Is(e, common.ErrBudget) {
			s.clear()
			s.force = true
			return nil
		} else if e != nil {
			return e
		}
		s.wireID++
		s.pending, e = i.Lease.Acquire()
		if e != nil {
			return e
		}
		s.sent = time.Now()
		s.started = started
		s.last = m.FrameID
		s.force = false
		return nil
	}
	publish := func(initial bool) error {
		images, e := src.Capture()
		if e != nil {
			return e
		}
		defer releaseImages(images)
		if len(images) > common.MaxWindows {
			return ErrProtocol
		}
		windows := make([]Window, 0, len(images))
		for _, i := range images {
			if i.Lease == nil {
				return ErrProtocol
			}
			m, e := i.Lease.Metadata()
			if e != nil || m.WindowID != i.Window.ID || m.Geometry != i.Window.Geometry {
				return ErrProtocol
			}
			windows = append(windows, i.Window)
		}
		snap, e := EncodeSnapshot(windows)
		if e != nil {
			return e
		}
		if initial {
			if e = send(Snapshot, snap); e != nil {
				return e
			}
		}
		seen := map[uint64]bool{}
		for _, i := range images {
			d := i.Window
			seen[d.ID] = true
			s := states[d.ID]
			if s == nil {
				s = &outstanding{window: d, force: true}
				states[d.ID] = s
				if !initial {
					b, _ := d.Append(nil)
					if e = send(WindowCreate, b); e != nil {
						return e
					}
				}
			} else if s.window != d {
				if video.id == d.ID && (d.State&25 != 17 || s.window.Geometry != d.Geometry) {
					video.close()
				}
				if s.window.Geometry != d.Geometry || s.window.State&8 != 0 && d.State&8 == 0 {
					s.clear()
					s.force = true
					s.last = 0
					s.missedACK = 0
				}
				s.window = d
				b, _ := d.Append(nil)
				if e = send(WindowUpdate, b); e != nil {
					return e
				}
			}
		}
		var retired []uint64
		for id := range states {
			if !seen[id] {
				retired = append(retired, id)
			}
		}
		depth := func(id uint64) int {
			n := 0
			for n < common.MaxWindows && states[id] != nil && states[id].window.Parent != 0 {
				n++
				id = states[id].window.Parent
			}
			return n
		}
		sort.Slice(retired, func(i, j int) bool {
			a, b := depth(retired[i]), depth(retired[j])
			if a == b {
				return retired[i] < retired[j]
			}
			return a > b
		})
		for _, id := range retired {
			if e = send(WindowDestroy, le.AppendUint64(nil, id)); e != nil {
				return e
			}
			if video.id == id {
				video.close()
			}
			states[id].clear()
			delete(states, id)
		}
		publishCursor := func() error {
			if cs, ok := src.(interface {
				CaptureCursor(uint64) (CursorImage, error)
			}); ok {
				next, e := cs.CaptureCursor(epoch)
				if e != nil {
					return e
				}
				// CaptureCursor can observe a newer focus than the inventory cut.
				// Never emit a cursor for a window not yet known to the client.
				if next.Window != 0 && (states[next.Window] == nil || states[next.Window].window.State&8 != 0) {
					if next.Lease != nil {
						_ = next.Lease.Release()
					}
					next = CursorImage{}
				}
				same := cursorSent && next.Window == previousCursor.Window && next.X == previousCursor.X && next.Y == previousCursor.Y && next.Shape == previousCursor.Shape && ((next.Lease == nil && previousCursor.Lease == nil) || next.Lease.SameSnapshot(previousCursor.Lease))
				if !same {
					if e = conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); e == nil {
						e = w.Cursor(budget, next)
					}
					if e != nil {
						if next.Lease != nil {
							_ = next.Lease.Release()
						}
						return e
					}
					if previousCursor.Lease != nil {
						_ = previousCursor.Lease.Release()
					}
					previousCursor = next
					cursorSent = true
				} else if next.Lease != nil {
					_ = next.Lease.Release()
				}
			}
			return nil
		}
		// On established sessions publish focus/cursor changes before large
		// frame writes. Initial snapshot ordering remains unchanged.
		if !initial {
			if e = publishCursor(); e != nil {
				return e
			}
			sort.SliceStable(images, func(a, b int) bool { return images[a].Window.State&16 > images[b].Window.State&16 })
		}
		for _, i := range images {
			if e = frame(i, states[i.Window.ID], time.Now()); e != nil {
				return e
			}
		}
		if initial {
			return publishCursor()
		}
		return nil
	}
	if e = publish(true); e != nil {
		return e
	}
	if e = send(StateReady, nil); e != nil {
		return e
	}
	tick := time.NewTicker(time.Second / common.MaxFPS)
	defer tick.Stop()
	heartbeat := time.NewTicker(10 * time.Second)
	defer heartbeat.Stop()
	var lastRequest uint64
	var lastFence, openFence uint64
	var nonce uint64
	var lastPong = time.Now()
	var count int
	var rateStart = time.Now()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			if e = publish(false); e != nil {
				return e
			}
		case <-heartbeat.C:
			if time.Since(lastPong) >= 30*time.Second {
				return ErrProtocol
			}
			nonce++
			if e = send(common.MessagePing, le.AppendUint64(nil, nonce)); e != nil {
				return e
			}
		case msg := <-in:
			if msg.err != nil {
				return msg.err
			}
			c := msg.cmd
			if time.Since(rateStart) >= time.Second {
				rateStart = time.Now()
				count = 0
			}
			count++
			if count > 1000 {
				return ErrProtocol
			}
			s := states[c.Window]
			if c.Type == common.NGSPrivateFence {
				if openFence != 0 || c.Fence <= lastFence {
					return ErrProtocol
				}
				lastFence, openFence = c.Fence, c.Fence
				if e = send(common.NGSPrivateFenced, le.AppendUint64(nil, c.Fence)); e != nil {
					return e
				}
				continue
			}
			if c.Fence != 0 {
				if c.Fence != openFence || (c.Type != Resize && c.Type != WindowAction) {
					return ErrProtocol
				}
				openFence = 0
				result := byte(1)
				if s != nil {
					if c.Type == Resize {
						if c.Request <= lastRequest {
							return ErrProtocol
						}
						lastRequest = c.Request
					}
					c.Revision = s.window.Geometry.Revision
					if e = src.Command(epoch, c); e == nil {
						result = 0
					} else if !errors.Is(e, ErrControlRejected) {
						return e
					}
				}
				if e = send(common.NGSPrivateApplied, append(le.AppendUint64(nil, c.Fence), result)); e != nil {
					return e
				}
				continue
			}
			if openFence != 0 && (c.Type == Input || c.Type == Resize || c.Type == WindowAction || c.Type == OutputGeometry) {
				return ErrProtocol
			}
			switch c.Type {
			case OutputGeometry:
				if caps&Viewport == 0 {
					return ErrProtocol
				}
				if e = src.Command(epoch, c); e != nil {
					return e
				}
			case common.MessagePing:
				if e = send(common.MessagePong, le.AppendUint64(nil, c.Nonce)); e != nil {
					return e
				}
			case common.MessagePong:
				if c.Nonce != nonce || nonce == 0 {
					return ErrProtocol
				}
				lastPong = time.Now()
			case FrameAck:
				if s == nil {
					continue
				}
				if c.Revision < s.window.Geometry.Revision {
					continue
				}
				if c.Revision > s.window.Geometry.Revision || c.Frame > s.wireID {
					return ErrProtocol
				}
				if s.pending == nil {
					continue
				}
				if c.Frame != s.wireID {
					continue
				}
				if s.base != nil {
					_ = s.base.Release()
				}
				s.base = s.pending
				s.baseID = s.wireID
				s.pending = nil
				s.missedACK = 0
				s.acknowledged(time.Now())
			case Resync:
				for id, s := range states {
					if c.Window == 0 || id == c.Window {
						if s.motion {
							s.motionDisabled = true
						}
						if video.id == id {
							video.close()
						}
						s.clear()
						s.force = true
					}
				}
			default:
				if s == nil {
					continue
				}
				if c.Type == Resize {
					if c.Request <= lastRequest {
						return ErrProtocol
					}
					lastRequest = c.Request
				}
				if c.Type == Input {
					if c.Kind >= 5 && c.Kind <= 8 && caps&Touch == 0 {
						return ErrProtocol
					}
					if c.Revision != s.window.Geometry.Revision {
						b, _ := s.window.Append(nil)
						if e = send(WindowUpdate, b); e != nil {
							return e
						}
						continue
					}
				} else {
					c.Revision = s.window.Geometry.Revision
				}
				if e = src.Command(epoch, c); e != nil {
					return e
				}
			}
		}
	}
}
