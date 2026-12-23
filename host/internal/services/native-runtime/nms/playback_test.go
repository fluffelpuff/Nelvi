package nms

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nelvi.host/internal/services/native-runtime/common"
)

type pcmSource struct{ blocks chan uint64 }

func (s pcmSource) ReadPCM(ctx context.Context, b []byte) (uint64, error) {
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case n := <-s.blocks:
		for i := 0; i < len(b); i += 4 {
			le.PutUint16(b[i:], 1234)
			le.PutUint16(b[i+2:], uint16(65536-2345))
		}
		return n, nil
	}
}
func TestPrivatePCMPlaybackAndCaptureDenied(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, server := net.Pipe()
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	s := pcmSource{blocks: make(chan uint64, 1)}
	done := make(chan error, 1)
	go func() { done <- ServePlayback(ctx, server, 19, s) }()
	send := func(typ uint16, epoch, seq uint64, p []byte) {
		t.Helper()
		h, e := (common.Header{Protocol: common.NMS, Type: typ, Epoch: epoch, Sequence: seq, Length: uint32(len(p))}).Marshal()
		if e != nil {
			t.Fatal(e)
		}
		if _, e = client.Write(append(h[:], p...)); e != nil {
			t.Fatal(e)
		}
	}
	receive := func(typ uint16, filename string) []byte {
		t.Helper()
		var raw [32]byte
		if _, e := io.ReadFull(client, raw[:]); e != nil {
			t.Fatal(e)
		}
		h, e := common.ParseHeader(raw[:], common.NMS, common.MaxNMSPayload)
		if e != nil || h.Type != typ || h.Epoch != 19 {
			t.Fatal(h, e)
		}
		p := make([]byte, h.Length)
		if _, e = io.ReadFull(client, p); e != nil {
			t.Fatal(e)
		}
		if dir := os.Getenv("NELVI_NGW_VECTORS"); dir != "" && filename != "" {
			if e = os.WriteFile(filepath.Join(dir, filename), append(raw[:], p...), 0600); e != nil {
				t.Fatal(e)
			}
		}
		return p
	}
	send(1, 0, 0, []byte{1, 0, 1, 0, 5, 0, 0, 0})
	w := receive(2, "media-welcome.bin")
	if le.Uint32(w[4:]) != 1 {
		t.Fatal("capture or opus advertised")
	}
	receive(AudioFormat, "media-format.bin")
	s.blocks <- 0
	p := receive(AudioOut, "media-pcm.bin")
	if len(p) != 3848 || int16(le.Uint16(p[8:])) != 1234 || int16(le.Uint16(p[10:])) != -2345 {
		t.Fatal("pcm content")
	}
	send(MicRequest, 19, 1, nil)
	p = receive(MicState, "")
	if p[0] != 3 || le.Uint64(p[1:]) != 0 {
		t.Fatal("microphone granted")
	}
	s.blocks <- 1920
	receive(AudioReset, "")
	receive(AudioOut, "")
	send(AudioIn, 19, 2, make([]byte, 1936))
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("capture accepted")
		}
	case <-time.After(time.Second):
		t.Fatal("capture not fenced")
	}
}
