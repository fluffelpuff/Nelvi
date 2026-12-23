//go:build linux && cgo && nelvi_vp8

package ngs

import (
	"bytes"
	"testing"
)

func TestRealVP8Encoder(t *testing.T) {
	e, err := newMotionEncoder(320, 180)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	raw := bytes.Repeat([]byte{50, 100, 150, 255}, 320*180)
	for i := 0; i < 4; i++ {
		raw[i*4] = 200
		p, key, err := e.Encode(raw, 320, 180)
		if err != nil || len(p) < 3 || len(p) > maxMotionPacket || key != (p[0]&1 == 0) || (i == 0 && !key) {
			t.Fatal(i, len(p), key, err)
		}
	}
}
