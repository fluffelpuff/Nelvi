package jobqueue

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"nelvi/internal/persistence"
	"nelvi/internal/redisclient"
	"nelvi/internal/store"
)

var ErrBackpressure = errors.New("distributed job queue backpressure limit reached")

type RedisOptions struct {
	URL        string
	Prefix     string
	PoolSize   int
	Timeout    time.Duration
	Consumer   string
	ClaimIdle  time.Duration
	MaxPending int64
}

const (
	redisJobReadBlock         = time.Second
	redisJobPromotionInterval = time.Second
	redisJobRecoveryInterval  = 30 * time.Second
	redisJobResyncInterval    = 30 * time.Second
)

type RedisQueue struct {
	store      persistence.JobStore
	pool       *redisclient.Pool
	ready      string
	delayed    string
	enqueued   string
	dead       string
	group      string
	consumer   string
	claimIdle  time.Duration
	maxPending int64

	maintenanceMu sync.Mutex
	nextPromote   time.Time
	nextAutoClaim time.Time
	nextResync    time.Time
}

func NewRedis(dataStore persistence.JobStore, opts RedisOptions) (*RedisQueue, error) {
	if dataStore == nil {
		return nil, errors.New("redis job queue requires a job store")
	}
	prefix := strings.Trim(strings.TrimSpace(opts.Prefix), ":")
	if prefix == "" {
		prefix = "nelvi"
	}
	if opts.Consumer == "" {
		opts.Consumer = "worker"
	}
	if opts.ClaimIdle <= 0 {
		opts.ClaimIdle = 30 * time.Second
	}
	if opts.MaxPending <= 0 {
		opts.MaxPending = 100000
	}
	pool, err := redisclient.Open(redisclient.Options{URL: opts.URL, PoolSize: opts.PoolSize, Timeout: opts.Timeout})
	if err != nil {
		return nil, err
	}
	q := &RedisQueue{store: dataStore, pool: pool, ready: prefix + ":jobs:ready", delayed: prefix + ":jobs:delayed", enqueued: prefix + ":jobs:enqueued", dead: prefix + ":jobs:dead", group: prefix + ":workers", consumer: sanitizeConsumer(opts.Consumer), claimIdle: opts.ClaimIdle, maxPending: opts.MaxPending}
	if _, err := pool.Command(context.Background(), "XGROUP", "CREATE", q.ready, q.group, "0-0", "MKSTREAM"); err != nil && !strings.Contains(err.Error(), "BUSYGROUP") {
		_ = pool.Close()
		return nil, err
	}
	if err := q.Health(context.Background()); err != nil {
		_ = pool.Close()
		return nil, err
	}
	return q, nil
}
func sanitizeConsumer(v string) string {
	v = strings.TrimSpace(v)
	v = strings.ReplaceAll(v, " ", "-")
	if v == "" {
		return "worker"
	}
	return v
}
func (q *RedisQueue) Backend() string                  { return "redis" }
func (q *RedisQueue) ClaimBlocks() bool                { return true }
func (q *RedisQueue) Health(ctx context.Context) error { return q.pool.Health(ctx) }
func (q *RedisQueue) Close() error                     { return q.pool.Close() }

func (q *RedisQueue) Enqueue(ctx context.Context, input store.EnqueueJobInput, meta store.MutationMeta) (store.WorkerJob, bool, error) {
	if err := q.checkBackpressure(ctx); err != nil {
		return store.WorkerJob{}, false, err
	}
	job, replay, err := q.store.EnqueueJob(ctx, input, meta)
	if err != nil {
		return job, replay, err
	}
	if job.State == store.JobQueued || job.State == store.JobRetry {
		if err := q.schedule(ctx, job); err != nil {
			return job, replay, err
		}
	}
	return job, replay, nil
}
func (q *RedisQueue) checkBackpressure(ctx context.Context) error {
	a, err := q.pool.Command(ctx, "SCARD", q.enqueued)
	if err != nil {
		return err
	}
	if a.Integer >= q.maxPending {
		return ErrBackpressure
	}
	return nil
}
func (q *RedisQueue) schedule(ctx context.Context, job store.WorkerJob) error {
	if job.ID == "" {
		return nil
	}
	now := time.Now().UTC()
	if job.State == store.JobRetry && !job.NextRunAt.IsZero() && job.NextRunAt.After(now) {
		script := `if redis.call('SADD',KEYS[1],ARGV[1]) == 1 then redis.call('ZADD',KEYS[2],ARGV[2],ARGV[1]); return 1 else return 0 end`
		_, err := q.pool.Command(ctx, "EVAL", script, "2", q.enqueued, q.delayed, job.ID, strconv.FormatInt(job.NextRunAt.UnixMilli(), 10))
		return err
	}
	script := `if redis.call('SADD',KEYS[1],ARGV[1]) == 1 then redis.call('XADD',KEYS[2],'*','job',ARGV[1]); return 1 else return 0 end`
	_, err := q.pool.Command(ctx, "EVAL", script, "2", q.enqueued, q.ready, job.ID)
	return err
}
func (q *RedisQueue) promoteDue(ctx context.Context, now time.Time, limit int) error {
	if limit <= 0 {
		limit = 128
	}
	script := `local ids=redis.call('ZRANGEBYSCORE',KEYS[1],'-inf',ARGV[1],'LIMIT',0,ARGV[2]); for _,id in ipairs(ids) do redis.call('ZREM',KEYS[1],id); redis.call('XADD',KEYS[2],'*','job',id); end; return ids`
	_, err := q.pool.Command(ctx, "EVAL", script, "2", q.delayed, q.ready, strconv.FormatInt(now.UnixMilli(), 10), strconv.Itoa(limit))
	return err
}
func (q *RedisQueue) Claim(ctx context.Context, now time.Time, owner string, lease time.Duration) (store.WorkerJob, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// Delayed promotion, abandoned-message recovery and repository resync are
	// bounded maintenance jobs. They must not run once per worker iteration.
	messages, err := q.runMaintenance(ctx, now, 1)
	if err != nil {
		return store.WorkerJob{}, false, err
	}
	if len(messages) == 0 {
		messages, err = q.readMessages(ctx, 1)
		if err != nil {
			return store.WorkerJob{}, false, err
		}
	}
	for _, m := range messages {
		job, ok, claimErr := q.store.ClaimJobLease(ctx, m.jobID, now, owner, lease)
		if claimErr != nil {
			return store.WorkerJob{}, false, claimErr
		}
		_, _ = q.pool.Command(ctx, "XACK", q.ready, q.group, m.streamID)
		_, _ = q.pool.Command(ctx, "XDEL", q.ready, m.streamID)
		_, _ = q.pool.Command(ctx, "SREM", q.enqueued, m.jobID)
		if ok {
			return job, true, nil
		}
		if job.ID != "" && (job.State == store.JobQueued || job.State == store.JobRetry) {
			_ = q.schedule(ctx, job)
		}
	}
	return store.WorkerJob{}, false, nil
}

// The durable repository remains authoritative; a queued Redis notification
// for this ID is harmless and is removed by the ordinary claim path later.
func (q *RedisQueue) ClaimID(ctx context.Context, id string, now time.Time, owner string, lease time.Duration) (store.WorkerJob, bool, error) {
	return q.store.ClaimJobLease(ctx, id, now, owner, lease)
}

type redisJobMessage struct{ streamID, jobID string }

func (q *RedisQueue) runMaintenance(ctx context.Context, now time.Time, count int) ([]redisJobMessage, error) {
	q.maintenanceMu.Lock()
	defer q.maintenanceMu.Unlock()

	if q.nextPromote.IsZero() || !now.Before(q.nextPromote) {
		if err := q.promoteDue(ctx, now, 128); err != nil {
			return nil, err
		}
		q.nextPromote = now.Add(redisJobPromotionInterval)
	}

	if q.nextAutoClaim.IsZero() || !now.Before(q.nextAutoClaim) {
		claimed, err := q.autoClaimMessages(ctx, count)
		if err != nil {
			return nil, err
		}
		q.nextAutoClaim = now.Add(redisJobAutoClaimInterval(q.claimIdle))
		if len(claimed) > 0 {
			return claimed, nil
		}
	}

	if q.nextResync.IsZero() || !now.Before(q.nextResync) {
		if err := q.resync(ctx, now, 128); err != nil {
			return nil, err
		}
		q.nextResync = now.Add(redisJobResyncInterval)
	}
	return nil, nil
}

func redisJobAutoClaimInterval(claimIdle time.Duration) time.Duration {
	if claimIdle <= 0 {
		claimIdle = redisJobRecoveryInterval
	}
	if claimIdle < 5*time.Second {
		return 5 * time.Second
	}
	if claimIdle > redisJobRecoveryInterval {
		return redisJobRecoveryInterval
	}
	return claimIdle
}

func (q *RedisQueue) autoClaimMessages(ctx context.Context, count int) ([]redisJobMessage, error) {
	idle := q.claimIdle.Milliseconds()
	if idle < 1000 {
		idle = 1000
	}
	claimed, err := q.pool.Command(ctx, "XAUTOCLAIM", q.ready, q.group, q.consumer, strconv.FormatInt(idle, 10), "0-0", "COUNT", strconv.Itoa(count))
	if err != nil {
		return nil, err
	}
	if claimed.Type == redisclient.ReplyArray && len(claimed.Array) >= 2 {
		return parseJobEntries(claimed.Array[1]), nil
	}
	return nil, nil
}

func (q *RedisQueue) readMessages(ctx context.Context, count int) ([]redisJobMessage, error) {
	v, err := q.pool.Command(ctx, "XREADGROUP", "GROUP", q.group, q.consumer, "COUNT", strconv.Itoa(count), "BLOCK", strconv.FormatInt(redisJobReadBlock.Milliseconds(), 10), "STREAMS", q.ready, ">")
	if err != nil {
		return nil, err
	}
	if v.Type == redisclient.ReplyNil {
		return nil, nil
	}
	if v.Type != redisclient.ReplyArray {
		return nil, nil
	}
	out := []redisJobMessage{}
	for _, stream := range v.Array {
		if stream.Type == redisclient.ReplyArray && len(stream.Array) >= 2 {
			out = append(out, parseJobEntries(stream.Array[1])...)
		}
	}
	return out, nil
}
func parseJobEntries(v redisclient.Value) []redisJobMessage {
	out := []redisJobMessage{}
	if v.Type != redisclient.ReplyArray {
		return out
	}
	for _, entry := range v.Array {
		if entry.Type != redisclient.ReplyArray || len(entry.Array) < 2 {
			continue
		}
		id, _ := entry.Array[0].Text()
		fields := entry.Array[1]
		jobID := ""
		if fields.Type == redisclient.ReplyArray {
			for i := 0; i+1 < len(fields.Array); i += 2 {
				k, _ := fields.Array[i].Text()
				if k == "job" {
					jobID, _ = fields.Array[i+1].Text()
				}
			}
		}
		if id != "" && jobID != "" {
			out = append(out, redisJobMessage{id, jobID})
		}
	}
	return out
}
func (q *RedisQueue) resync(ctx context.Context, now time.Time, limit int) error {
	for _, state := range []string{store.JobQueued, store.JobRetry} {
		jobs, err := q.store.ListWorkerJobs(ctx, limit, state)
		if err != nil {
			return err
		}
		for _, job := range jobs {
			if job.CancelRequested {
				continue
			}
			if err := q.schedule(ctx, job); err != nil {
				return err
			}
		}
	}
	return nil
}

func (q *RedisQueue) Renew(ctx context.Context, id, owner string, now time.Time, lease time.Duration) (store.WorkerJob, error) {
	return q.store.RenewJobLease(ctx, id, owner, now, lease)
}
func (q *RedisQueue) Complete(ctx context.Context, id, owner string, result any) (store.WorkerJob, error) {
	return q.store.CompleteJobLease(ctx, id, owner, result)
}
func (q *RedisQueue) Fail(ctx context.Context, id, owner, code, message string, retryable bool, base, max time.Duration) (store.WorkerJob, error) {
	job, err := q.store.FailJobLease(ctx, id, owner, code, message, retryable, base, max)
	if err != nil {
		return job, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if job.State == store.JobRetry {
		if e := q.schedule(ctx, job); e != nil {
			return job, e
		}
	} else if job.State == store.JobDead || job.State == store.JobFailed {
		_, _ = q.pool.Command(ctx, "XADD", q.dead, "MAXLEN", "~", "10000", "*", "job", job.ID, "organizationId", job.OrganizationID, "state", job.State, "errorCode", job.ErrorCode, "time", time.Now().UTC().Format(time.RFC3339Nano))
	}
	return job, nil
}
func (q *RedisQueue) Progress(ctx context.Context, id, owner string, p store.JobProgress) (store.WorkerJob, error) {
	return q.store.UpdateJobProgressLease(ctx, id, owner, p)
}
func (q *RedisQueue) Cancel(ctx context.Context, id string) (store.WorkerJob, error) {
	return q.store.RequestJobCancel(ctx, id)
}
func (q *RedisQueue) Retry(ctx context.Context, id string) (store.WorkerJob, error) {
	job, err := q.store.RetryJob(ctx, id)
	if err == nil {
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if e := q.schedule(ctx, job); e != nil {
			return job, e
		}
	}
	return job, err
}
func (q *RedisQueue) RecoverExpired(ctx context.Context, now time.Time) (int, error) {
	n, err := q.store.RecoverExpiredWorkerJobs(ctx, now)
	if err == nil && n > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		err = q.resync(ctx, now, 256)
	}
	return n, err
}
func (q *RedisQueue) Get(ctx context.Context, id string) (store.WorkerJob, bool, error) {
	return q.store.WorkerJob(ctx, id)
}
func (q *RedisQueue) GetForOrganization(ctx context.Context, org, id string) (store.WorkerJob, bool, error) {
	return q.store.WorkerJobForOrganization(ctx, org, id)
}
func (q *RedisQueue) List(ctx context.Context, limit int, state string) ([]store.WorkerJob, error) {
	return q.store.ListWorkerJobs(ctx, limit, state)
}
func (q *RedisQueue) ListForOrganization(ctx context.Context, org string, limit int, state string) ([]store.WorkerJob, error) {
	return q.store.ListWorkerJobsForOrganization(ctx, org, limit, state)
}
func (q *RedisQueue) Counts(ctx context.Context) (map[string]int, error) {
	return q.store.WorkerCounts(ctx)
}
func (q *RedisQueue) CountsForOrganization(ctx context.Context, org string) (map[string]int, error) {
	return q.store.WorkerCountsForOrganization(ctx, org)
}
func (q *RedisQueue) Cleanup(ctx context.Context, before time.Time) (int, error) {
	return q.store.CleanupWorkerJobs(ctx, before)
}

func (q *RedisQueue) Depth(ctx context.Context) (int64, error) {
	v, err := q.pool.Command(ctx, "SCARD", q.enqueued)
	if err != nil {
		return 0, err
	}
	return v.Integer, nil
}
func (q *RedisQueue) DeadLetterStream() string { return q.dead }
func (q *RedisQueue) String() string           { return fmt.Sprintf("redis job queue %s", q.ready) }
