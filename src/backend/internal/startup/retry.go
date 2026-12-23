package startup

import (
	"context"
	"log"
	"time"
)

func Retry[T any](ctx context.Context, name string, minDelay, maxDelay time.Duration, open func() (T, error)) (T, error) {
	var zero T
	if minDelay <= 0 {
		minDelay = 250 * time.Millisecond
	}
	if maxDelay < minDelay {
		maxDelay = minDelay
	}
	delay := minDelay
	attempt := 0
	for {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		attempt++
		value, err := open()
		if err == nil {
			if attempt > 1 {
				log.Printf("Nelvi startup dependency ready: %s after %d attempts", name, attempt)
			}
			return value, nil
		}
		// The dependency error may contain a DSN or connection credentials.
		log.Printf("Nelvi startup dependency unavailable: %s (attempt %d); retrying in %s", name, attempt, delay)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return zero, ctx.Err()
		case <-timer.C:
		}
		if delay < maxDelay {
			if delay > maxDelay/2 {
				delay = maxDelay
			} else {
				delay *= 2
			}
		}
	}
}
