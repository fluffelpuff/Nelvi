package pgclient

import (
	"testing"
	"time"
)

func TestFormatArgTimeUsesRFC3339NanoUTC(t *testing.T) {
	value := time.Date(2026, time.October, 3, 18, 11, 12, 345678901, time.FixedZone("CEST", 2*60*60))
	got := formatArg(value)
	want := "2026-10-03T16:11:12.345678901Z"
	if got != want {
		t.Fatalf("formatArg(time.Time) = %q, want %q", got, want)
	}
}
