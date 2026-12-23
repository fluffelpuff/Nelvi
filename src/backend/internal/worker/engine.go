package worker

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"nelvi/internal/jobqueue"
	"nelvi/internal/store"
)

type Config struct {
	Concurrency        int
	PollInterval       time.Duration
	BaseBackoff        time.Duration
	MaxBackoff         time.Duration
	LeaseDuration      time.Duration
	LeaseRenewInterval time.Duration
	WorkerID           string
	Claim              func(context.Context, time.Time, string, time.Duration) (store.WorkerJob, bool, error)
}

type ExecutionError struct {
	Code      string
	Message   string
	Retryable bool
}

func (e *ExecutionError) Error() string {
	if e == nil {
		return "worker execution failed"
	}
	if e.Message != "" {
		return e.Message
	}
	return e.Code
}

type Executor func(context.Context, store.WorkerJob, func(store.JobProgress)) (any, *ExecutionError)
type OnUpdate func(store.WorkerJob)

type Status struct {
	Concurrency     int    `json:"concurrency"`
	WorkerID        string `json:"workerId"`
	QueueBackend    string `json:"queueBackend"`
	LeaseDurationMs int64  `json:"leaseDurationMs"`
	Active          int64  `json:"active"`
	Completed       uint64 `json:"completed"`
	Failed          uint64 `json:"failed"`
	Retried         uint64 `json:"retried"`
	Cancelled       uint64 `json:"cancelled"`
	Recovered       uint64 `json:"recovered"`
	PollIntervalMs  int64  `json:"pollIntervalMs"`
	BaseBackoffMs   int64  `json:"baseBackoffMs"`
	MaxBackoffMs    int64  `json:"maxBackoffMs"`
}

type Engine struct {
	cfg       Config
	queue     jobqueue.Queue
	workerID  string
	executor  Executor
	onUpdate  OnUpdate
	active    atomic.Int64
	completed atomic.Uint64
	failed    atomic.Uint64
	retried   atomic.Uint64
	cancelled atomic.Uint64
	recovered atomic.Uint64
	runningMu sync.Mutex
	running   map[string]context.CancelFunc
	wake      chan struct{}

	recoveryMu   sync.Mutex
	nextRecovery time.Time
}

func New(cfg Config, queue jobqueue.Queue, executor Executor, onUpdate OnUpdate) *Engine {
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 4
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 500 * time.Millisecond
	}
	if cfg.BaseBackoff <= 0 {
		cfg.BaseBackoff = time.Second
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = 5 * time.Minute
	}
	if cfg.LeaseDuration <= 0 {
		cfg.LeaseDuration = 60 * time.Second
	}
	if cfg.LeaseRenewInterval <= 0 {
		cfg.LeaseRenewInterval = cfg.LeaseDuration / 3
	}
	if cfg.LeaseRenewInterval <= 0 || cfg.LeaseRenewInterval >= cfg.LeaseDuration {
		cfg.LeaseRenewInterval = cfg.LeaseDuration / 2
	}
	if cfg.WorkerID == "" {
		cfg.WorkerID = fmt.Sprintf("worker-%d", time.Now().UTC().UnixNano())
	}
	return &Engine{cfg: cfg, queue: queue, workerID: cfg.WorkerID, executor: executor, onUpdate: onUpdate, running: map[string]context.CancelFunc{}, wake: make(chan struct{}, 1)}
}

func (e *Engine) Status() Status {
	return Status{Concurrency: e.cfg.Concurrency, WorkerID: e.workerID, QueueBackend: e.queue.Backend(), LeaseDurationMs: e.cfg.LeaseDuration.Milliseconds(), Active: e.active.Load(), Completed: e.completed.Load(), Failed: e.failed.Load(), Retried: e.retried.Load(), Cancelled: e.cancelled.Load(), Recovered: e.recovered.Load(), PollIntervalMs: e.cfg.PollInterval.Milliseconds(), BaseBackoffMs: e.cfg.BaseBackoff.Milliseconds(), MaxBackoffMs: e.cfg.MaxBackoff.Milliseconds()}
}

func (e *Engine) Wake() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

func (e *Engine) Cancel(ctx context.Context, jobID string) (store.WorkerJob, error) {
	job, err := e.queue.Cancel(ctx, jobID)
	if err != nil && !errors.Is(err, store.ErrJobStateConflict) {
		return job, err
	}
	e.runningMu.Lock()
	cancel := e.running[jobID]
	e.runningMu.Unlock()
	if cancel != nil {
		cancel()
	}
	e.notify(job)
	return job, err
}

func (e *Engine) Run(stop <-chan struct{}) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	now := time.Now().UTC()
	recovered, _ := e.queue.RecoverExpired(ctx, now)
	if recovered > 0 {
		e.recovered.Add(uint64(recovered))
	}
	e.recoveryMu.Lock()
	e.nextRecovery = now.Add(e.recoveryInterval())
	e.recoveryMu.Unlock()

	jobs := make(chan store.WorkerJob)
	slots := make(chan struct{}, e.cfg.Concurrency)

	var workers sync.WaitGroup
	for i := 0; i < e.cfg.Concurrency; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			e.workerSlot(ctx, jobs, slots)
		}()
	}

	var dispatcher sync.WaitGroup
	dispatcher.Add(1)
	go func() {
		defer dispatcher.Done()
		e.dispatch(ctx, jobs, slots)
	}()

	e.Wake()
	<-stop
	cancel()
	e.runningMu.Lock()
	for _, runningCancel := range e.running {
		runningCancel()
	}
	e.runningMu.Unlock()
	dispatcher.Wait()
	workers.Wait()
}

// dispatch is the only queue claimant in an Engine. Concurrency controls how
// many execution slots may be occupied, not how many idle queue consumers run.
func (e *Engine) dispatch(ctx context.Context, jobs chan<- store.WorkerJob, slots chan struct{}) {
	for {
		select {
		case <-ctx.Done():
			return
		case slots <- struct{}{}:
		}

		now := time.Now().UTC()
		e.recoverExpiredIfDue(ctx, now)
		claim := e.cfg.Claim
		if claim == nil {
			claim = e.queue.Claim
		}
		job, ok, err := claim(ctx, now, e.workerID, e.cfg.LeaseDuration)

		if err != nil || !ok {
			<-slots
			if !e.waitForWork(ctx, err != nil) {
				return
			}
			continue
		}
		e.notify(job)
		select {
		case <-ctx.Done():
			finishCtx, finishCancel := context.WithTimeout(context.Background(), 30*time.Second)
			updated, failErr := e.queue.Fail(finishCtx, job.ID, e.workerID, "WORKER_STOPPED", "Worker wurde beendet", true, e.cfg.BaseBackoff, e.cfg.MaxBackoff)
			finishCancel()
			if failErr == nil {
				if updated.State == store.JobRetry {
					e.retried.Add(1)
				}
				e.notify(updated)
			}
			<-slots
			return
		case jobs <- job:
		}
	}
}

func (e *Engine) workerSlot(ctx context.Context, jobs <-chan store.WorkerJob, slots chan struct{}) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-jobs:
			e.execute(ctx, job)
			<-slots
		}
	}
}

func (e *Engine) waitForWork(ctx context.Context, claimFailed bool) bool {
	// Redis Claim already blocks in XREADGROUP. Do not add another idle timer
	// after a normal empty read. Errors still back off to avoid a hot loop.
	if !claimFailed {
		if blocking, ok := e.queue.(interface{ ClaimBlocks() bool }); ok && blocking.ClaimBlocks() {
			return ctx.Err() == nil
		}
	}
	timer := time.NewTimer(e.cfg.PollInterval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-e.wake:
		return true
	case <-timer.C:
		return true
	}
}

func (e *Engine) recoveryInterval() time.Duration {
	interval := e.cfg.LeaseRenewInterval / 2
	if interval < 5*time.Second {
		return 5 * time.Second
	}
	if interval > 30*time.Second {
		return 30 * time.Second
	}
	return interval
}

func (e *Engine) recoverExpiredIfDue(ctx context.Context, now time.Time) {
	e.recoveryMu.Lock()
	if !e.nextRecovery.IsZero() && now.Before(e.nextRecovery) {
		e.recoveryMu.Unlock()
		return
	}
	e.nextRecovery = now.Add(e.recoveryInterval())
	e.recoveryMu.Unlock()

	recovered, err := e.queue.RecoverExpired(ctx, now)
	if err == nil && recovered > 0 {
		e.recovered.Add(uint64(recovered))
	}
}

func (e *Engine) execute(parent context.Context, job store.WorkerJob) {
	timeout := time.Duration(job.TimeoutMs) * time.Millisecond
	var ctx context.Context
	var cancel context.CancelFunc
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(parent, timeout)
	} else {
		ctx, cancel = context.WithCancel(parent)
	}
	e.runningMu.Lock()
	e.running[job.ID] = cancel
	e.runningMu.Unlock()
	leaseDone := make(chan struct{})
	go e.renewLease(ctx, cancel, job.ID, leaseDone)
	e.active.Add(1)
	defer func() {
		close(leaseDone)
		cancel()
		e.active.Add(-1)
		e.runningMu.Lock()
		delete(e.running, job.ID)
		e.runningMu.Unlock()
	}()

	report := func(progress store.JobProgress) {
		updated, err := e.queue.Progress(ctx, job.ID, e.workerID, progress)
		if err == nil {
			e.notify(updated)
		}
	}
	result, execErr := e.executor(ctx, job, report)
	if execErr == nil && ctx.Err() == nil {
		updated, err := e.queue.Complete(ctx, job.ID, e.workerID, result)
		if err == nil {
			e.completed.Add(1)
			e.notify(updated)
		}
		return
	}

	// Terminal lease bookkeeping survives cancellation of the execution itself.
	finishCtx, finishCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer finishCancel()
	code, message, retryable := "WORKER_EXECUTION_FAILED", "Worker-Ausführung fehlgeschlagen", false
	if execErr != nil {
		if execErr.Code != "" {
			code = execErr.Code
		}
		if execErr.Message != "" {
			message = execErr.Message
		}
		retryable = execErr.Retryable
	}
	if ctx.Err() != nil {
		current, found, readErr := e.queue.Get(finishCtx, job.ID)
		if readErr != nil || !found {
			return
		}
		if current.CancelRequested {
			code, message, retryable = "JOB_CANCELLED", "Job wurde abgebrochen", false
		} else if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			code, message, retryable = "WORKER_TIMEOUT", "Worker-Timeout erreicht", true
		} else {
			code, message, retryable = "WORKER_STOPPED", "Worker wurde beendet", true
		}
	}
	updated, err := e.queue.Fail(finishCtx, job.ID, e.workerID, code, message, retryable, e.cfg.BaseBackoff, e.cfg.MaxBackoff)
	if err == nil {
		switch updated.State {
		case store.JobRetry:
			e.retried.Add(1)
			e.Wake()
		case store.JobCancelled:
			e.cancelled.Add(1)
		default:
			e.failed.Add(1)
		}
		e.notify(updated)
	}
}

func (e *Engine) renewLease(ctx context.Context, cancel context.CancelFunc, jobID string, done <-chan struct{}) {
	ticker := time.NewTicker(e.cfg.LeaseRenewInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-done:
			return
		case now := <-ticker.C:
			job, err := e.queue.Renew(ctx, jobID, e.workerID, now.UTC(), e.cfg.LeaseDuration)
			if err != nil || job.CancelRequested {
				cancel()
				return
			}
		}
	}
}

func (e *Engine) notify(job store.WorkerJob) {
	if e.onUpdate != nil {
		e.onUpdate(job)
	}
}
