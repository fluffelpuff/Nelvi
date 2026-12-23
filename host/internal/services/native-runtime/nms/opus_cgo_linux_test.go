//go:build linux && cgo && nelvi_opus

package nms

import "testing"

func TestRealOpusEncoder(t *testing.T) {
	e, err := newOpusEncoder()
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	raw := make([]byte, PCMOutputBytes)
	for i := 0; i < 4; i++ {
		p, err := e.Encode(raw)
		if err != nil || len(p) == 0 || len(p) > MaxOpusPacket {
			t.Fatal(len(p), err)
		}
	}
}
