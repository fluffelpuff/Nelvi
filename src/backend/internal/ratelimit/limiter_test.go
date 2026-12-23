package ratelimit

import "testing"

func TestBurstLimit(t *testing.T) {
	l := New(60, 2)
	if !l.Allow("a") || !l.Allow("a") {
		t.Fatal("expected burst tokens")
	}
	if l.Allow("a") {
		t.Fatal("expected rate limit")
	}
	if !l.Allow("b") {
		t.Fatal("keys should be isolated")
	}
}
