package ngs

import (
	"bytes"
	"context"
	"io"
	"nelvi.host/internal/services/native-runtime/common"
	"net"
	"sync"
	"testing"
	"time"
)

func image(t *testing.T, b *common.Budget, w, h uint32, id uint64, p []byte) *common.Lease {
	t.Helper()
	g := common.Geometry{RootWidth: w, RootHeight: h, Canvas: common.Rect{Width: w, Height: h}, Scale: 120, Revision: 1}
	l, e := common.ReadSnapshot(b, common.SnapshotMetadata{WindowID: 1, FrameID: id, Geometry: g}, bytes.NewReader(p))
	if e != nil {
		t.Fatal(e)
	}
	return l
}
func TestLosslessFullAndDamage(t *testing.T) {
	b := common.NewBudget(common.GraphicsBudget)
	const w, h = 130, 129
	old := make([]byte, w*h*4)
	for i := 3; i < len(old); i += 4 {
		old[i] = 255
	}
	next := bytes.Clone(old)
	next[(64*w+65)*4] = 123
	next[(65*w+66)*4+1] = 222
	a := image(t, b, w, h, 1, old)
	defer a.Release()
	z := image(t, b, w, h, 2, next)
	defer z.Release()
	var out bytes.Buffer
	writer := NewWriter(&out, 7)
	p, e := PlanFrame(b, a, nil, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = writer.Frame(b, a, p); e != nil {
		t.Fatal(e)
	}
	hd, full, e := common.ParseMessage(out.Bytes(), common.NGS, common.MaxNGSPayload+32)
	if e != nil || hd.Type != FrameFull || le.Uint64(full[16:]) != 1 || le.Uint32(full[33:]) != w*h*4 || !bytes.Equal(full[37:], old) {
		t.Fatal("wrong full", e)
	}
	out.Reset()
	p, e = PlanFrame(b, z, a, false)
	if e != nil || p.Base != 1 || len(p.Rects) != 1 || p.Rects[0] != (common.Rect{X: 64, Y: 64, Width: 64, Height: 64}) {
		t.Fatal(p, e)
	}
	if e = writer.Frame(b, z, p); e != nil {
		t.Fatal(e)
	}
	hd, delta, e := common.ParseMessage(out.Bytes(), common.NGS, common.MaxNGSPayload+32)
	if e != nil || hd.Type != FrameDamage || le.Uint64(delta[24:]) != 1 || le.Uint16(delta[32:]) != 1 {
		t.Fatal("wrong delta", e)
	}
	q := delta[34:]
	x, y, rw, rh := le.Uint32(q), le.Uint32(q[4:]), le.Uint32(q[8:]), le.Uint32(q[12:])
	if q[16] != 1 || le.Uint32(q[17:]) != rw*rh*4 {
		t.Fatal("bad rect")
	}
	for row := uint32(0); row < rh; row++ {
		copy(old[((y+row)*w+x)*4:], q[21+row*rw*4:21+(row+1)*rw*4])
	}
	if !bytes.Equal(old, next) {
		t.Fatal("delta not lossless")
	}
	if b.Used() != 2*w*h*4 {
		t.Fatal("scratch leak", b.Used())
	}
	// Reject malformed internal plans before writing a partial envelope.
	out.Reset()
	p.Rects[0].Width = ^uint32(0)
	if writer.Frame(b, z, p) == nil || out.Len() != 0 {
		t.Fatal("invalid rectangle emitted")
	}
}
func Test4KRawStreaming(t *testing.T) {
	b := common.NewBudget(common.GraphicsBudget)
	pixels := make([]byte, 3840*2160*4)
	l := image(t, b, 3840, 2160, 1, pixels)
	defer l.Release()
	p, e := PlanFrame(b, l, nil, false)
	if e != nil || p.Length != 33177637 {
		t.Fatal(p, e)
	}
	cw := &countWriter{}
	if e = NewWriter(cw, 1).Frame(b, l, p); e != nil || cw.n != 33177669 {
		t.Fatal(cw.n, e)
	}
	if b.Used() != 33177600 {
		t.Fatal(b.Used())
	}
}

type countWriter struct{ n int }

func (c *countWriter) Write(p []byte) (int, error) { c.n += len(p); return len(p), nil }
func TestStrictCommandParsing(t *testing.T) {
	for _, c := range []struct {
		typ     uint16
		payload []byte
	}{{FrameFull, make([]byte, 37)}, {Input, append(make([]byte, 16), 99)}, {Input, append(append(le.AppendUint64(nil, 1), le.AppendUint64(nil, 1)...), 2, 16, 1, 2)}, {WindowAction, append(le.AppendUint64(nil, 1), 8)}, {Resize, make([]byte, 28)}, {FrameAck, make([]byte, 24)}, {29, make([]byte, 8)}} {
		if _, e := DecodeCommand(c.typ, c.payload); e == nil {
			t.Fatal("accepted", c.typ, c.payload)
		}
	}
	h, _ := (common.Header{Protocol: common.NGS, Type: FrameFull, Epoch: 1, Sequence: 1, Length: 37}).Marshal()
	if _, _, e := ReadClient(bytes.NewReader(h[:])); e == nil {
		t.Fatal("server message accepted")
	}
	if _, e := Hello([]byte{1, 0, 1, 0, 3, 0, 0, 0}); e != nil {
		t.Fatal(e)
	}
	if c, _ := Hello([]byte{1, 0, 1, 0, 15, 0, 0, 0}); c != 5 {
		t.Fatal(c)
	}
}

type testSource struct {
	mu       sync.Mutex
	lease    *common.Lease
	epoch    uint64
	commands int
}

func (s *testSource) Begin(e uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.epoch != 0 {
		return ErrProtocol
	}
	s.epoch = e
	return nil
}
func (s *testSource) End(e uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.epoch != e {
		return ErrProtocol
	}
	s.epoch = 0
	return nil
}
func (s *testSource) Capture() ([]Image, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, e := s.lease.Acquire()
	if e != nil {
		return nil, e
	}
	m, e := l.Metadata()
	if e != nil {
		_ = l.Release()
		return nil, e
	}
	return []Image{{Window: Window{ID: 1, Geometry: m.Geometry, State: 1}, Lease: l}}, nil
}
func (s *testSource) Command(e uint64, c Command) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e != s.epoch {
		return ErrProtocol
	}
	s.commands++
	return nil
}
func (s *testSource) replace(l *common.Lease) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.lease.Release()
	s.lease = l
}
func readMessage(t *testing.T, r io.Reader, typ uint16) (common.Header, []byte) {
	t.Helper()
	h, e := common.ReadHeader(r, common.NGS, common.MaxNGSPayload)
	if e != nil || h.Type != typ {
		t.Fatalf("type %d want %d: %v", h.Type, typ, e)
	}
	b := make([]byte, h.Length)
	if _, e = io.ReadFull(r, b); e != nil {
		t.Fatal(e)
	}
	return h, b
}
func writeClient(t *testing.T, w io.Writer, typ uint16, epoch, seq uint64, p []byte) {
	t.Helper()
	h, e := (common.Header{Protocol: common.NGS, Type: typ, Epoch: epoch, Sequence: seq, Length: uint32(len(p))}).Marshal()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = w.Write(append(h[:], p...)); e != nil {
		t.Fatal(e)
	}
}
func TestStreamAckResyncAndReconnect(t *testing.T) {
	b := common.NewBudget(common.GraphicsBudget)
	pixels := make([]byte, 128*128*4)
	s := &testSource{lease: image(t, b, 128, 128, 1, pixels)}
	defer func() {
		_ = s.lease.Release()
		if b.Used() != 0 {
			t.Fatal("lease leak", b.Used())
		}
	}()
	for ep := uint64(1); ep <= 2; ep++ {
		a, z := net.Pipe()
		_ = a.SetDeadline(time.Now().Add(4 * time.Second))
		done := make(chan error, 1)
		go func() { done <- Serve(context.Background(), z, ep, s, b) }()
		writeClient(t, a, common.MessageHello, 0, 0, []byte{1, 0, 1, 0, 1, 0, 0, 0})
		hd, _ := readMessage(t, a, common.MessageWelcome)
		if hd.Epoch != ep {
			t.Fatal(hd)
		}
		writeClient(t, a, common.NGSPrivateStart, ep, 1, append(le.AppendUint64(nil, 99), 0, 0))
		readMessage(t, a, Snapshot)
		_, full := readMessage(t, a, FrameFull)
		readMessage(t, a, StateReady)
		ack := full[:24]
		writeClient(t, a, FrameAck, ep, 2, ack)
		if ep == 1 {
			pixels[3] = 255
			pixels[0] = 42
			s.replace(image(t, b, 128, 128, 2, pixels))
			_, delta := readMessage(t, a, FrameDamage)
			if le.Uint64(delta[24:]) != le.Uint64(full[16:]) {
				t.Fatal("wrong acknowledged base")
			}
			writeClient(t, a, Resync, ep, 3, le.AppendUint64(nil, 1))
			_, resync := readMessage(t, a, FrameFull)
			if le.Uint64(resync[16:]) <= le.Uint64(delta[16:]) || !bytes.Equal(resync[37:], pixels) {
				t.Fatal("resync")
			}
			writeClient(t, a, FrameAck, ep, 4, resync[:24])
			writeClient(t, a, WindowAction, ep, 5, append(le.AppendUint64(nil, 1), 1))
			writeClient(t, a, common.MessagePing, ep, 6, le.AppendUint64(nil, 99))
			readMessage(t, a, common.MessagePong)
		} else if !bytes.Equal(full[37:], pixels) {
			t.Fatal("reconnect lost image")
		}
		_ = a.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("detach blocked")
		}
		s.mu.Lock()
		if s.epoch != 0 {
			t.Fatal("input not fenced")
		}
		s.mu.Unlock()
	}
	if s.commands != 1 {
		t.Fatal(s.commands)
	}
}

func TestPrivateStartGateFencesNegotiation(t *testing.T) {
	for _, name := range []string{"valid", "wrong epoch", "wrong sequence", "wrong mode", "wrong media", "zero attempt", "premature input", "browser confirm", "abandoned"} {
		t.Run(name, func(t *testing.T) {
			budget := common.NewBudget(common.GraphicsBudget)
			s := &testSource{lease: image(t, budget, 4, 4, 1, make([]byte, 64))}
			defer s.lease.Release()
			a, z := net.Pipe()
			defer a.Close()
			_ = a.SetDeadline(time.Now().Add(2 * time.Second))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- Serve(ctx, z, 9, s, budget) }()
			writeClient(t, a, common.MessageHello, 0, 0, []byte{1, 0, 1, 0, 1, 0, 0, 0})
			readMessage(t, a, common.MessageWelcome)
			s.mu.Lock()
			active := s.epoch
			s.mu.Unlock()
			if active != 0 {
				t.Fatal("input epoch active before gate")
			}
			_ = a.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
			var one [1]byte
			if _, err := a.Read(one[:]); err == nil {
				t.Fatal("snapshot before gate")
			}
			_ = a.SetDeadline(time.Now().Add(2 * time.Second))
			typ, ep, seq := common.NGSPrivateStart, uint64(9), uint64(1)
			p := append(le.AppendUint64(nil, 99), 0, 0)
			switch name {
			case "abandoned":
				cancel()
			case "wrong epoch":
				ep++
			case "wrong sequence":
				seq++
			case "wrong mode":
				p[8] = 1
			case "wrong media":
				p[9] = 1
			case "zero attempt":
				p[0] = 0
			case "premature input":
				typ = WindowAction
				p = append(le.AppendUint64(nil, 1), 1)
			case "browser confirm":
				typ = 32
			}
			if name != "abandoned" {
				// Build malformed sequences explicitly: common.Marshal already rejects them.
				raw, err := (common.Header{Protocol: common.NGS, Type: typ, Epoch: ep, Sequence: 1, Length: uint32(len(p))}).Marshal()
				if err != nil {
					t.Fatal(err)
				}
				le.PutUint64(raw[24:], seq)
				_, _ = a.Write(append(raw[:], p...))
			}
			if name == "valid" {
				readMessage(t, a, Snapshot)
				readMessage(t, a, FrameFull)
				readMessage(t, a, StateReady)
				a.Close()
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("expected detach")
				}
			case <-time.After(time.Second):
				t.Fatal("gate leak")
			}
			s.mu.Lock()
			active = s.epoch
			commands := s.commands
			s.mu.Unlock()
			if active != 0 || commands != 0 {
				t.Fatal("input not fenced", active, commands)
			}
		})
	}
}

func TestPrivateStartCannotBeReplayedAsCommand(t *testing.T) {
	var b bytes.Buffer
	writeClient(t, &b, common.NGSPrivateStart, 9, 1, append(le.AppendUint64(nil, 99), 0, 0))
	if _, _, err := ReadClient(&b); err == nil {
		t.Fatal("private start accepted on ordinary input path")
	}
}

func TestRendererGenerationForcesFull(t *testing.T) {
	b := common.NewBudget(common.GraphicsBudget)
	g := common.Geometry{RootWidth: 2, RootHeight: 2, Canvas: common.Rect{Width: 2, Height: 2}, Scale: 120, Revision: 1}
	makeFrame := func(id, gen uint64) *common.Lease {
		l, e := common.ReadSnapshot(b, common.SnapshotMetadata{WindowID: 1, FrameID: id, Geometry: g, RendererGeneration: gen}, bytes.NewReader(make([]byte, 16)))
		if e != nil {
			t.Fatal(e)
		}
		return l
	}
	a, z := makeFrame(1, 1), makeFrame(2, 0)
	defer a.Release()
	defer z.Release()
	p, e := PlanFrame(b, z, a, false)
	if e != nil || p.Base != 0 || p.Length != 53 {
		t.Fatal(p, e)
	}
}

func TestAdaptivePacing(t *testing.T) {
	s := outstanding{window: Window{State: 17}}
	if s.interval() != time.Second/60 {
		t.Fatal(s.interval())
	}
	s.window.State = 1
	if s.interval() != time.Second/15 {
		t.Fatal(s.interval())
	}
	s.window.State = 17
	s.started = time.Now()
	s.acknowledged(s.started.Add(40 * time.Millisecond))
	if s.interval() != 80*time.Millisecond {
		t.Fatal(s.interval())
	}
	s.acknowledged(s.started.Add(120 * time.Millisecond))
	if s.interval() != 100*time.Millisecond {
		t.Fatal(s.interval())
	}
	s.turnaround = time.Second
	if s.interval() != 250*time.Millisecond {
		t.Fatal(s.interval())
	}
}

func TestCursorStates(t *testing.T) {
	b := common.NewBudget(common.GraphicsBudget)
	for _, c := range []struct {
		cursor CursorImage
		tag    byte
		shape  uint16
	}{
		{CursorImage{}, 0, 0}, {CursorImage{Window: 1}, 0, 0}, {CursorImage{Window: 1, Shape: 4}, 2, 4}, {CursorImage{Window: 1, Shape: 34}, 2, 34},
	} {
		var out bytes.Buffer
		if e := NewWriter(&out, 1).Cursor(b, c.cursor); e != nil {
			t.Fatal(e)
		}
		h, p, e := common.ParseMessage(out.Bytes(), common.NGS, common.MaxNGSPayload+32)
		if e != nil || h.Type != Cursor || len(p) != 21 || le.Uint64(p) != c.cursor.Window || p[8] != c.tag || le.Uint16(p[9:]) != c.shape {
			t.Fatal(h, p, e)
		}
	}
	for _, c := range []CursorImage{{Shape: 4}, {Window: 1, Shape: 35}, {Window: 1, X: 1}} {
		var out bytes.Buffer
		if NewWriter(&out, 1).Cursor(b, c) == nil || out.Len() != 0 {
			t.Fatal("invalid cursor emitted", c)
		}
	}
}

func TestPrivateRTCControlFence(t *testing.T) {
	budget := common.NewBudget(common.GraphicsBudget)
	src := &testSource{lease: image(t, budget, 128, 128, 1, make([]byte, 128*128*4))}
	defer src.lease.Release()
	a, z := net.Pipe()
	defer a.Close()
	_ = a.SetDeadline(time.Now().Add(5 * time.Second))
	done := make(chan error, 1)
	go func() { done <- Serve(context.Background(), z, 9, src, budget) }()
	writeClient(t, a, common.MessageHello, 0, 0, []byte{1, 0, 1, 0, 1, 0, 0, 0})
	readMessage(t, a, common.MessageWelcome)
	writeClient(t, a, common.NGSPrivateStart, 9, 1, append(le.AppendUint64(nil, 99), 0, 0))
	readMessage(t, a, Snapshot)
	_, full := readMessage(t, a, FrameFull)
	readMessage(t, a, StateReady)
	writeClient(t, a, FrameAck, 9, 2, full[:24])
	writeClient(t, a, common.NGSPrivateFence, 9, 3, le.AppendUint64(nil, 1))
	_, fenced := readMessage(t, a, common.NGSPrivateFenced)
	if le.Uint64(fenced) != 1 {
		t.Fatal("wrong fence")
	}
	control := le.AppendUint64(nil, 1)
	control = le.AppendUint16(control, WindowAction)
	control = le.AppendUint64(control, 1)
	control = append(control, 1)
	writeClient(t, a, common.NGSPrivateControl, 9, 4, control)
	_, result := readMessage(t, a, common.NGSPrivateApplied)
	if le.Uint64(result) != 1 || result[8] != 0 {
		t.Fatal("wrong result")
	}
	src.mu.Lock()
	if src.commands != 1 {
		t.Fatal("control not applied")
	}
	src.mu.Unlock()
	writeClient(t, a, common.NGSPrivateFence, 9, 5, le.AppendUint64(nil, 2))
	readMessage(t, a, common.NGSPrivateFenced)
	writeClient(t, a, WindowAction, 9, 6, append(le.AppendUint64(nil, 1), 1))
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("unfenced action passed")
		}
	case <-time.After(time.Second):
		t.Fatal("unfenced action not rejected")
	}
}

func TestClientOutputHandshake(t *testing.T) {
	p := []byte{1, 0, 1, 0}
	p = le.AppendUint32(p, RGBA|Zlib|Viewport)
	p = le.AppendUint32(p, 1440)
	p = le.AppendUint32(p, 900)
	p = le.AppendUint32(p, 240)
	if c, e := Hello(p); e != nil || c != (RGBA|Zlib|Viewport) {
		t.Fatal(c, e)
	}
	c, e := DecodeCommand(OutputGeometry, p[8:])
	if e != nil || c.Width != 1440 || c.Height != 900 || c.Scale != 240 {
		t.Fatal(c, e)
	}
	for _, bad := range []uint32{0, 3841, ^uint32(0)} {
		x := bytes.Clone(p)
		le.PutUint32(x[8:], bad)
		if _, e = Hello(x); e == nil {
			t.Fatal("accepted invalid geometry", bad)
		}
	}
	if _, e = Hello(p[:8]); e == nil {
		t.Fatal("viewport capability without dimensions")
	}
}
