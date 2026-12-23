package nwc

import (
	"encoding/binary"
	"errors"
	"nelvi.host/internal/services/native-runtime/common"
	"unicode/utf8"
)

// ArgKind is the Wayland XML wire argument vocabulary, not the NGS ABI.
// FD arguments consume no bytes in the message body.
type ArgKind string

var ErrArguments = errors.New("native graphics: invalid Wayland arguments")

const (
	IntArg    ArgKind = "int"
	UintArg   ArgKind = "uint"
	FixedArg  ArgKind = "fixed"
	StringArg ArgKind = "string"
	ObjectArg ArgKind = "object"
	NewIDArg  ArgKind = "new_id"
	ArrayArg  ArgKind = "array"
	FDArg     ArgKind = "fd"
)

type Argument struct {
	Kind      ArgKind
	Interface string
	Nullable  bool
}
type Value struct {
	Word    uint32
	Bytes   []byte
	Null    bool
	FDIndex int
}

// DecodeArguments validates complete body consumption before dispatch. String
// lengths include their NUL terminator; padding is not semantic. An untyped
// new_id has the special interface-string, version, id triple (registry.bind).
// Return the number of ancillary descriptors needed by this exact signature.
func DecodeArguments(body []byte, args []Argument) ([]Value, int, error) {
	values := make([]Value, 0, len(args))
	fdCount := 0
	word := func() (uint32, bool) {
		if len(body) < 4 {
			return 0, false
		}
		v := binary.NativeEndian.Uint32(body)
		body = body[4:]
		return v, true
	}
	variable := func(str, nullable bool) (Value, bool) {
		n, ok := word()
		if !ok {
			return Value{}, false
		}
		if str && n == 0 {
			return Value{Null: true}, nullable
		}
		padded := (uint64(n) + 3) &^ uint64(3)
		if padded > uint64(len(body)) {
			return Value{}, false
		}
		p := body[:int(n)]
		body = body[int(padded):]
		if str {
			if len(p) == 0 || p[len(p)-1] != 0 {
				return Value{}, false
			}
			p = p[:len(p)-1]
			for _, b := range p {
				if b == 0 {
					return Value{}, false
				}
			}
			if !utf8.Valid(p) {
				return Value{}, false
			}
		}
		return Value{Bytes: p}, true
	}
	for _, a := range args {
		switch a.Kind {
		case FDArg:
			if fdCount >= common.MaxFDsPerBatch {
				return nil, 0, ErrArguments
			}
			values = append(values, Value{FDIndex: fdCount})
			fdCount++
		case StringArg, ArrayArg:
			v, ok := variable(a.Kind == StringArg, a.Nullable)
			if !ok {
				return nil, 0, ErrArguments
			}
			values = append(values, v)
		case IntArg, UintArg, FixedArg, ObjectArg, NewIDArg:
			if a.Kind == NewIDArg && a.Interface == "" {
				v, ok := variable(true, false)
				if !ok || len(v.Bytes) == 0 {
					return nil, 0, ErrArguments
				}
				version, ok := word()
				if !ok || version == 0 {
					return nil, 0, ErrArguments
				}
				v.Word = version
				values = append(values, v)
			}
			v, ok := word()
			if !ok || (v == 0 && (a.Kind == NewIDArg || (a.Kind == ObjectArg && !a.Nullable))) {
				return nil, 0, ErrArguments
			}
			values = append(values, Value{Word: v, Null: v == 0 && a.Kind == ObjectArg})
		default:
			return nil, 0, ErrArguments
		}
	}
	if len(body) != 0 {
		return nil, 0, ErrArguments
	}
	return values, fdCount, nil
}
