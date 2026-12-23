package update

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"nelvi.host/internal/deployment"
)

func TestCoreFinalizationPendingWatchIsBounded(t *testing.T) {
	err := waitForCoreFinalization(context.Background(), 20*time.Millisecond, func(context.Context) (deployment.Status, error) {
		return deployment.Status{Phase: "pending"}, nil
	})
	if err == nil || !strings.Contains(err.Error(), "CORE_UPDATE_FINALIZATION_PENDING") {
		t.Fatalf("pending status did not end bounded observation: %v", err)
	}
	// The same operation may finish after the first observation expires.
	if err := waitForCoreFinalization(context.Background(), time.Second, func(context.Context) (deployment.Status, error) {
		return deployment.Status{Phase: "completed"}, nil
	}); err != nil {
		t.Fatalf("resumed completion rejected: %v", err)
	}
}

func TestCoreFinalizationWatchReportsFailureAndCancellation(t *testing.T) {
	err := waitForCoreFinalization(context.Background(), time.Second, func(context.Context) (deployment.Status, error) {
		return deployment.Status{Phase: "failed", Error: "FINALIZING_INVENTORY_CHANGED"}, nil
	})
	if err == nil || !strings.Contains(err.Error(), "FINALIZING_INVENTORY_CHANGED") {
		t.Fatalf("integrity failure lost: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = waitForCoreFinalization(ctx, time.Second, func(ctx context.Context) (deployment.Status, error) {
		return deployment.Status{}, ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
}
