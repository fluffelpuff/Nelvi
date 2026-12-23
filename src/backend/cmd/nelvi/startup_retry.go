package main

import (
	"context"
	"nelvi/internal/startup"
	"time"
)

func retryStartup[T any](ctx context.Context, name string, minDelay, maxDelay time.Duration, open func() (T, error)) (T, error) {
	return startup.Retry(ctx, name, minDelay, maxDelay, open)
}
