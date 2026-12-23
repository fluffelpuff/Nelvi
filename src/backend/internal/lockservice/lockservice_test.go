package lockservice

import (
	"context"
	"errors"
	"nelvi/internal/statebackend"
	"sync/atomic"
	"testing"
	"time"
)

func TestLocalSerializesSameKey(t *testing.T) {
	locks := NewLocal()
	guard, err := locks.Acquire(context.Background(), "same")
	if err != nil {
		t.Fatal(err)
	}
	release := guard.Release
	var entered atomic.Bool
	done := make(chan struct{})
	go func() {
		guard, err := locks.Acquire(context.Background(), "same")
		if err != nil {
			t.Error(err)
			close(done)
			return
		}
		unlock := guard.Release
		entered.Store(true)
		unlock()
		close(done)
	}()
	time.Sleep(20 * time.Millisecond)
	if entered.Load() {
		t.Fatal("second holder entered before release")
	}
	release()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("second holder did not acquire lock")
	}
}

func TestLocalAcquireCancelledDoesNotStealOrLeakLock(t *testing.T) {
	l := NewLocal()
	g, err := l.Acquire(context.Background(), "k")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()
	if next, err := l.Acquire(ctx, "k"); err == nil {
		next.Release()
		t.Fatal("acquired an owned lock")
	}
	g.Release()
	g.Release()
	next, err := l.Acquire(context.Background(), "k")
	if err != nil {
		t.Fatal(err)
	}
	next.Release()
}
func TestGuardInvalidatedOnFailedProbe(t *testing.T) {
	var releases atomic.Int32
	g := NewGuard(context.Background(), func() { releases.Add(1) }, 5*time.Millisecond, func(context.Context) error { return context.DeadlineExceeded })
	select {
	case <-g.Context().Done():
	case <-time.After(time.Second):
		t.Fatal("guard not invalidated")
	}
	g.Release()
	g.Release()
	if releases.Load() != 1 {
		t.Fatal("release not idempotent")
	}
}

func TestS1FinalValidateNestedGuardAtCommit(t *testing.T) {
	var probes atomic.Int32
	outer := NewGuard(context.Background(), func() {}, time.Hour, func(context.Context) error { probes.Add(1); return context.DeadlineExceeded })
	defer outer.Release()
	inner := NewGuard(outer.Context(), func() {}, 0, nil)
	defer inner.Release()
	if err := Validate(inner.Context()); err == nil {
		t.Fatal("lost outer authority accepted")
	}
	if probes.Load() != 1 || inner.Context().Err() == nil {
		t.Fatal("nested guard not invalidated")
	}
}

func TestS103GuardRetainsAuthorityLossCause(t *testing.T) {
	underlying := errors.New("probe failed")
	outer := NewGuard(context.Background(), func() {}, time.Hour, func(context.Context) error { return underlying })
	defer outer.Release()
	inner := NewGuard(outer.Context(), func() {}, 0, nil)
	defer inner.Release()
	if err := Validate(inner.Context()); !errors.Is(err, statebackend.ErrLockLost) || !errors.Is(err, underlying) {
		t.Fatalf("probe cause lost: %v", err)
	}
	if err := ContextError(inner.Context()); !errors.Is(err, statebackend.ErrLockLost) || !errors.Is(err, context.Canceled) {
		t.Fatalf("nested cause lost: %v", err)
	}
	parent, cancel := context.WithCancel(context.Background())
	local := NewGuard(parent, func() {}, 0, nil)
	defer local.Release()
	cancel()
	if err := Validate(local.Context()); !errors.Is(err, context.Canceled) || errors.Is(err, statebackend.ErrLockLost) {
		t.Fatalf("caller cancellation misclassified: %v", err)
	}
}
