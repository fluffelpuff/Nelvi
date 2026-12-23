package worker

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"nelvi/internal/jobqueue"
	"nelvi/internal/store"
)

func TestEngineExecutesPersistentJob(t *testing.T) {
	dataStore, _, err := store.Open(filepath.Join(t.TempDir(), "data"), "admin", "very-secure-password")
	if err != nil {
		t.Fatal(err)
	}
	admin := mustListUsers(t, dataStore)[0]
	job, _, err := dataStore.EnqueueJob(context.Background(), store.EnqueueJobInput{Type: "command", OwnerID: admin.ID, CommandID: "test.command", Payload: map[string]any{"x": 1}, MaxAttempts: 1}, store.MutationMeta{})
	if err != nil {
		t.Fatal(err)
	}
	engine := New(Config{Concurrency: 1, PollInterval: 10 * time.Millisecond}, jobqueue.NewRepository(dataStore, "local"), func(ctx context.Context, got store.WorkerJob, report func(store.JobProgress)) (any, *ExecutionError) {
		if got.ID != job.ID {
			t.Fatalf("wrong job: %s", got.ID)
		}
		report(store.JobProgress{Percent: 50, Phase: "test"})
		return map[string]any{"ok": true}, nil
	}, nil)
	stop := make(chan struct{})
	go engine.Run(stop)
	defer close(stop)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		current, _ := mustS1fWorkerJob(t, dataStore, job.ID)
		if current.State == store.JobSuccess {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	current, _ := mustS1fWorkerJob(t, dataStore, job.ID)
	t.Fatalf("job did not complete: %#v", current)
}

func TestEngineRetriesThenDeadLetters(t *testing.T) {
	dataStore, _, err := store.Open(filepath.Join(t.TempDir(), "data"), "admin", "very-secure-password")
	if err != nil {
		t.Fatal(err)
	}
	admin := mustListUsers(t, dataStore)[0]
	job, _, err := dataStore.EnqueueJob(context.Background(), store.EnqueueJobInput{Type: "command", OwnerID: admin.ID, CommandID: "test.command", Payload: map[string]any{}, MaxAttempts: 2, RetryStrategy: "fixed"}, store.MutationMeta{})
	if err != nil {
		t.Fatal(err)
	}
	engine := New(Config{Concurrency: 1, PollInterval: 5 * time.Millisecond, BaseBackoff: 5 * time.Millisecond, MaxBackoff: 10 * time.Millisecond}, jobqueue.NewRepository(dataStore, "local"), func(context.Context, store.WorkerJob, func(store.JobProgress)) (any, *ExecutionError) {
		return nil, &ExecutionError{Code: "TEMP", Message: "temporary", Retryable: true}
	}, nil)
	stop := make(chan struct{})
	go engine.Run(stop)
	defer close(stop)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		current, _ := mustS1fWorkerJob(t, dataStore, job.ID)
		if current.State == store.JobDead {
			if current.Attempts != 2 {
				t.Fatalf("attempts=%d", current.Attempts)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	current, _ := mustS1fWorkerJob(t, dataStore, job.ID)
	t.Fatalf("job did not dead-letter: %#v", current)
}

func TestEngineCancelsRunningJob(t *testing.T) {
	dataStore, _, err := store.Open(filepath.Join(t.TempDir(), "data"), "admin", "very-secure-password")
	if err != nil {
		t.Fatal(err)
	}
	admin := mustListUsers(t, dataStore)[0]
	job, _, err := dataStore.EnqueueJob(context.Background(), store.EnqueueJobInput{Type: "command", OwnerID: admin.ID, CommandID: "test.command", Payload: map[string]any{}, MaxAttempts: 1}, store.MutationMeta{})
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	engine := New(Config{Concurrency: 1, PollInterval: 5 * time.Millisecond}, jobqueue.NewRepository(dataStore, "local"), func(ctx context.Context, _ store.WorkerJob, _ func(store.JobProgress)) (any, *ExecutionError) {
		close(started)
		<-ctx.Done()
		return nil, nil
	}, nil)
	stop := make(chan struct{})
	go engine.Run(stop)
	defer close(stop)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not start job")
	}
	if _, err := engine.Cancel(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		current, _ := mustS1fWorkerJob(t, dataStore, job.ID)
		if current.State == store.JobCancelled {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	current, _ := mustS1fWorkerJob(t, dataStore, job.ID)
	t.Fatalf("job did not cancel: %#v", current)
}

func TestEngineRecoversInterruptedJob(t *testing.T) {
	dataStore, _, err := store.Open(filepath.Join(t.TempDir(), "data"), "admin", "very-secure-password")
	if err != nil {
		t.Fatal(err)
	}
	admin := mustListUsers(t, dataStore)[0]
	job, _, err := dataStore.EnqueueJob(context.Background(), store.EnqueueJobInput{Type: "command", OwnerID: admin.ID, CommandID: "test.command", Payload: map[string]any{}, MaxAttempts: 2}, store.MutationMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := dataStore.ClaimNextJob(context.Background(), time.Now().UTC()); err != nil || !ok {
		t.Fatalf("claim interrupted job: ok=%v err=%v", ok, err)
	}
	engine := New(Config{Concurrency: 1, PollInterval: 5 * time.Millisecond}, jobqueue.NewRepository(dataStore, "local"), func(context.Context, store.WorkerJob, func(store.JobProgress)) (any, *ExecutionError) {
		return map[string]any{"recovered": true}, nil
	}, nil)
	stop := make(chan struct{})
	go engine.Run(stop)
	defer close(stop)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		current, _ := mustS1fWorkerJob(t, dataStore, job.ID)
		if current.State == store.JobSuccess {
			if current.Attempts != 2 {
				t.Fatalf("expected recovered second attempt, got %d", current.Attempts)
			}
			if engine.Status().Recovered != 1 {
				t.Fatalf("expected recovered counter 1, got %d", engine.Status().Recovered)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	current, _ := mustS1fWorkerJob(t, dataStore, job.ID)
	t.Fatalf("recovered job did not finish: %#v", current)
}

type observedClaimQueue struct {
	jobqueue.Queue
	active atomic.Int32
	max    atomic.Int32
}

func (q *observedClaimQueue) Claim(ctx context.Context, now time.Time, owner string, lease time.Duration) (store.WorkerJob, bool, error) {
	active := q.active.Add(1)
	defer q.active.Add(-1)
	for {
		max := q.max.Load()
		if active <= max || q.max.CompareAndSwap(max, active) {
			break
		}
	}
	// Make concurrent Claim loops deterministic enough for this regression test.
	time.Sleep(15 * time.Millisecond)
	return q.Queue.Claim(ctx, now, owner, lease)
}

func TestEngineUsesSingleDispatcherWithConcurrentExecutionSlots(t *testing.T) {
	dataStore, _, err := store.Open(filepath.Join(t.TempDir(), "data"), "admin", "very-secure-password")
	if err != nil {
		t.Fatal(err)
	}
	admin := mustListUsers(t, dataStore)[0]
	for i := 0; i < 4; i++ {
		if _, _, err := dataStore.EnqueueJob(context.Background(), store.EnqueueJobInput{Type: "command", OwnerID: admin.ID, CommandID: "test.concurrent", Payload: map[string]any{"index": i}, MaxAttempts: 1}, store.MutationMeta{}); err != nil {
			t.Fatal(err)
		}
	}
	queue := &observedClaimQueue{Queue: jobqueue.NewRepository(dataStore, "local")}
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	engine := New(Config{Concurrency: 4, PollInterval: 5 * time.Millisecond}, queue, func(context.Context, store.WorkerJob, func(store.JobProgress)) (any, *ExecutionError) {
		started <- struct{}{}
		<-release
		return map[string]any{"ok": true}, nil
	}, nil)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		engine.Run(stop)
		close(done)
	}()
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
		select {
		case <-stop:
		default:
			close(stop)
		}
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("engine did not stop")
		}
	}()

	deadline := time.After(2 * time.Second)
	for i := 0; i < 4; i++ {
		select {
		case <-started:
		case <-deadline:
			t.Fatalf("only %d worker slots started", i)
		}
	}
	if got := queue.max.Load(); got != 1 {
		t.Fatalf("expected exactly one concurrent queue claimant, got %d", got)
	}
	if got := engine.Status().Active; got != 4 {
		t.Fatalf("expected four active execution slots, got %d", got)
	}
	close(release)
}
