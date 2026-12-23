package server

import (
	"strings"
	"testing"
)

func TestEventMetricTopic(t *testing.T) {
	if got := eventMetricTopic("  runtime.status  "); got != "runtime.status" {
		t.Fatalf("trimmed topic=%q", got)
	}
	if got := eventMetricTopic("   "); got != "unknown" {
		t.Fatalf("empty topic=%q", got)
	}
	input := strings.Repeat("ä", 120)
	got := eventMetricTopic(input)
	if len([]rune(got)) != 96 {
		t.Fatalf("bounded topic runes=%d", len([]rune(got)))
	}
	if strings.ToValidUTF8(got, "") != got {
		t.Fatalf("bounded topic is not valid UTF-8")
	}
}
