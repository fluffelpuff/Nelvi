package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	JobQueued    = "queued"
	JobRunning   = "running"
	JobRetry     = "retry"
	JobSuccess   = "success"
	JobFailed    = "failed"
	JobDead      = "dead"
	JobCancelled = "cancelled"
)

type JobProgress struct {
	Current float64 `json:"current,omitempty"`
	Total   float64 `json:"total,omitempty"`
	Percent float64 `json:"percent,omitempty"`
	Phase   string  `json:"phase,omitempty"`
	Message string  `json:"message,omitempty"`
}

type WorkerJob struct {
	ID                   string          `json:"id"`
	OrganizationID       string          `json:"organizationId,omitempty"`
	Type                 string          `json:"type"`
	State                string          `json:"state"`
	Priority             int             `json:"priority"`
	OwnerID              string          `json:"ownerId"`
	OwnerUsername        string          `json:"ownerUsername,omitempty"`
	CommandID            string          `json:"commandId,omitempty"`
	Payload              json.RawMessage `json:"payload,omitempty"`
	Result               json.RawMessage `json:"result,omitempty"`
	Attempts             int             `json:"attempts"`
	MaxAttempts          int             `json:"maxAttempts"`
	RetryStrategy        string          `json:"retryStrategy,omitempty"`
	TimeoutMs            int             `json:"timeoutMs,omitempty"`
	NextRunAt            time.Time       `json:"nextRunAt,omitempty"`
	CreatedAt            time.Time       `json:"createdAt"`
	UpdatedAt            time.Time       `json:"updatedAt"`
	StartedAt            time.Time       `json:"startedAt,omitempty"`
	FinishedAt           time.Time       `json:"finishedAt,omitempty"`
	Progress             JobProgress     `json:"progress,omitempty"`
	ErrorCode            string          `json:"errorCode,omitempty"`
	ErrorMessage         string          `json:"errorMessage,omitempty"`
	CancelRequested      bool            `json:"cancelRequested,omitempty"`
	RequestID            string          `json:"requestId,omitempty"`
	TraceID              string          `json:"traceId,omitempty"`
	ClientKind           string          `json:"clientKind,omitempty"`
	ClientName           string          `json:"clientName,omitempty"`
	AppID                string          `json:"appId,omitempty"`
	BundleID             string          `json:"bundleId,omitempty"`
	ComponentID          string          `json:"componentId,omitempty"`
	ComponentKind        string          `json:"componentKind,omitempty"`
	ComponentSHA256      string          `json:"componentSha256,omitempty"`
	WorkerID             string          `json:"workerId,omitempty"`
	ContextScope         string          `json:"contextScope,omitempty"`
	AccessScope          string          `json:"accessScope,omitempty"`
	DelegatedPermissions []string        `json:"delegatedPermissions,omitempty"`
	LeaseOwner           string          `json:"leaseOwner,omitempty"`
	LeaseExpiresAt       time.Time       `json:"leaseExpiresAt,omitempty"`
}

type EnqueueJobInput struct {
	OrganizationID       string
	Type                 string
	Priority             int
	OwnerID              string
	OwnerUsername        string
	CommandID            string
	Payload              any
	MaxAttempts          int
	RetryStrategy        string
	TimeoutMs            int
	RequestID            string
	TraceID              string
	ClientKind           string
	ClientName           string
	AppID                string
	BundleID             string
	ComponentID          string
	ComponentKind        string
	ComponentSHA256      string
	WorkerID             string
	ContextScope         string
	AccessScope          string
	DelegatedPermissions []string
}

var ErrJobNotFound = errors.New("worker job not found")
var ErrJobStateConflict = errors.New("worker job state conflict")
var ErrJobLeaseConflict = errors.New("worker job lease conflict")

func JobCanCancel(job WorkerJob) bool {
	return !job.CancelRequested && (job.State == JobQueued || job.State == JobRetry || job.State == JobRunning)
}

func JobCanRetry(job WorkerJob) bool {
	return job.LeaseOwner == "" && job.LeaseExpiresAt.IsZero() && (job.State == JobFailed || job.State == JobDead || job.State == JobCancelled)
}

func JobCanRemove(job WorkerJob) bool {
	return JobCanRetry(job) || (job.State == JobSuccess && job.LeaseOwner == "" && job.LeaseExpiresAt.IsZero())
}

const legacyJobLeaseOwner = "legacy-worker"

func (s *Store) EnqueueJob(ctx context.Context, input EnqueueJobInput, meta MutationMeta) (WorkerJob, bool, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return WorkerJob{}, false, lockErr
	}
	defer s.mu.Unlock()
	marker, markerErr := s.validateScheduleMarkerLocked(meta)
	if markerErr != nil {
		return WorkerJob{}, false, markerErr
	}
	if raw, replay, err := s.idempotencyReplayLocked(meta); replay || err != nil {
		if err != nil {
			return WorkerJob{}, false, err
		}
		var job WorkerJob
		if err := json.Unmarshal(raw, &job); err != nil {
			return WorkerJob{}, false, fmt.Errorf("decode idempotent worker enqueue result: %w", err)
		}
		if job.AccessScope != strings.TrimSpace(input.AccessScope) || !slices.Equal(job.DelegatedPermissions, input.DelegatedPermissions) {
			return WorkerJob{}, false, ErrIdempotencyConflict
		}
		if marker != nil {
			before := cloneState(s.data)
			s.commitScheduleMarkerLocked(marker, job.ID)
			if err := s.persistMutationLocked(before); err != nil {
				return WorkerJob{}, false, err
			}
		}
		return cloneWorkerJob(job), true, nil
	}
	if strings.TrimSpace(input.Type) == "" || strings.TrimSpace(input.OwnerID) == "" {
		return WorkerJob{}, false, errors.New("job type and owner are required")
	}
	payload, err := json.Marshal(input.Payload)
	if err != nil {
		return WorkerJob{}, false, err
	}
	if len(payload) > 256*1024 {
		return WorkerJob{}, false, errors.New("job payload exceeds 256 KiB")
	}
	if input.Priority < -100 || input.Priority > 100 {
		return WorkerJob{}, false, errors.New("job priority must be between -100 and 100")
	}
	if input.MaxAttempts <= 0 {
		input.MaxAttempts = 1
	}
	if input.MaxAttempts > 100 {
		return WorkerJob{}, false, errors.New("job maxAttempts exceeds 100")
	}
	if input.RetryStrategy == "" {
		input.RetryStrategy = "fixed"
	}
	if input.RetryStrategy != "fixed" && input.RetryStrategy != "exponential" {
		return WorkerJob{}, false, errors.New("job retry strategy must be fixed or exponential")
	}
	nowValue := time.Now().UTC()
	job := WorkerJob{
		ID: "job-" + randomID(), OrganizationID: strings.TrimSpace(input.OrganizationID), Type: strings.TrimSpace(input.Type), State: JobQueued,
		Priority: input.Priority, OwnerID: strings.TrimSpace(input.OwnerID), OwnerUsername: strings.TrimSpace(input.OwnerUsername),
		CommandID: strings.TrimSpace(input.CommandID), Payload: append(json.RawMessage(nil), payload...), MaxAttempts: input.MaxAttempts,
		RetryStrategy: input.RetryStrategy, TimeoutMs: input.TimeoutMs, NextRunAt: nowValue, CreatedAt: nowValue, UpdatedAt: nowValue,
		Progress: JobProgress{Phase: "queued", Message: "Job wurde eingereiht"}, RequestID: strings.TrimSpace(input.RequestID), TraceID: strings.TrimSpace(input.TraceID),
		ClientKind: strings.TrimSpace(input.ClientKind), ClientName: strings.TrimSpace(input.ClientName), AppID: strings.TrimSpace(input.AppID),
		BundleID: strings.TrimSpace(input.BundleID), ComponentID: strings.TrimSpace(input.ComponentID), ComponentKind: strings.TrimSpace(input.ComponentKind), ComponentSHA256: strings.TrimSpace(input.ComponentSHA256), WorkerID: strings.TrimSpace(input.WorkerID), ContextScope: strings.TrimSpace(input.ContextScope), AccessScope: strings.TrimSpace(input.AccessScope), DelegatedPermissions: append([]string(nil), input.DelegatedPermissions...),
	}
	before := cloneState(s.data)
	s.data.WorkerJobs = append(s.data.WorkerJobs, job)
	s.commitScheduleMarkerLocked(marker, job.ID)
	if err := s.rememberIdempotencyLocked(meta, job); err != nil {
		s.data = before
		return WorkerJob{}, false, err
	}
	if err := s.persistMutationLocked(before); err != nil {
		return WorkerJob{}, false, err
	}
	return cloneWorkerJob(job), false, nil
}

func (s *Store) ClaimNextJob(ctx context.Context, nowValue time.Time) (WorkerJob, bool, error) {
	return s.ClaimNextJobLease(ctx, nowValue, legacyJobLeaseOwner, time.Nanosecond)
}

func (s *Store) ClaimNextJobLease(ctx context.Context, nowValue time.Time, leaseOwner string, leaseDuration time.Duration) (WorkerJob, bool, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return WorkerJob{}, false, lockErr
	}
	defer s.mu.Unlock()
	leaseOwner = strings.TrimSpace(leaseOwner)
	if leaseOwner == "" {
		return WorkerJob{}, false, errors.New("job lease owner is required")
	}
	if leaseDuration <= 0 {
		leaseDuration = time.Minute
	}
	index := -1
	for i := range s.data.WorkerJobs {
		job := s.data.WorkerJobs[i]
		if job.State != JobQueued && job.State != JobRetry {
			continue
		}
		if job.CancelRequested {
			continue
		}
		if !job.NextRunAt.IsZero() && job.NextRunAt.After(nowValue) {
			continue
		}
		if index < 0 || workerJobLess(job, s.data.WorkerJobs[index]) {
			index = i
		}
	}
	if index < 0 {
		return WorkerJob{}, false, nil
	}
	before := cloneState(s.data)
	job := &s.data.WorkerJobs[index]
	job.State = JobRunning
	job.Attempts++
	job.StartedAt = nowValue
	job.UpdatedAt = nowValue
	job.LeaseOwner = leaseOwner
	job.LeaseExpiresAt = nowValue.Add(leaseDuration)
	job.ErrorCode = ""
	job.ErrorMessage = ""
	job.Progress = JobProgress{Percent: 1, Phase: "running", Message: "Job wird ausgeführt"}
	if err := s.persistMutationLocked(before); err != nil {
		return WorkerJob{}, false, err
	}
	return cloneWorkerJob(*job), true, nil
}

func (s *Store) ClaimJobLease(ctx context.Context, id string, nowValue time.Time, leaseOwner string, leaseDuration time.Duration) (WorkerJob, bool, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return WorkerJob{}, false, lockErr
	}
	defer s.mu.Unlock()
	leaseOwner = strings.TrimSpace(leaseOwner)
	if leaseOwner == "" {
		return WorkerJob{}, false, errors.New("job lease owner is required")
	}
	if leaseDuration <= 0 {
		leaseDuration = time.Minute
	}
	index := s.workerJobIndexLocked(strings.TrimSpace(id))
	if index < 0 {
		return WorkerJob{}, false, nil
	}
	job := &s.data.WorkerJobs[index]
	if (job.State != JobQueued && job.State != JobRetry) || job.CancelRequested || (!job.NextRunAt.IsZero() && job.NextRunAt.After(nowValue)) {
		return cloneWorkerJob(*job), false, nil
	}
	before := cloneState(s.data)
	job.State = JobRunning
	job.Attempts++
	job.StartedAt = nowValue
	job.UpdatedAt = nowValue
	job.LeaseOwner = leaseOwner
	job.LeaseExpiresAt = nowValue.Add(leaseDuration)
	job.ErrorCode = ""
	job.ErrorMessage = ""
	job.Progress = JobProgress{Percent: 1, Phase: "running", Message: "Job wird ausgeführt"}
	if err := s.persistMutationLocked(before); err != nil {
		return WorkerJob{}, false, err
	}
	return cloneWorkerJob(*job), true, nil
}

func (s *Store) RenewJobLease(ctx context.Context, id, leaseOwner string, nowValue time.Time, leaseDuration time.Duration) (WorkerJob, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return WorkerJob{}, lockErr
	}
	defer s.mu.Unlock()
	index := s.workerJobIndexLocked(id)
	if index < 0 {
		return WorkerJob{}, ErrJobNotFound
	}
	job := &s.data.WorkerJobs[index]
	if job.State != JobRunning {
		return cloneWorkerJob(*job), ErrJobStateConflict
	}
	if strings.TrimSpace(leaseOwner) == "" || job.LeaseOwner != strings.TrimSpace(leaseOwner) {
		return cloneWorkerJob(*job), ErrJobLeaseConflict
	}
	if leaseDuration <= 0 {
		leaseDuration = time.Minute
	}
	before := cloneState(s.data)
	job.LeaseExpiresAt = nowValue.Add(leaseDuration)
	job.UpdatedAt = nowValue
	if err := s.persistMutationLocked(before); err != nil {
		return WorkerJob{}, err
	}
	return cloneWorkerJob(*job), nil
}

func workerJobLess(a, b WorkerJob) bool {
	if a.Priority != b.Priority {
		return a.Priority > b.Priority
	}
	if !a.NextRunAt.Equal(b.NextRunAt) {
		return a.NextRunAt.Before(b.NextRunAt)
	}
	return a.CreatedAt.Before(b.CreatedAt)
}

func (s *Store) CompleteJob(ctx context.Context, id string, result any) (WorkerJob, error) {
	return s.CompleteJobLease(ctx, id, legacyJobLeaseOwner, result)
}

func (s *Store) CompleteJobLease(ctx context.Context, id, leaseOwner string, result any) (WorkerJob, error) {
	raw, err := json.Marshal(result)
	if err != nil {
		return WorkerJob{}, err
	}
	if len(raw) > 512*1024 {
		return WorkerJob{}, errors.New("job result exceeds 512 KiB")
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return WorkerJob{}, lockErr
	}
	defer s.mu.Unlock()
	index := s.workerJobIndexLocked(id)
	if index < 0 {
		return WorkerJob{}, ErrJobNotFound
	}
	if s.data.WorkerJobs[index].State != JobRunning {
		return WorkerJob{}, ErrJobStateConflict
	}
	if s.data.WorkerJobs[index].LeaseOwner != strings.TrimSpace(leaseOwner) {
		return WorkerJob{}, ErrJobLeaseConflict
	}
	before := cloneState(s.data)
	nowValue := time.Now().UTC()
	job := &s.data.WorkerJobs[index]
	job.State = JobSuccess
	job.Result = append(json.RawMessage(nil), raw...)
	job.UpdatedAt = nowValue
	job.FinishedAt = nowValue
	job.LeaseOwner = ""
	job.LeaseExpiresAt = time.Time{}
	job.Progress = JobProgress{Current: 1, Total: 1, Percent: 100, Phase: "complete", Message: "Job abgeschlossen"}
	if err := s.persistMutationLocked(before); err != nil {
		return WorkerJob{}, err
	}
	return cloneWorkerJob(*job), nil
}

func (s *Store) FailJob(ctx context.Context, id, code, message string, retryable bool, baseBackoff, maxBackoff time.Duration) (WorkerJob, error) {
	return s.FailJobLease(ctx, id, legacyJobLeaseOwner, code, message, retryable, baseBackoff, maxBackoff)
}

func (s *Store) FailJobLease(ctx context.Context, id, leaseOwner, code, message string, retryable bool, baseBackoff, maxBackoff time.Duration) (WorkerJob, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return WorkerJob{}, lockErr
	}
	defer s.mu.Unlock()
	index := s.workerJobIndexLocked(id)
	if index < 0 {
		return WorkerJob{}, ErrJobNotFound
	}
	job := &s.data.WorkerJobs[index]
	if job.State != JobRunning {
		return WorkerJob{}, ErrJobStateConflict
	}
	if job.LeaseOwner != strings.TrimSpace(leaseOwner) {
		return WorkerJob{}, ErrJobLeaseConflict
	}
	before := cloneState(s.data)
	nowValue := time.Now().UTC()
	job.ErrorCode = strings.TrimSpace(code)
	job.ErrorMessage = strings.TrimSpace(message)
	previousProgress := job.Progress
	job.UpdatedAt = nowValue
	if job.CancelRequested || code == "JOB_CANCELLED" {
		job.State = JobCancelled
		job.FinishedAt = nowValue
		job.Progress = JobProgress{Phase: "cancelled", Message: "Job wurde abgebrochen"}
	} else if retryable && job.Type == "native-image-install" && code == "NATIVE_RUNTIME_BASE_UNAVAILABLE" {
		if job.Attempts > 0 {
			job.Attempts--
		}
		job.State = JobRetry
		job.NextRunAt = nowValue.Add(10 * time.Second)
		job.Progress = JobProgress{Phase: "retry", Message: "Waiting for the verified native runtime base"}
	} else if retryable && job.Attempts < job.MaxAttempts {
		delay := workerBackoff(job.Attempts, job.RetryStrategy, baseBackoff, maxBackoff)
		job.State = JobRetry
		job.NextRunAt = nowValue.Add(delay)
		job.Progress = JobProgress{Phase: "retry", Message: "Job wird erneut versucht"}
	} else if retryable && job.Attempts >= job.MaxAttempts && job.MaxAttempts > 1 {
		job.State = JobDead
		job.FinishedAt = nowValue
		job.Progress = JobProgress{Phase: "dead", Message: "Retry-Limit erreicht"}
	} else {
		job.State = JobFailed
		job.FinishedAt = nowValue
		job.Progress = JobProgress{Phase: "failed", Message: "Job fehlgeschlagen"}
	}
	if job.Type == "native-image-install" && strings.HasPrefix(previousProgress.Phase, "apk-") && job.State != JobCancelled {
		job.Progress = previousProgress
	}
	job.LeaseOwner = ""
	job.LeaseExpiresAt = time.Time{}
	if err := s.persistMutationLocked(before); err != nil {
		return WorkerJob{}, err
	}
	return cloneWorkerJob(*job), nil
}

func workerBackoff(attempt int, strategy string, base, maxValue time.Duration) time.Duration {
	if base <= 0 {
		base = time.Second
	}
	if maxValue <= 0 {
		maxValue = time.Minute
	}
	delay := base
	if strategy == "exponential" {
		shift := attempt - 1
		if shift > 16 {
			shift = 16
		}
		delay = base * time.Duration(1<<shift)
	}
	if delay > maxValue {
		delay = maxValue
	}
	return delay
}

func (s *Store) UpdateJobProgress(ctx context.Context, id string, progress JobProgress) (WorkerJob, error) {
	return s.UpdateJobProgressLease(ctx, id, legacyJobLeaseOwner, progress)
}

func (s *Store) UpdateJobProgressLease(ctx context.Context, id, leaseOwner string, progress JobProgress) (WorkerJob, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return WorkerJob{}, lockErr
	}
	defer s.mu.Unlock()
	index := s.workerJobIndexLocked(id)
	if index < 0 {
		return WorkerJob{}, ErrJobNotFound
	}
	if s.data.WorkerJobs[index].State != JobRunning {
		return WorkerJob{}, ErrJobStateConflict
	}
	if s.data.WorkerJobs[index].LeaseOwner != strings.TrimSpace(leaseOwner) {
		return WorkerJob{}, ErrJobLeaseConflict
	}
	if progress.Percent < 0 {
		progress.Percent = 0
	}
	if progress.Percent > 100 {
		progress.Percent = 100
	}
	before := cloneState(s.data)
	s.data.WorkerJobs[index].Progress = progress
	s.data.WorkerJobs[index].UpdatedAt = time.Now().UTC()
	if err := s.persistMutationLocked(before); err != nil {
		return WorkerJob{}, err
	}
	return cloneWorkerJob(s.data.WorkerJobs[index]), nil
}

func (s *Store) RequestJobCancel(ctx context.Context, id string) (WorkerJob, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return WorkerJob{}, lockErr
	}
	defer s.mu.Unlock()
	index := s.workerJobIndexLocked(id)
	if index < 0 {
		return WorkerJob{}, ErrJobNotFound
	}
	job := &s.data.WorkerJobs[index]
	if job.State != JobQueued && job.State != JobRetry && job.State != JobRunning {
		return cloneWorkerJob(*job), ErrJobStateConflict
	}
	before := cloneState(s.data)
	nowValue := time.Now().UTC()
	job.CancelRequested = true
	job.UpdatedAt = nowValue
	if job.State == JobQueued || job.State == JobRetry {
		job.State = JobCancelled
		job.FinishedAt = nowValue
		job.Progress = JobProgress{Phase: "cancelled", Message: "Job wurde abgebrochen"}
	}
	if err := s.persistMutationLocked(before); err != nil {
		return WorkerJob{}, err
	}
	return cloneWorkerJob(*job), nil
}

func (s *Store) RetryJob(ctx context.Context, id string) (WorkerJob, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return WorkerJob{}, lockErr
	}
	defer s.mu.Unlock()
	index := s.workerJobIndexLocked(id)
	if index < 0 {
		return WorkerJob{}, ErrJobNotFound
	}
	job := &s.data.WorkerJobs[index]
	if !JobCanRetry(*job) {
		return WorkerJob{}, ErrJobStateConflict
	}
	before := cloneState(s.data)
	nowValue := time.Now().UTC()
	job.State = JobQueued
	job.Attempts = 0
	job.CancelRequested = false
	job.Result = nil
	job.ErrorCode = ""
	job.ErrorMessage = ""
	job.NextRunAt = nowValue
	job.UpdatedAt = nowValue
	job.StartedAt = time.Time{}
	job.FinishedAt = time.Time{}
	job.LeaseOwner = ""
	job.LeaseExpiresAt = time.Time{}
	job.Progress = JobProgress{Phase: "queued", Message: "Job wurde manuell erneut eingereiht"}
	if err := s.persistMutationLocked(before); err != nil {
		return WorkerJob{}, err
	}
	return cloneWorkerJob(*job), nil
}

func (s *Store) RecoverWorkerJobs(ctx context.Context, nowValue time.Time) (int, error) {
	return s.RecoverExpiredWorkerJobs(ctx, nowValue)
}

func (s *Store) RecoverExpiredWorkerJobs(ctx context.Context, nowValue time.Time) (int, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return 0, lockErr
	}
	defer s.mu.Unlock()
	before := cloneState(s.data)
	recovered := 0
	for i := range s.data.WorkerJobs {
		job := &s.data.WorkerJobs[i]
		if job.State != JobRunning {
			continue
		}
		if !job.LeaseExpiresAt.IsZero() && job.LeaseExpiresAt.After(nowValue) {
			continue
		}
		recovered++
		job.LeaseOwner = ""
		job.LeaseExpiresAt = time.Time{}
		if job.CancelRequested {
			job.State = JobCancelled
			job.FinishedAt = nowValue
			job.Progress = JobProgress{Phase: "cancelled", Message: "Job war beim Lease-Ablauf zum Abbruch markiert"}
		} else if job.Attempts < job.MaxAttempts {
			job.State = JobRetry
			job.NextRunAt = nowValue
			job.ErrorCode = "WORKER_LEASE_EXPIRED"
			job.ErrorMessage = "Worker-Lease ist während der Ausführung abgelaufen"
			job.Progress = JobProgress{Phase: "retry", Message: "Job wird nach Lease-Ablauf erneut ausgeführt"}
		} else {
			job.State = JobDead
			job.FinishedAt = nowValue
			job.ErrorCode = "WORKER_LEASE_EXPIRED"
			job.ErrorMessage = "Worker-Lease ist beim letzten erlaubten Versuch abgelaufen"
			job.Progress = JobProgress{Phase: "dead", Message: "Retry-Limit nach Lease-Ablauf erreicht"}
		}
		job.UpdatedAt = nowValue
	}
	if recovered == 0 {
		return 0, nil
	}
	if err := s.persistMutationLocked(before); err != nil {
		return 0, err
	}
	return recovered, nil
}

func (s *Store) WorkerJob(ctx context.Context, id string) (WorkerJob, bool, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return WorkerJob{}, false, err
	}
	defer s.mu.RUnlock()
	index := s.workerJobIndexLocked(id)
	if index < 0 {
		return WorkerJob{}, false, nil
	}
	return cloneWorkerJob(s.data.WorkerJobs[index]), true, nil
}

func (s *Store) WorkerJobForOrganization(ctx context.Context, organizationID, id string) (WorkerJob, bool, error) {
	job, ok, err := s.WorkerJob(ctx, id)
	if err != nil {
		return WorkerJob{}, false, err
	}
	if !ok || (strings.TrimSpace(organizationID) != "" && job.OrganizationID != strings.TrimSpace(organizationID)) {
		return WorkerJob{}, false, nil
	}
	return job, true, nil
}

func (s *Store) ListWorkerJobsForOrganization(ctx context.Context, organizationID string, limit int, stateFilter string) ([]WorkerJob, error) {
	organizationID = strings.TrimSpace(organizationID)
	items, err := s.ListWorkerJobs(ctx, 0, stateFilter)
	if err != nil {
		return nil, err
	}
	filtered := make([]WorkerJob, 0, len(items))
	for _, job := range items {
		if organizationID == "" || job.OrganizationID == organizationID {
			filtered = append(filtered, job)
			if limit > 0 && len(filtered) >= limit {
				break
			}
		}
	}
	return filtered, nil
}

func (s *Store) WorkerCountsForOrganization(ctx context.Context, organizationID string) (map[string]int, error) {
	organizationID = strings.TrimSpace(organizationID)
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	result := map[string]int{"total": 0}
	for _, job := range s.data.WorkerJobs {
		if organizationID != "" && job.OrganizationID != organizationID {
			continue
		}
		result["total"]++
		result[job.State]++
	}
	return result, nil
}

func (s *Store) ListWorkerJobs(ctx context.Context, limit int, stateFilter string) ([]WorkerJob, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	items := make([]WorkerJob, 0, len(s.data.WorkerJobs))
	for _, job := range s.data.WorkerJobs {
		if stateFilter != "" && job.State != stateFilter {
			continue
		}
		items = append(items, cloneWorkerJob(job))
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	if limit <= 0 || limit > len(items) {
		limit = len(items)
	}
	return items[:limit], nil
}

func (s *Store) WorkerCounts(ctx context.Context) (map[string]int, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	result := map[string]int{"total": len(s.data.WorkerJobs)}
	for _, job := range s.data.WorkerJobs {
		result[job.State]++
	}
	return result, nil
}

func (s *Store) workerJobIndexLocked(id string) int {
	for i := range s.data.WorkerJobs {
		if s.data.WorkerJobs[i].ID == id {
			return i
		}
	}
	return -1
}

func cloneWorkerJob(job WorkerJob) WorkerJob {
	job.DelegatedPermissions = append([]string(nil), job.DelegatedPermissions...)
	job.Payload = append(json.RawMessage(nil), job.Payload...)
	job.Result = append(json.RawMessage(nil), job.Result...)
	return job
}

func (s *Store) CleanupWorkerJobs(ctx context.Context, beforeTime time.Time) (int, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return 0, lockErr
	}
	defer s.mu.Unlock()
	before := cloneState(s.data)
	filtered := s.data.WorkerJobs[:0]
	removed := 0
	for _, job := range s.data.WorkerJobs {
		terminal := job.State == JobSuccess || job.State == JobFailed || job.State == JobDead || job.State == JobCancelled
		finished := job.FinishedAt
		if terminal && !finished.IsZero() && finished.Before(beforeTime) {
			removed++
			continue
		}
		filtered = append(filtered, job)
	}
	if removed == 0 {
		return 0, nil
	}
	s.data.WorkerJobs = filtered
	if err := s.persistMutationLocked(before); err != nil {
		return 0, err
	}
	return removed, nil
}

// RemoveTerminalWorkerJobs removes only terminal records in the exact active
// organization. State validation and removal share the retry/claim mutex.
// An explicit all flag is mandatory for bulk removal; a blank id alone is
// never a wildcard. Command audit and installed artifacts are not modified.
func (s *Store) RemoveTerminalWorkerJobs(ctx context.Context, organizationID, id string, all bool) ([]WorkerJob, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return nil, lockErr
	}
	defer s.mu.Unlock()
	if strings.TrimSpace(organizationID) == "" || (all == (strings.TrimSpace(id) != "")) {
		return nil, errors.New("organization and exactly one removal selector required")
	}
	if s.syncErr != nil {
		return nil, s.syncErr
	}
	if !all {
		index := s.workerJobIndexLocked(id)
		if index < 0 || s.data.WorkerJobs[index].OrganizationID != organizationID {
			return nil, ErrJobNotFound
		}
		if !JobCanRemove(s.data.WorkerJobs[index]) {
			return nil, ErrJobStateConflict
		}
	}
	before := cloneState(s.data)
	removed := make([]WorkerJob, 0)
	kept := make([]WorkerJob, 0, len(s.data.WorkerJobs))
	native := make(map[string]WorkerJob)
	for _, job := range s.data.WorkerJobs {
		if job.OrganizationID == organizationID && (all || job.ID == id) && JobCanRemove(job) {
			removed = append(removed, cloneWorkerJob(job))
			if job.Type == "native-image-install" && job.State != JobSuccess {
				native[job.ID] = job
			}
			continue
		}
		kept = append(kept, job)
	}
	if len(removed) == 0 {
		return removed, nil
	}
	s.data.WorkerJobs = kept
	// An explicitly discarded failed installation may be submitted again.
	// Preserve ordinary command idempotency (and successful install replay
	// protection): deleting history must not replay arbitrary side effects.
	if len(native) > 0 {
		records := make([]IdempotencyRecord, 0, len(s.data.Idempotency))
		for _, record := range s.data.Idempotency {
			var ref WorkerJob
			if record.Operation == "native.image.install" && strings.HasPrefix(record.Key, "native-install:") && json.Unmarshal(record.Result, &ref) == nil {
				if job, ok := native[ref.ID]; ok && record.Scope == job.OwnerID+":"+organizationID && ref.OrganizationID == organizationID && ref.OwnerID == job.OwnerID && ref.Type == job.Type {
					continue
				}
			}
			records = append(records, record)
		}
		s.data.Idempotency = records
	}
	if err := s.persistMutationLocked(before); err != nil {
		return nil, err
	}
	return removed, nil
}

// WorkerJobsSnapshot returns the complete durable job set or an explicit
// error. Unlike UI lists, a failed shared-state read must never look empty
// to a reference collector.
func (s *Store) WorkerJobsSnapshot(ctx context.Context) ([]WorkerJob, error) {
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return nil, lockErr
	}
	defer s.mu.RUnlock()
	if s.syncErr != nil {
		return nil, s.syncErr
	}
	items := make([]WorkerJob, 0, len(s.data.WorkerJobs))
	for _, job := range s.data.WorkerJobs {
		items = append(items, cloneWorkerJob(job))
	}
	return items, nil
}

// ScheduleMarker commits the existing scheduler setting in the same durable
// transaction as the job. The marker survives expiration of idempotency records.
type ScheduleMarker struct {
	Scope, OwnerID, Namespace, Key, Slot string
	FiredAt                              time.Time
}

var ErrScheduleAlreadyFired = errors.New("schedule slot already committed")

func (s *Store) validateScheduleMarkerLocked(meta MutationMeta) (*ScheduleMarker, error) {
	if meta.Schedule == nil {
		return nil, nil
	}
	marker := *meta.Schedule
	var err error
	marker.Scope, marker.OwnerID, marker.Namespace, marker.Key, err = normalizeSettingIdentity(marker.Scope, marker.OwnerID, marker.Namespace, marker.Key)
	if err != nil {
		return nil, err
	}
	if marker.Namespace != "nar.scheduler" || marker.Slot == "" || marker.FiredAt.IsZero() || meta.Operation != "nar.schedule" || !meta.enabled() {
		return nil, errors.New("invalid scheduler transaction")
	}
	for _, item := range s.data.SettingValues {
		if item.Scope != marker.Scope || item.OwnerID != marker.OwnerID || item.Namespace != marker.Namespace || item.Key != marker.Key {
			continue
		}
		value, ok := item.Value.(map[string]any)
		if !ok {
			return nil, errors.New("invalid persisted scheduler marker")
		}
		if slot, _ := value["slot"].(string); slot == marker.Slot {
			return nil, ErrScheduleAlreadyFired
		}
		// Avoid overwriting a more recent marker from another scheduler tick.
		var fired time.Time
		switch v := value["firedAt"].(type) {
		case time.Time:
			fired = v
		case string:
			fired, err = time.Parse(time.RFC3339Nano, v)
			if err != nil {
				return nil, err
			}
		default:
			return nil, errors.New("invalid persisted scheduler timestamp")
		}
		if !fired.Before(marker.FiredAt) {
			return nil, ErrScheduleAlreadyFired
		}
	}
	return &marker, nil
}

func (s *Store) commitScheduleMarkerLocked(marker *ScheduleMarker, jobID string) {
	if marker == nil {
		return
	}
	s.setSettingLocked(marker.Scope, marker.OwnerID, marker.Namespace, marker.Key, map[string]any{"slot": marker.Slot, "jobId": jobID, "firedAt": marker.FiredAt.UTC()})
}
