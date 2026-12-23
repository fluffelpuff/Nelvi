package ws

import (
	"bufio"
	"context"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
)

func nativeMessage(t uint16, epoch, seq uint64, p []byte) []byte {
	b := make([]byte, 32+len(p))
	copy(b, "NGS1")
	binary.LittleEndian.PutUint16(b[4:], 1)
	binary.LittleEndian.PutUint16(b[6:], t)
	binary.LittleEndian.PutUint32(b[12:], uint32(len(p)))
	binary.LittleEndian.PutUint64(b[16:], epoch)
	binary.LittleEndian.PutUint64(b[24:], seq)
	copy(b[32:], p)
	return b
}
func maskedFrame(op byte, p []byte) []byte {
	b := []byte{op}
	n := len(p)
	if n < 126 {
		b = append(b, byte(n)|128)
	} else if n <= 65535 {
		b = append(b, 254, byte(n>>8), byte(n))
	} else {
		b = append(b, 255)
		b = binary.BigEndian.AppendUint64(b, uint64(n))
	}
	b = append(b, 1, 2, 3, 4)
	for i, v := range p {
		b = append(b, v^byte(i%4+1))
	}
	return b
}
func TestNativeEnvelopeBridgeExactBoundaries(t *testing.T) {
	client, producer, cancel, done := testNGSBridge(t)
	defer cancel()
	hello := nativeMessage(1, 0, 0, []byte{1, 0, 1, 0, 13, 0, 0, 0}) // RTC requested, not available
	go func() {
		_, _ = client.Write(maskedFrame(2, hello[:16]))
		_, _ = client.Write(maskedFrame(128, hello[16:]))
	}()
	got := readPrivate(t, producer)
	if ngsLE.Uint32(got[36:]) != 5 {
		t.Fatal("unsupported capability forwarded")
	}
	welcome := nativeMessage(2, 7, 1, []byte{1, 0, 0, 0, 5, 0, 0, 0})
	writePrivate(t, producer, welcome)
	if b := readBrowser(t, client); string(b) != string(welcome) {
		t.Fatal("welcome changed")
	}
	selection := readBrowser(t, client)
	if len(selection) != 43 || ngsLE.Uint16(selection[6:]) != 31 || ngsLE.Uint64(selection[24:]) != 2 || ngsLE.Uint64(selection[32:]) == 0 || selection[40] != 0 || selection[41] != 0 || selection[42] != 0 {
		t.Fatal("not a WS-only selection")
	}
	sendBrowser(t, client, nativeMessage(32, 7, 1, selection[32:42]))
	gate := readPrivate(t, producer)
	if string(gate) != string(nativeMessage(ngsPrivateStart, 7, 1, selection[32:42])) {
		t.Fatal("incorrect private gate")
	}
	descriptor := make([]byte, 67)
	ngsLE.PutUint64(descriptor, 1)
	ngsLE.PutUint64(descriptor[16:], 2)
	ngsLE.PutUint16(descriptor[61:], 1)
	snapshot := nativeMessage(16, 7, 2, append([]byte{1, 0}, descriptor...))
	writePrivate(t, producer, snapshot)
	b := readBrowser(t, client)
	if ngsLE.Uint64(b[24:]) != 3 {
		t.Fatal("snapshot sequence translation")
	}
	// A 4K full frame must wait for metadata acknowledgment; the private
	// producer is backpressured, not collected in a frame queue.
	full := nativeMessage(20, 7, 3, make([]byte, 37+3840*2160*4))
	ngsLE.PutUint64(full[32:], 1)
	ngsLE.PutUint64(full[40:], 2)
	ngsLE.PutUint64(full[48:], 1)
	written := make(chan error, 1)
	go func() { _, e := producer.Write(full); written <- e }()
	select {
	case <-written:
		t.Fatal("read frame before metadata ACK")
	case <-time.After(25 * time.Millisecond):
	}
	sendBrowser(t, client, nativeMessage(33, 7, 2, ngsLE.AppendUint64(nil, 3)))
	b = readBrowser(t, client)
	if len(b) != len(full) || ngsLE.Uint64(b[24:]) != 4 {
		t.Fatal("full frame changed")
	}
	if e := <-written; e != nil {
		t.Fatal(e)
	}
	// The manager's ready record is held until the browser has acknowledged
	// the reconstructed frame. The private ACK writer may be independently blocked.
	writePrivate(t, producer, nativeMessage(28, 7, 4, nil))
	_ = client.SetReadDeadline(time.Now().Add(25 * time.Millisecond))
	var peek [1]byte
	if _, e := client.Read(peek[:]); e == nil {
		t.Fatal("premature ready")
	}
	_ = client.SetReadDeadline(time.Now().Add(5 * time.Second))
	ack := make([]byte, 24)
	ngsLE.PutUint64(ack, 1)
	ngsLE.PutUint64(ack[8:], 2)
	ngsLE.PutUint64(ack[16:], 1)
	sendBrowser(t, client, nativeMessage(22, 7, 3, ack))
	b = readBrowser(t, client)
	if ngsLE.Uint16(b[6:]) != 28 || ngsLE.Uint64(b[24:]) != 5 {
		t.Fatal("ready not released")
	}
	b = readPrivate(t, producer)
	if ngsLE.Uint16(b[6:]) != 22 || ngsLE.Uint64(b[24:]) != 2 {
		t.Fatal("local signaling leaked or sequence gap")
	}
	// RTC offer cannot reach the private stream in the selected WS mode.
	sendBrowser(t, client, nativeMessage(29, 7, 4, make([]byte, 8)))
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("bad signaling passed")
		}
	case <-time.After(time.Second):
		t.Fatal("not closed")
	}
	if (&Conn{}).maxRead() != 2<<20 || (&Conn{}).maxWrite() != 2<<20 {
		t.Fatal("default websocket limit changed")
	}
}

func testNGSBridge(t *testing.T) (net.Conn, net.Conn, context.CancelFunc, chan error) {
	t.Helper()
	client, server := net.Pipe()
	private, producer := net.Pipe()
	t.Cleanup(func() { client.Close(); producer.Close() })
	_ = client.SetDeadline(time.Now().Add(10 * time.Second))
	_ = producer.SetDeadline(time.Now().Add(10 * time.Second))
	c := &Conn{conn: server, reader: bufio.NewReader(server), writer: bufio.NewWriter(server), nativeProtocol: "nelvi-ngs-v1", readLimit: 65536, writeLimit: 33554464}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- BridgeNativeEnvelopes(ctx, c, private) }()
	return client, producer, cancel, done
}
func readPrivate(t *testing.T, c net.Conn) []byte {
	t.Helper()
	h := make([]byte, 32)
	if _, e := io.ReadFull(c, h); e != nil {
		t.Fatal(e)
	}
	b := make([]byte, int(ngsLE.Uint32(h[12:])))
	if _, e := io.ReadFull(c, b); e != nil {
		t.Fatal(e)
	}
	return append(h, b...)
}
func readBrowser(t *testing.T, c net.Conn) []byte {
	t.Helper()
	var h [2]byte
	if _, e := io.ReadFull(c, h[:]); e != nil {
		t.Fatal(e)
	}
	if h[0] != 130 || h[1]&128 != 0 {
		t.Fatal("invalid WS header", h)
	}
	n := uint64(h[1])
	if n == 126 {
		var x uint16
		if e := binary.Read(c, binary.BigEndian, &x); e != nil {
			t.Fatal(e)
		}
		n = uint64(x)
	} else if n == 127 {
		if e := binary.Read(c, binary.BigEndian, &n); e != nil {
			t.Fatal(e)
		}
	}
	if n > 33554464 {
		t.Fatal("oversized WS frame")
	}
	b := make([]byte, int(n))
	if _, e := io.ReadFull(c, b); e != nil {
		t.Fatal(e)
	}
	return b
}
func sendBrowser(t *testing.T, c net.Conn, b []byte) {
	t.Helper()
	if _, e := c.Write(maskedFrame(130, b)); e != nil {
		t.Fatal(e)
	}
}
func writePrivate(t *testing.T, c net.Conn, b []byte) {
	t.Helper()
	if _, e := c.Write(b); e != nil {
		t.Fatal(e)
	}
}

func TestNGSLocalTransportFences(t *testing.T) {
	for _, tc := range []string{"wrong attempt", "wrong epoch", "private injection", "RTC confirmation", "metadata future", "input before ready", "replayed confirm", "skipped sequence"} {
		t.Run(tc, func(t *testing.T) {
			client, producer, cancel, done := testNGSBridge(t)
			defer cancel()
			sendBrowser(t, client, nativeMessage(1, 0, 0, []byte{1, 0, 1, 0, 5, 0, 0, 0}))
			_ = readPrivate(t, producer)
			writePrivate(t, producer, nativeMessage(2, 7, 1, []byte{1, 0, 0, 0, 5, 0, 0, 0}))
			_ = readBrowser(t, client)
			selectMsg := readBrowser(t, client)
			p := append([]byte(nil), selectMsg[32:42]...)
			epoch, seq := uint64(7), uint64(1)
			typ := uint16(32)
			switch tc {
			case "private injection":
				typ = ngsPrivateStart
			case "wrong attempt":
				p[0] ^= 1
			case "wrong epoch":
				epoch++
			case "RTC confirmation":
				p[8] = 1
			case "skipped sequence":
				seq++
			case "metadata future", "input before ready", "replayed confirm":
				sendBrowser(t, client, nativeMessage(32, 7, 1, p))
				_ = readPrivate(t, producer)
				seq = 2
				if tc == "metadata future" {
					typ = 33
					p = ngsLE.AppendUint64(nil, 99)
				} else if tc == "input before ready" {
					typ = 24
					p = make([]byte, 17)
				}
			}
			sendBrowser(t, client, nativeMessage(typ, epoch, seq, p))
			select {
			case e := <-done:
				if e == nil {
					t.Fatal("invalid local control accepted")
				}
			case <-time.After(time.Second):
				t.Fatal("did not fence")
			}
		})
	}
}
func TestNativeFragmentSizeBeforePayloadRead(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	c := &Conn{conn: b, reader: bufio.NewReader(b), writer: bufio.NewWriter(b), nativeProtocol: "nelvi-nms-v1", readLimit: 8224, writeLimit: 8224}
	done := make(chan error, 1)
	go func() { _, e := c.ReadBinary(); done <- e }()
	go func() { _, _ = a.Write(maskedFrame(2, make([]byte, 8224))); _, _ = a.Write([]byte{128, 129}) }()
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("overflow accepted")
		}
	case <-time.After(time.Second):
		t.Fatal("read payload despite exhausted budget")
	}
}
