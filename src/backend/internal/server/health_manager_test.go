package server

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestRC649HealthManagerOnlyRecoversAfterFailureSignal(t *testing.T) {
	var probes atomic.Int64
	var failing atomic.Bool
	m := newHealthManager(100*time.Millisecond, 5*time.Millisecond, 20*time.Millisecond)
	m.register("dependency", true, "test", func(context.Context) error {
		probes.Add(1)
		if failing.Load() {
			return errors.New("down")
		}
		return nil
	})
	m.probeAll(context.Background())
	if got := probes.Load(); got != 1 {
		t.Fatalf("initial probes=%d want=1", got)
	}
	// A healthy manager has no periodic probe loop of its own.
	time.Sleep(15 * time.Millisecond)
	if got := probes.Load(); got != 1 {
		t.Fatalf("healthy dependency was polled: probes=%d", got)
	}

	failing.Store(true)
	m.observeFailure("dependency", errors.New("operation failed"))
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { defer close(done); m.run(stop) }()

	deadline := time.Now().Add(250 * time.Millisecond)
	for probes.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if probes.Load() < 2 {
		close(stop)
		<-done
		t.Fatal("failure signal did not trigger recovery probe")
	}

	failing.Store(false)
	deadline = time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		deps, ready, _ := m.snapshot()
		if ready && deps["dependency"].Status == healthOK {
			close(stop)
			<-done
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	close(stop)
	<-done
	t.Fatal("dependency did not recover through backoff probes")
}
