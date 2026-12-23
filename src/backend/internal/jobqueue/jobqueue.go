// Package jobqueue defines Nelvi's durable worker-queue contract. The current
// repository adapter preserves the existing worker persistence and lifecycle
// rules while exposing lease-based claims required by distributed workers.
package jobqueue

import (
	"context"
	"time"

	"nelvi/internal/persistence"
	"nelvi/internal/store"
)

type Queue interface {
	Enqueue(context.Context, store.EnqueueJobInput, store.MutationMeta) (store.WorkerJob, bool, error)
	Claim(context.Context, time.Time, string, time.Duration) (store.WorkerJob, bool, error)
	ClaimID(context.Context, string, time.Time, string, time.Duration) (store.WorkerJob, bool, error)
	Renew(context.Context, string, string, time.Time, time.Duration) (store.WorkerJob, error)
	Complete(context.Context, string, string, any) (store.WorkerJob, error)
	Fail(context.Context, string, string, string, string, bool, time.Duration, time.Duration) (store.WorkerJob, error)
	Progress(context.Context, string, string, store.JobProgress) (store.WorkerJob, error)
	Cancel(context.Context, string) (store.WorkerJob, error)
	Retry(context.Context, string) (store.WorkerJob, error)
	RecoverExpired(context.Context, time.Time) (int, error)
	Get(context.Context, string) (store.WorkerJob, bool, error)
	GetForOrganization(context.Context, string, string) (store.WorkerJob, bool, error)
	List(context.Context, int, string) ([]store.WorkerJob, error)
	ListForOrganization(context.Context, string, int, string) ([]store.WorkerJob, error)
	Counts(context.Context) (map[string]int, error)
	CountsForOrganization(context.Context, string) (map[string]int, error)
	Cleanup(context.Context, time.Time) (int, error)
	Health(context.Context) error
	Close() error
	Backend() string
}

type RepositoryQueue struct {
	store   persistence.JobStore
	backend string
}

func NewRepository(dataStore persistence.JobStore, backend string) *RepositoryQueue {
	if backend == "" {
		backend = "persistence"
	}
	return &RepositoryQueue{store: dataStore, backend: backend}
}

func (q *RepositoryQueue) Backend() string              { return q.backend }
func (q *RepositoryQueue) Health(context.Context) error { return nil }
func (q *RepositoryQueue) Close() error                 { return nil }
func (q *RepositoryQueue) Enqueue(ctx context.Context, input store.EnqueueJobInput, meta store.MutationMeta) (store.WorkerJob, bool, error) {
	return q.store.EnqueueJob(ctx, input, meta)
}
func (q *RepositoryQueue) Claim(ctx context.Context, now time.Time, owner string, lease time.Duration) (store.WorkerJob, bool, error) {
	return q.store.ClaimNextJobLease(ctx, now, owner, lease)
}
func (q *RepositoryQueue) ClaimID(ctx context.Context, id string, now time.Time, owner string, lease time.Duration) (store.WorkerJob, bool, error) {
	return q.store.ClaimJobLease(ctx, id, now, owner, lease)
}
func (q *RepositoryQueue) Renew(ctx context.Context, id, owner string, now time.Time, lease time.Duration) (store.WorkerJob, error) {
	return q.store.RenewJobLease(ctx, id, owner, now, lease)
}
func (q *RepositoryQueue) Complete(ctx context.Context, id, owner string, result any) (store.WorkerJob, error) {
	return q.store.CompleteJobLease(ctx, id, owner, result)
}
func (q *RepositoryQueue) Fail(ctx context.Context, id, owner, code, message string, retryable bool, base, max time.Duration) (store.WorkerJob, error) {
	return q.store.FailJobLease(ctx, id, owner, code, message, retryable, base, max)
}
func (q *RepositoryQueue) Progress(ctx context.Context, id, owner string, progress store.JobProgress) (store.WorkerJob, error) {
	return q.store.UpdateJobProgressLease(ctx, id, owner, progress)
}
func (q *RepositoryQueue) Cancel(ctx context.Context, id string) (store.WorkerJob, error) {
	return q.store.RequestJobCancel(ctx, id)
}
func (q *RepositoryQueue) Retry(ctx context.Context, id string) (store.WorkerJob, error) {
	return q.store.RetryJob(ctx, id)
}
func (q *RepositoryQueue) RecoverExpired(ctx context.Context, now time.Time) (int, error) {
	return q.store.RecoverExpiredWorkerJobs(ctx, now)
}
func (q *RepositoryQueue) Get(ctx context.Context, id string) (store.WorkerJob, bool, error) {
	return q.store.WorkerJob(ctx, id)
}
func (q *RepositoryQueue) GetForOrganization(ctx context.Context, org, id string) (store.WorkerJob, bool, error) {
	return q.store.WorkerJobForOrganization(ctx, org, id)
}
func (q *RepositoryQueue) List(ctx context.Context, limit int, state string) ([]store.WorkerJob, error) {
	return q.store.ListWorkerJobs(ctx, limit, state)
}
func (q *RepositoryQueue) ListForOrganization(ctx context.Context, org string, limit int, state string) ([]store.WorkerJob, error) {
	return q.store.ListWorkerJobsForOrganization(ctx, org, limit, state)
}
func (q *RepositoryQueue) Counts(ctx context.Context) (map[string]int, error) {
	return q.store.WorkerCounts(ctx)
}
func (q *RepositoryQueue) CountsForOrganization(ctx context.Context, org string) (map[string]int, error) {
	return q.store.WorkerCountsForOrganization(ctx, org)
}
func (q *RepositoryQueue) Cleanup(ctx context.Context, before time.Time) (int, error) {
	return q.store.CleanupWorkerJobs(ctx, before)
}
