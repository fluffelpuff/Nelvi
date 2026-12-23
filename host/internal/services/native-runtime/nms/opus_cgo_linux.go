//go:build linux && cgo && nelvi_opus

package nms

/*
#cgo pkg-config: opus
#include <opus.h>
static int nelvi_opus_config(OpusEncoder *e) {
 int r = opus_encoder_ctl(e, OPUS_SET_BITRATE(96000));
 if (r != OPUS_OK) return r;
 return opus_encoder_ctl(e, OPUS_SET_COMPLEXITY(4));
}
*/
import "C"
import (
	"encoding/binary"
	"errors"
	"unsafe"
)

type nativeOpusEncoder struct {
	handle  *C.OpusEncoder
	samples [PCMFrameSamples * 2]C.opus_int16
	packet  [MaxOpusPacket]byte
}

func newOpusEncoder() (opusEncoder, error) {
	var code C.int
	h := C.opus_encoder_create(48000, 2, C.OPUS_APPLICATION_AUDIO, &code)
	if h == nil || code != C.OPUS_OK {
		return nil, errors.New("NMS Opus encoder creation failed")
	}
	if C.nelvi_opus_config(h) != C.OPUS_OK {
		C.opus_encoder_destroy(h)
		return nil, errors.New("NMS Opus encoder configuration failed")
	}
	return &nativeOpusEncoder{handle: h}, nil
}
func (e *nativeOpusEncoder) Encode(p []byte) ([]byte, error) {
	if e.handle == nil || len(p) != PCMOutputBytes {
		return nil, errors.New("NMS Opus PCM input invalid")
	}
	for i := range e.samples {
		e.samples[i] = C.opus_int16(int16(binary.LittleEndian.Uint16(p[i*2:])))
	}
	n := int(C.opus_encode(e.handle, &e.samples[0], PCMFrameSamples, (*C.uchar)(unsafe.Pointer(&e.packet[0])), MaxOpusPacket))
	if n <= 0 || n > MaxOpusPacket {
		return nil, errors.New("NMS Opus encoding failed")
	}
	return e.packet[:n], nil
}
func (e *nativeOpusEncoder) Close() {
	if e.handle != nil {
		C.opus_encoder_destroy(e.handle)
		e.handle = nil
	}
}
