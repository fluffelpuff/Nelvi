package server

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"nelvi/internal/protocol"
	"nelvi/internal/systemmetrics"
)

type countingPerformanceProvider struct{ calls atomic.Int64 }

func (p *countingPerformanceProvider) Snapshot(context.Context) (systemmetrics.Snapshot, error) {
	p.calls.Add(1)
	return systemmetrics.Snapshot{Available: true, Provider: "test", SampledAt: time.Now().UTC(), Containers: []systemmetrics.Container{}}, nil
}

func TestPerformanceHubCollectsWithoutSubscribers(t *testing.T) {
	p := &countingPerformanceProvider{}
	h := &performanceHub{provider: p, interval: 20 * time.Millisecond, subscribers: map[string]performanceSubscriber{}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); h.loop(ctx) }()
	deadline := time.After(2 * time.Second)
	for p.calls.Load() < 2 {
		select {
		case <-deadline:
			cancel()
			<-done
			t.Fatal("Core did not poll with no Performance windows")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	snapshot := h.snapshot(context.Background())
	if !snapshot.Available || !snapshot.MetricsReady || !snapshot.Cached {
		t.Errorf("cached Core snapshot not ready: %+v", snapshot)
	}
	cancel()
	<-done
}

func TestPerformanceSubscriptionsDoNotTriggerDockerPolling(t *testing.T) {
	p := &countingPerformanceProvider{}
	h := &performanceHub{provider: p, interval: time.Hour, subscribers: map[string]performanceSubscriber{}}
	h.deliver(systemmetrics.Snapshot{Available: true, Provider: "test", SampledAt: time.Now().UTC()})
	c := &client{}
	ctx := &protocol.ClientContext{AppID: "nelvi.performance", AppInstanceID: "perf-1"}
	first, initial, err := h.subscribe(c, ctx)
	if err != nil || first == "" || !initial.MetricsReady {
		t.Fatalf("initial Core snapshot: id=%q snapshot=%+v err=%v", first, initial, err)
	}
	second, _, err := h.subscribe(c, ctx)
	if err != nil || second != first {
		t.Fatalf("duplicate subscription created another ID %q vs %q: %v", first, second, err)
	}
	if got := p.calls.Load(); got != 0 {
		t.Fatalf("app requests triggered %d Docker polls", got)
	}
	if !h.unsubscribe(c, first) {
		t.Fatal("unsubscribe failed")
	}
	h.mu.Lock()
	count := len(h.subscribers)
	h.mu.Unlock()
	if count != 0 {
		t.Fatalf("subscribers=%d want 0", count)
	}
}

func TestNewPerformanceHubClampsCollectionInterval(t *testing.T) {
	if got := newPerformanceHub("", "", 10*time.Millisecond).interval; got != time.Second {
		t.Fatalf("short interval=%s", got)
	}
	if got := newPerformanceHub("", "", time.Minute).interval; got != 30*time.Second {
		t.Fatalf("long interval=%s", got)
	}
}

type liveCountingPerformanceProvider struct {
	snapshots atomic.Int64
	starts    atomic.Int64
	stops     atomic.Int64
}

func (p *liveCountingPerformanceProvider) Snapshot(context.Context) (systemmetrics.Snapshot, error) {
	p.snapshots.Add(1)
	return systemmetrics.Snapshot{Available: true, Provider: "test-live", SampledAt: time.Now().UTC(), Containers: []systemmetrics.Container{}}, nil
}
func (p *liveCountingPerformanceProvider) StartLive(context.Context) error {
	p.starts.Add(1)
	return nil
}
func (p *liveCountingPerformanceProvider) StopLive(context.Context) error { p.stops.Add(1); return nil }

func TestPerformanceHubMaintainsOneRemoteLiveLeaseRegardlessOfApps(t *testing.T) {
	p := &liveCountingPerformanceProvider{}
	h := &performanceHub{provider: p, interval: 25 * time.Millisecond, subscribers: map[string]performanceSubscriber{}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); h.loop(ctx) }()
	deadline := time.After(2 * time.Second)
	for p.snapshots.Load() < 2 {
		select {
		case <-deadline:
			cancel()
			<-done
			t.Fatal("background live collection did not run")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	a, b := &client{}, &client{}
	idA, _, err := h.subscribe(a, &protocol.ClientContext{AppInstanceID: "a"})
	if err != nil {
		t.Fatal(err)
	}
	idB, _, err := h.subscribe(b, &protocol.ClientContext{AppInstanceID: "b"})
	if err != nil {
		t.Fatal(err)
	}
	h.unsubscribe(a, idA)
	h.unsubscribe(b, idB)
	// Collection remains on after the last window is closed.
	before := p.snapshots.Load()
	deadline = time.After(time.Second)
	for p.snapshots.Load() <= before {
		select {
		case <-deadline:
			cancel()
			<-done
			t.Fatal("collection stopped after unsubscribe")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	if got := p.starts.Load(); got != 1 {
		t.Errorf("StartLive calls=%d want 1", got)
	}
	if got := p.stops.Load(); got != 0 {
		t.Errorf("StopLive called while Core still running: %d", got)
	}
	cancel()
	<-done
	if got := p.stops.Load(); got != 1 {
		t.Errorf("StopLive calls after shutdown=%d want 1", got)
	}
}

func TestPerformanceHubKeepsLastGoodDataOnError(t *testing.T) {
	h := &performanceHub{provider: &countingPerformanceProvider{}, interval: time.Second, subscribers: map[string]performanceSubscriber{}}
	valid := systemmetrics.Snapshot{Available: true, Provider: "test", SampledAt: time.Now().UTC(), Containers: []systemmetrics.Container{{ID: "redis", CPUCurrent: 0.83}}}
	h.deliver(valid)
	h.deliver(systemmetrics.Snapshot{Available: false, Error: "Get http://internal-agent?subscriptionId=secret: EOF"})
	snap := h.snapshot(context.Background())
	if !snap.Available || snap.MetricsReady || !snap.Cached {
		t.Fatalf("last-good data status wrong: %+v", snap)
	}
	if len(snap.Containers) != 1 || snap.Containers[0].CPUCurrent != 0.83 {
		t.Fatalf("lost last good measurements: %+v", snap.Containers)
	}
	if snap.Error != "" {
		t.Fatalf("leaked internal error to client: %q", snap.Error)
	}
}

func TestPerformanceHubRejectsOldSamples(t *testing.T) {
	h := &performanceHub{provider: &countingPerformanceProvider{}, interval: time.Second, subscribers: map[string]performanceSubscriber{}}
	h.deliver(systemmetrics.Snapshot{Available: true, SampledAt: time.Now().Add(-time.Minute)})
	snap := h.snapshot(context.Background())
	if snap.MetricsReady {
		t.Fatalf("stalled agent sample was reported as live: %+v", snap)
	}
}
