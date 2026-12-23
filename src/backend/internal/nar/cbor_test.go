package nar

import (
	"bytes"
	"testing"
)

func TestCanonicalCBORMapOrder(t *testing.T) {
	got, err := EncodeCanonical(map[string]any{"aa": uint64(1), "b": uint64(2), "a": uint64(3)})
	if err != nil {
		t.Fatal(err)
	}
	// Canonical map ordering is by encoded key length and then lexical bytes:
	// "a", "b", "aa".
	want := []byte{0xa3, 0x61, 'a', 0x03, 0x61, 'b', 0x02, 0x62, 'a', 'a', 0x01}
	if !bytes.Equal(got, want) {
		t.Fatalf("unexpected encoding: %x", got)
	}
}

func TestDecodeCanonicalRejectsNonCanonicalInteger(t *testing.T) {
	// 1 encoded with an unnecessary uint8 payload.
	if _, err := DecodeCanonical([]byte{0x18, 0x01}); err == nil {
		t.Fatal("expected non-canonical integer rejection")
	}
}

func TestDecodeCanonicalRejectsIndefiniteLengthAndFloat(t *testing.T) {
	if _, err := DecodeCanonical([]byte{0x9f, 0xff}); err == nil {
		t.Fatal("expected indefinite-length rejection")
	}
	if _, err := DecodeCanonical([]byte{0xfa, 0x3f, 0x80, 0x00, 0x00}); err == nil {
		t.Fatal("expected float rejection")
	}
}

func TestDecodeCanonicalRejectsNonTextMapKey(t *testing.T) {
	if _, err := DecodeCanonical([]byte{0xa1, 0x01, 0x02}); err == nil {
		t.Fatal("expected non-text map key rejection")
	}
}
