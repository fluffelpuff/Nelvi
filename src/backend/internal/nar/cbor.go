package nar

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"unicode/utf8"
)

// NAR v1 deliberately uses a strict deterministic subset of RFC 8949 CBOR.
// Supported values: null, booleans, signed/unsigned integers, byte strings,
// UTF-8 text strings, arrays, and maps with text-string keys. Tags, floats,
// indefinite-length items and non-text map keys are rejected. This keeps every
// Nelvi artifact deterministic, simple to validate and safe to sign.

const maxCBORDepth = 64

func EncodeCanonical(v any) ([]byte, error) {
	var b bytes.Buffer
	if err := encodeValue(&b, v, 0); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func DecodeCanonical(data []byte) (any, error) {
	if len(data) == 0 {
		return nil, errors.New("empty CBOR document")
	}
	d := decoder{data: data}
	v, err := d.value(0)
	if err != nil {
		return nil, err
	}
	if d.off != len(data) {
		return nil, fmt.Errorf("trailing CBOR bytes at offset %d", d.off)
	}
	canonical, err := EncodeCanonical(v)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(canonical, data) {
		return nil, errors.New("CBOR document is not canonical NAR v1 encoding")
	}
	return v, nil
}

func encodeValue(b *bytes.Buffer, v any, depth int) error {
	if depth > maxCBORDepth {
		return errors.New("CBOR nesting exceeds NAR v1 limit")
	}
	switch x := v.(type) {
	case nil:
		b.WriteByte(0xf6)
	case bool:
		if x {
			b.WriteByte(0xf5)
		} else {
			b.WriteByte(0xf4)
		}
	case string:
		if !utf8.ValidString(x) {
			return errors.New("CBOR text is not valid UTF-8")
		}
		writeHead(b, 3, uint64(len(x)))
		b.WriteString(x)
	case []byte:
		writeHead(b, 2, uint64(len(x)))
		b.Write(x)
	case []any:
		writeHead(b, 4, uint64(len(x)))
		for _, item := range x {
			if err := encodeValue(b, item, depth+1); err != nil {
				return err
			}
		}
	case map[string]any:
		type pair struct {
			keyEncoded []byte
			key        string
		}
		pairs := make([]pair, 0, len(x))
		for key := range x {
			encoded, err := EncodeCanonical(key)
			if err != nil {
				return err
			}
			pairs = append(pairs, pair{keyEncoded: encoded, key: key})
		}
		sort.Slice(pairs, func(i, j int) bool {
			if len(pairs[i].keyEncoded) != len(pairs[j].keyEncoded) {
				return len(pairs[i].keyEncoded) < len(pairs[j].keyEncoded)
			}
			return bytes.Compare(pairs[i].keyEncoded, pairs[j].keyEncoded) < 0
		})
		writeHead(b, 5, uint64(len(pairs)))
		for _, p := range pairs {
			b.Write(p.keyEncoded)
			if err := encodeValue(b, x[p.key], depth+1); err != nil {
				return err
			}
		}
	case int:
		return encodeInt(b, int64(x))
	case int8:
		return encodeInt(b, int64(x))
	case int16:
		return encodeInt(b, int64(x))
	case int32:
		return encodeInt(b, int64(x))
	case int64:
		return encodeInt(b, x)
	case uint:
		writeHead(b, 0, uint64(x))
	case uint8:
		writeHead(b, 0, uint64(x))
	case uint16:
		writeHead(b, 0, uint64(x))
	case uint32:
		writeHead(b, 0, uint64(x))
	case uint64:
		writeHead(b, 0, x)
	default:
		return fmt.Errorf("unsupported NAR v1 CBOR value type %T", v)
	}
	return nil
}

func encodeInt(b *bytes.Buffer, v int64) error {
	if v >= 0 {
		writeHead(b, 0, uint64(v))
		return nil
	}
	writeHead(b, 1, uint64(-1-v))
	return nil
}

func writeHead(b *bytes.Buffer, major byte, n uint64) {
	prefix := major << 5
	switch {
	case n <= 23:
		b.WriteByte(prefix | byte(n))
	case n <= 0xff:
		b.WriteByte(prefix | 24)
		b.WriteByte(byte(n))
	case n <= 0xffff:
		b.WriteByte(prefix | 25)
		var raw [2]byte
		binary.BigEndian.PutUint16(raw[:], uint16(n))
		b.Write(raw[:])
	case n <= 0xffffffff:
		b.WriteByte(prefix | 26)
		var raw [4]byte
		binary.BigEndian.PutUint32(raw[:], uint32(n))
		b.Write(raw[:])
	default:
		b.WriteByte(prefix | 27)
		var raw [8]byte
		binary.BigEndian.PutUint64(raw[:], n)
		b.Write(raw[:])
	}
}

type decoder struct {
	data []byte
	off  int
}

func (d *decoder) value(depth int) (any, error) {
	if depth > maxCBORDepth {
		return nil, errors.New("CBOR nesting exceeds NAR v1 limit")
	}
	if d.off >= len(d.data) {
		return nil, ioErr(d.off)
	}
	initial := d.data[d.off]
	d.off++
	major := initial >> 5
	ai := initial & 0x1f

	if major == 7 {
		switch ai {
		case 20:
			return false, nil
		case 21:
			return true, nil
		case 22:
			return nil, nil
		default:
			return nil, fmt.Errorf("unsupported CBOR simple/float value at offset %d", d.off-1)
		}
	}
	if major == 6 {
		return nil, fmt.Errorf("CBOR tags are not permitted in NAR v1 at offset %d", d.off-1)
	}
	n, err := d.length(ai)
	if err != nil {
		return nil, err
	}
	switch major {
	case 0:
		return n, nil
	case 1:
		if n > uint64(^uint64(0)>>1) {
			return nil, fmt.Errorf("negative CBOR integer exceeds int64 at offset %d", d.off)
		}
		return -1 - int64(n), nil
	case 2:
		raw, err := d.take(n)
		if err != nil {
			return nil, err
		}
		out := make([]byte, len(raw))
		copy(out, raw)
		return out, nil
	case 3:
		raw, err := d.take(n)
		if err != nil {
			return nil, err
		}
		if !utf8.Valid(raw) {
			return nil, fmt.Errorf("invalid UTF-8 CBOR text at offset %d", d.off-len(raw))
		}
		return string(raw), nil
	case 4:
		if n > uint64(len(d.data)) {
			return nil, errors.New("CBOR array length is unreasonable")
		}
		arr := make([]any, 0, int(n))
		for i := uint64(0); i < n; i++ {
			item, err := d.value(depth + 1)
			if err != nil {
				return nil, err
			}
			arr = append(arr, item)
		}
		return arr, nil
	case 5:
		if n > uint64(len(d.data)) {
			return nil, errors.New("CBOR map length is unreasonable")
		}
		m := make(map[string]any, int(n))
		for i := uint64(0); i < n; i++ {
			keyValue, err := d.value(depth + 1)
			if err != nil {
				return nil, err
			}
			key, ok := keyValue.(string)
			if !ok {
				return nil, errors.New("NAR v1 CBOR maps require text-string keys")
			}
			if _, exists := m[key]; exists {
				return nil, fmt.Errorf("duplicate CBOR map key %q", key)
			}
			value, err := d.value(depth + 1)
			if err != nil {
				return nil, err
			}
			m[key] = value
		}
		return m, nil
	default:
		return nil, fmt.Errorf("unsupported CBOR major type %d", major)
	}
}

func (d *decoder) length(ai byte) (uint64, error) {
	switch {
	case ai <= 23:
		return uint64(ai), nil
	case ai == 24:
		raw, err := d.take(1)
		if err != nil {
			return 0, err
		}
		return uint64(raw[0]), nil
	case ai == 25:
		raw, err := d.take(2)
		if err != nil {
			return 0, err
		}
		return uint64(binary.BigEndian.Uint16(raw)), nil
	case ai == 26:
		raw, err := d.take(4)
		if err != nil {
			return 0, err
		}
		return uint64(binary.BigEndian.Uint32(raw)), nil
	case ai == 27:
		raw, err := d.take(8)
		if err != nil {
			return 0, err
		}
		return binary.BigEndian.Uint64(raw), nil
	case ai == 31:
		return 0, errors.New("indefinite-length CBOR items are not permitted in NAR v1")
	default:
		return 0, fmt.Errorf("reserved CBOR additional information %d", ai)
	}
}

func (d *decoder) take(n uint64) ([]byte, error) {
	if n > uint64(len(d.data)-d.off) {
		return nil, ioErr(d.off)
	}
	start := d.off
	d.off += int(n)
	return d.data[start:d.off], nil
}

func ioErr(off int) error {
	return fmt.Errorf("unexpected end of CBOR at offset %d", off)
}
