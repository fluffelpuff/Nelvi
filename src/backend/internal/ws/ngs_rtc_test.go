package ws

import (
	"bufio"
	"bytes"
	"context"
	"net"
	"testing"
	"time"
)

// Adapter test double only. Real Pion loopback negotiation has a separate
// build-tagged integration test and cannot be inferred from this test.
type testNGSPeer struct {
	input, frames chan []byte
	failed        chan struct{}
}

func (p *testNGSPeer) Answer(context.Context, string) (string, error) { return "test answer", nil }
func (p *testNGSPeer) Ready() bool                                    { return true }
func (p *testNGSPeer) Send(ctx context.Context, t uint16, b []byte) error {
	select {
	case p.frames <- append([]byte(nil), b...):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (p *testNGSPeer) Input() <-chan []byte    { return p.input }
func (p *testNGSPeer) Failed() <-chan struct{} { return p.failed }
func (p *testNGSPeer) Close()                  {}
func TestNGSRTCAdapterSequenceAndFence(t *testing.T) {
	client, server := net.Pipe()
	private, producer := net.Pipe()
	defer client.Close()
	defer producer.Close()
	_ = client.SetDeadline(time.Now().Add(10 * time.Second))
	_ = producer.SetDeadline(time.Now().Add(10 * time.Second))
	c := &Conn{conn: server, reader: bufio.NewReader(server), writer: bufio.NewWriter(server), nativeProtocol: "nelvi-ngs-v1", readLimit: 65536, writeLimit: 33554464}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	peer := &testNGSPeer{input: make(chan []byte, 8), frames: make(chan []byte, 2), failed: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- bridgeNGSWithPeer(ctx, c, private, peer) }()
	sendBrowser(t, client, nativeMessage(1, 0, 0, []byte{1, 0, 1, 0, 13, 0, 0, 0}))
	if got := readPrivate(t, producer); ngsLE.Uint32(got[36:]) != 5 {
		t.Fatal("RTC cap leaked")
	}
	writePrivate(t, producer, nativeMessage(2, 7, 1, []byte{1, 0, 0, 0, 5, 0, 0, 0}))
	if b := readBrowser(t, client); ngsLE.Uint32(b[36:]) != 13 {
		t.Fatal("RTC cap absent")
	}
	sel := readBrowser(t, client)
	if sel[40] != 1 {
		t.Fatal("not RTC")
	}
	offer := append([]byte(nil), sel[32:40]...)
	offer = ngsLE.AppendUint32(offer, 1)
	offer = append(offer, 'x')
	sendBrowser(t, client, nativeMessage(29, 7, 1, offer))
	ans := readBrowser(t, client)
	if ngsLE.Uint16(ans[6:]) != 30 || ngsLE.Uint64(ans[24:]) != 3 {
		t.Fatal("answer sequence")
	}
	sendBrowser(t, client, nativeMessage(32, 7, 2, sel[32:42]))
	gate := readPrivate(t, producer)
	if ngsLE.Uint16(gate[6:]) != ngsPrivateStart || gate[40] != 0 || ngsLE.Uint64(gate[24:]) != 1 {
		t.Fatal("private gate")
	}
	d := make([]byte, 67)
	ngsLE.PutUint64(d, 1)
	ngsLE.PutUint64(d[16:], 2)
	ngsLE.PutUint16(d[61:], 1)
	writePrivate(t, producer, nativeMessage(16, 7, 2, append([]byte{1, 0}, d...)))
	snap := readBrowser(t, client)
	if ngsLE.Uint64(snap[24:]) != 4 {
		t.Fatal("snapshot sequence")
	}
	sendBrowser(t, client, nativeMessage(33, 7, 3, ngsLE.AppendUint64(nil, 4)))
	full := make([]byte, 41)
	ngsLE.PutUint64(full, 1)
	ngsLE.PutUint64(full[8:], 2)
	ngsLE.PutUint64(full[16:], 1)
	writePrivate(t, producer, nativeMessage(20, 7, 3, full))
	select {
	case b := <-peer.frames:
		if ngsLE.Uint16(b[6:]) != 20 || ngsLE.Uint64(b[24:]) != 1 {
			t.Fatal("full lane")
		}
	case <-time.After(time.Second):
		t.Fatal("no full lane")
	}
	sendBrowser(t, client, nativeMessage(22, 7, 4, full[:24]))
	if ack := readPrivate(t, producer); ngsLE.Uint64(ack[24:]) != 2 {
		t.Fatal("private ACK sequence")
	}
	writePrivate(t, producer, nativeMessage(28, 7, 4, nil))
	if b := readBrowser(t, client); ngsLE.Uint16(b[6:]) != 28 || ngsLE.Uint64(b[24:]) != 5 {
		t.Fatal("state readiness")
	}
	damage := make([]byte, 59)
	copy(damage, full[:24])
	ngsLE.PutUint64(damage[16:], 2)
	ngsLE.PutUint64(damage[24:], 1)
	writePrivate(t, producer, nativeMessage(21, 7, 5, damage))
	notice := readBrowser(t, client)
	if ngsLE.Uint16(notice[6:]) != 34 || ngsLE.Uint64(notice[24:]) != 6 || ngsLE.Uint64(notice[64:]) != 1 {
		t.Fatal("damage notice")
	}
	select {
	case b := <-peer.frames:
		if ngsLE.Uint16(b[6:]) != 21 || ngsLE.Uint64(b[24:]) != 1 {
			t.Fatal("damage lane")
		}
	case <-time.After(time.Second):
		t.Fatal("no damage lane")
	}
	emit := func(b []byte) {
		t.Helper()
		if e := ngsFragments(ctx, b, func(_ context.Context, c []byte) error { peer.input <- c; return nil }); e != nil {
			t.Fatal(e)
		}
	}
	input := append(append(ngsLE.AppendUint64(nil, 1), ngsLE.AppendUint64(nil, 2)...), 9)
	emit(nativeMessage(24, 7, 1, input))
	if b := readPrivate(t, producer); ngsLE.Uint16(b[6:]) != 24 || ngsLE.Uint64(b[24:]) != 3 {
		t.Fatal("input translation")
	}
	emit(nativeMessage(35, 7, 2, ngsLE.AppendUint64(nil, 1)))
	if b := readPrivate(t, producer); ngsLE.Uint16(b[6:]) != ngsPrivateFence || ngsLE.Uint64(b[24:]) != 4 {
		t.Fatal("fence translation")
	}
	writePrivate(t, producer, nativeMessage(ngsPrivateFenced, 7, 6, ngsLE.AppendUint64(nil, 1)))
	if b := readBrowser(t, client); ngsLE.Uint16(b[6:]) != 36 || ngsLE.Uint64(b[24:]) != 7 {
		t.Fatal("fence not confirmed")
	}
	sendBrowser(t, client, nativeMessage(27, 7, 5, append(ngsLE.AppendUint64(nil, 1), 1)))
	if b := readPrivate(t, producer); ngsLE.Uint16(b[6:]) != ngsPrivateControl || ngsLE.Uint64(b[24:]) != 5 || ngsLE.Uint16(b[40:]) != 27 {
		t.Fatal("control translation")
	}
	writePrivate(t, producer, nativeMessage(ngsPrivateApplied, 7, 7, append(ngsLE.AppendUint64(nil, 1), 0)))
	if b := readBrowser(t, client); ngsLE.Uint16(b[6:]) != 37 || ngsLE.Uint64(b[24:]) != 8 {
		t.Fatal("actual control result")
	}
	emit(nativeMessage(24, 7, 3, input))
	if b := readPrivate(t, producer); ngsLE.Uint64(b[24:]) != 6 {
		t.Fatal("input not resumed")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("detach blocked")
	}
}
func TestNGSRTCFragmentsBounds(t *testing.T) {
	b := nativeMessage(20, 8, 2, make([]byte, ngsRTCChunk*2))
	var out []byte
	count := 0
	if e := ngsFragments(context.Background(), b, func(_ context.Context, c []byte) error {
		count++
		if len(c) > 16384 || ngsLE.Uint64(c[4:]) != 8 || ngsLE.Uint64(c[12:]) != 2 || int(ngsLE.Uint32(c[24:])) != len(out) {
			t.Fatal("bad chunk")
		}
		out = append(out, c[32:]...)
		return nil
	}); e != nil || count != 3 || !bytes.Equal(b, out) {
		t.Fatal("fragment failure", e, count)
	}
	in := nativeMessage(35, 8, 1, ngsLE.AppendUint64(nil, 7))
	var chunk []byte
	_ = ngsFragments(context.Background(), in, func(_ context.Context, c []byte) error { chunk = c; return nil })
	if _, e := ngsRTCInput(chunk, 8, 1); e != nil {
		t.Fatal(e)
	}
	if _, e := ngsRTCInput(chunk, 9, 1); e == nil {
		t.Fatal("wrong epoch")
	}
	if _, e := ngsRTCInput(chunk, 8, 2); e == nil {
		t.Fatal("replay")
	}
	chunk[24] = 1
	if _, e := ngsRTCInput(chunk, 8, 1); e == nil {
		t.Fatal("wrong offset")
	}
}
