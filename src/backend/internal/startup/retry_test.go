package startup

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRetryRecoversTransientDependency(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	calls := 0
	got, err := Retry(ctx, "test", time.Millisecond, 2*time.Millisecond, func() (int, error) {
		calls++
		if calls < 4 {
			return 0, errors.New("unavailable")
		}
		return 42, nil
	})
	if err != nil || got != 42 || calls != 4 {
		t.Fatalf("got %d %v calls=%d", got, err, calls)
	}
}
func TestRetryCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	_, err := Retry(ctx, "test", time.Hour, time.Hour, func() (int, error) { calls++; cancel(); return 0, errors.New("offline") })
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("%v calls=%d", err, calls)
	}
}
