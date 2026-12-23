package nms

// Opus packets carry one 20 ms stereo frame, independent of graphics.
const OpusPlayback uint32 = 2
const MaxOpusPacket = 1275

type opusEncoder interface {
	Encode([]byte) ([]byte, error)
	Close()
}
