package common

import (
	"encoding/binary"
	"errors"
	"io"
	"sync"
)

const HeaderSize = 32
const Version = 1
const MaxNGSPayload = 32 << 20
const MaxNGSClientMessage = 64 << 10
const MaxNMSPayload = 8192
const MaxRTCMessage = 16 << 10
const RTCFragmentHeaderSize = 32
const (
	MessageHello   uint16 = 1
	MessageWelcome uint16 = 2
	MessageError   uint16 = 3
	MessagePing    uint16 = 4
	MessagePong    uint16 = 5
	// NGSPrivateStart is accepted only on the manager-owned graphics stream.
	NGSPrivateStart   uint16 = 0x8001
	NGSPrivateFence   uint16 = 0x8002
	NGSPrivateFenced  uint16 = 0x8003
	NGSPrivateControl uint16 = 0x8004
	NGSPrivateApplied uint16 = 0x8005
)

var ErrWire = errors.New("native graphics: malformed wire envelope")

type Protocol uint8

const (
	NGS Protocol = iota + 1
	NMS
)

type Header struct {
	Protocol        Protocol
	Type            uint16
	Length          uint32
	Epoch, Sequence uint64
}

func (p Protocol) magic() string {
	switch p {
	case NGS:
		return "NGS1"
	case NMS:
		return "NMS1"
	}
	return ""
}
func (p Protocol) limit() uint32 {
	switch p {
	case NGS:
		return MaxNGSPayload
	case NMS:
		return MaxNMSPayload
	}
	return 0
}
func (h Header) validate(max uint32) error {
	if !h.Protocol.knownType(h.Type) || h.Length > h.Protocol.limit() || h.Length > max {
		return ErrWire
	}
	if h.Type == MessageHello {
		if h.Epoch != 0 || h.Sequence != 0 || (h.Length != 8 && !(h.Protocol == NGS && h.Length == 20)) {
			return ErrWire
		}
	} else if h.Epoch == 0 || h.Sequence == 0 {
		return ErrWire
	}
	if h.Type == NGSPrivateStart && (h.Protocol != NGS || h.Sequence != 1 || h.Length != 10) {
		return ErrWire
	}
	if h.Type == MessageWelcome && (h.Sequence != 1 || h.Length != 8) {
		return ErrWire
	}
	if (h.Type == MessagePing || h.Type == MessagePong) && h.Length != 8 {
		return ErrWire
	}
	return nil
}

// Marshal validates the common envelope. Owning protocol parsers must validate
// message type, direction, payload and state before any domain operation.
func (h Header) Marshal() ([HeaderSize]byte, error) {
	var b [HeaderSize]byte
	if e := h.validate(h.Protocol.limit()); e != nil {
		return b, e
	}
	copy(b[:4], h.Protocol.magic())
	binary.LittleEndian.PutUint16(b[4:6], Version)
	binary.LittleEndian.PutUint16(b[6:8], h.Type)
	binary.LittleEndian.PutUint32(b[12:16], h.Length)
	binary.LittleEndian.PutUint64(b[16:24], h.Epoch)
	binary.LittleEndian.PutUint64(b[24:32], h.Sequence)
	return b, nil
}
func ParseHeader(b []byte, p Protocol, max uint32) (Header, error) {
	if len(b) != HeaderSize || p.magic() == "" || string(b[:4]) != p.magic() || binary.LittleEndian.Uint16(b[4:6]) != Version || binary.LittleEndian.Uint32(b[8:12]) != 0 {
		return Header{}, ErrWire
	}
	h := Header{Protocol: p, Type: binary.LittleEndian.Uint16(b[6:8]), Length: binary.LittleEndian.Uint32(b[12:16]), Epoch: binary.LittleEndian.Uint64(b[16:24]), Sequence: binary.LittleEndian.Uint64(b[24:32])}
	if e := h.validate(max); e != nil {
		return Header{}, e
	}
	return h, nil
}

// ReadHeader does not allocate the payload. The caller must reserve its own
// budget first, read exactly Length bytes and validate the message semantics.
func ReadHeader(r io.Reader, p Protocol, max uint32) (Header, error) {
	var b [HeaderSize]byte
	if _, e := io.ReadFull(r, b[:]); e != nil {
		return Header{}, e
	}
	return ParseHeader(b[:], p, max)
}

// OrderedSequence is for a canonical ordered direction only, not the R3 RTC
// damage lane. Advance only after successful full payload validation.
type OrderedSequence struct {
	mu          sync.Mutex
	epoch, next uint64
	exhausted   bool
}

func NewOrderedSequence(epoch, next uint64) (*OrderedSequence, error) {
	if epoch == 0 || next == 0 {
		return nil, ErrIdentity
	}
	return &OrderedSequence{epoch: epoch, next: next}, nil
}
func (s *OrderedSequence) Advance(h Header) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.exhausted || h.Epoch != s.epoch || h.Sequence != s.next {
		return ErrWire
	}
	if s.next == ^uint64(0) {
		s.exhausted = true
	} else {
		s.next++
	}
	return nil
}

func (p Protocol) knownType(t uint16) bool {
	if p != NGS && p != NMS {
		return false
	}
	if t >= MessageHello && t <= MessagePong {
		return true
	}
	if p == NGS {
		// R3 adds Core-local metadata and input barriers, types 33–37.
		// Private routing must still deny these browser-only types.
		return t >= 16 && t <= 38 || (t >= NGSPrivateStart && t <= NGSPrivateApplied)
	}
	return t >= 16 && t <= 27
}

// ParseMessage checks exact framing for a binary message (not a Unix stream).
// Limit is the route-selected complete message cap including the header.
// This does not allocate or accept direction-/state-specific semantics.
func ParseMessage(message []byte, p Protocol, limit uint32) (Header, []byte, error) {
	if limit < HeaderSize || len(message) < HeaderSize || uint64(len(message)) > uint64(limit) {
		return Header{}, nil, ErrWire
	}
	h, err := ParseHeader(message[:HeaderSize], p, limit-HeaderSize)
	if err != nil || uint64(h.Length) != uint64(len(message)-HeaderSize) {
		return Header{}, nil, ErrWire
	}
	return h, message[HeaderSize:], nil
}
