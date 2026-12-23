package nms

import (
	"context"
	"io"
	"nelvi.host/internal/services/native-runtime/common"
	"net"
	"testing"
	"time"
)

type mockOpus struct{}

func (*mockOpus) Encode(p []byte) ([]byte, error) { return []byte{0xfc, 0xff, 0xfe}, nil }
func (*mockOpus) Close()                          {}
func TestOpusNegotiation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, server := net.Pipe()
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(3 * time.Second))
	s := pcmSource{blocks: make(chan uint64, 1)}
	done := make(chan error, 1)
	go func() {
		done <- servePlayback(ctx, server, 3, s, func() (opusEncoder, error) { return &mockOpus{}, nil })
	}()
	hello := []byte{1, 0, 1, 0, 3, 0, 0, 0}
	h, e := (common.Header{Protocol: common.NMS, Type: common.MessageHello, Length: 8}).Marshal()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = client.Write(append(h[:], hello...)); e != nil {
		t.Fatal(e)
	}
	read := func(typ uint16) []byte {
		t.Helper()
		h, e := common.ReadHeader(client, common.NMS, common.MaxNMSPayload)
		if e != nil || h.Type != typ {
			t.Fatal(h, e)
		}
		p := make([]byte, h.Length)
		if _, e = io.ReadFull(client, p); e != nil {
			t.Fatal(e)
		}
		return p
	}
	if p := read(common.MessageWelcome); le.Uint32(p[4:]) != 3 {
		t.Fatal(p)
	}
	if p := read(AudioFormat); p[5] != 2 {
		t.Fatal(p)
	}
	s.blocks <- 0
	if p := read(AudioOut); len(p) != 11 || p[8] != 0xfc {
		t.Fatal(p)
	}
	_ = client.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("audio lease not detached")
	}
}
