package eventbus

import (
	"context"
	"errors"
	"testing"
	"time"

	"nelvi/internal/protocol"
)

func TestLocalPublishReplayAndIdempotency(t *testing.T) {
	bus := NewLocal(2)
	t.Cleanup(func() { _ = bus.Close() })
	ctx := context.Background()
	first, err := bus.Publish(ctx, "same", "one", map[string]any{"n": 1})
	if err != nil {
		t.Fatal(err)
	}
	duplicate, err := bus.Publish(ctx, "same", "one", map[string]any{"n": 999})
	if err != nil {
		t.Fatal(err)
	}
	if duplicate.Cursor != first.Cursor || duplicate.ID != first.ID {
		t.Fatalf("idempotent publish changed event: %#v %#v", first, duplicate)
	}
	second, _ := bus.Publish(ctx, "two", "two", 2)
	third, _ := bus.Publish(ctx, "three", "three", 3)
	if second.Cursor != 2 || third.Cursor != 3 {
		t.Fatalf("unexpected cursors %d %d", second.Cursor, third.Cursor)
	}
	earliest, latest, err := bus.Bounds(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if earliest != 2 || latest != 3 {
		t.Fatalf("unexpected bounds %d..%d", earliest, latest)
	}
	events, err := bus.Replay(ctx, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].ID != "two" || events[1].ID != "three" {
		t.Fatalf("unexpected replay %#v", events)
	}
}

func TestLocalConsumerGroupResumesFromAcknowledgedCursor(t *testing.T) {
	bus := NewLocal(16)
	t.Cleanup(func() { _ = bus.Close() })
	_, _ = bus.Publish(context.Background(), "one", "topic", 1)
	_, _ = bus.Publish(context.Background(), "two", "topic", 2)

	ctx, cancel := context.WithCancel(context.Background())
	seen := make([]string, 0, 2)
	done := make(chan error, 1)
	go func() {
		done <- bus.Consume(ctx, ConsumerOptions{Group: "group-a", BatchSize: 1, PollInterval: time.Millisecond}, func(event protocol.Event) error {
			seen = append(seen, event.ID)
			if len(seen) == 2 {
				cancel()
			}
			return nil
		})
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("consume: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("consumer did not stop")
	}
	if len(seen) != 2 || seen[0] != "one" || seen[1] != "two" {
		t.Fatalf("unexpected first delivery %#v", seen)
	}

	_, _ = bus.Publish(context.Background(), "three", "topic", 3)
	sentinel := errors.New("delivered")
	err := bus.Consume(context.Background(), ConsumerOptions{Group: "group-a", BatchSize: 10, PollInterval: time.Millisecond}, func(event protocol.Event) error {
		if event.ID != "three" {
			t.Fatalf("consumer replayed acknowledged event %q", event.ID)
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("unexpected consume result: %v", err)
	}
	// The failed handler did not acknowledge the cursor, so the event is
	// delivered again on the next attempt (at-least-once semantics).
	err = bus.Consume(context.Background(), ConsumerOptions{Group: "group-a", BatchSize: 10, PollInterval: time.Millisecond}, func(event protocol.Event) error {
		if event.ID != "three" {
			t.Fatalf("failed event was not redelivered: %q", event.ID)
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("unexpected redelivery result: %v", err)
	}
}

func TestLocalCleanup(t *testing.T) {
	bus := NewLocal(16)
	t.Cleanup(func() { _ = bus.Close() })
	_, _ = bus.Publish(context.Background(), "old", "topic", 1)
	removed, err := bus.Cleanup(context.Background(), time.Now().UTC().Add(time.Second), 10)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Fatalf("removed=%d", removed)
	}
}
