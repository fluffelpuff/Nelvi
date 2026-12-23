package server

import (
	"testing"

	"nelvi/internal/eventbus"
)

// A cursor from an earlier event store lies beyond the newest event. The
// client cannot know what it missed, so the welcome must report a gap.
func TestReplayCursorBeyondLatestIsGap(t *testing.T) {
	bus := eventbus.NewLocal(16)
	for i := 0; i < 2; i++ {
		if _, err := bus.PublishScoped(t.Context(), "", "test.topic", "", map[string]any{"n": i}); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{eventBus: bus}
	s.cfg.EventReplayCapacity = 16
	info, events := s.replaySince(50, &client{}, true)
	if !info.Gap || len(events) != 0 || info.LatestCursor != 2 {
		t.Fatalf("replay beyond latest = %+v (%d events), want gap with latest 2", info, len(events))
	}
	info, _ = s.replaySince(2, &client{}, true)
	if info.Gap {
		t.Fatalf("current cursor reported as gap: %+v", info)
	}
}
