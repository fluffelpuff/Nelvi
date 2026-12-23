package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"nelvi/internal/authz"
	"net/http"
	"time"

	"nelvi/internal/nar"
	"nelvi/internal/protocol"
	"nelvi/internal/servicecontroller"
	"nelvi/internal/store"
	"nelvi/internal/worker"
)

const nativeImageJobType = "native-image-prepare"

type nativeImageJobPayload struct {
	Spec           nar.NativeAppSpec `json:"spec"`
	ArtifactSHA256 string            `json:"artifactSha256"`
}

type nativeImagePendingError struct {
	ID      string
	Install bool
}

func (e nativeImagePendingError) Error() string {
	if e.Install {
		return "Native package installation is running in background job " + e.ID + ". No retry is required while this job is active."
	}
	return "Native image preparation is still running; retry installation after job " + e.ID + " completes."
}

// The existing leased worker queue is the durable execution path. No new
// scheduler is introduced. If the initiating connection closes, the image
// job still runs; the package is committed only by a fresh validated install.
func (s *Server) awaitNativeImageJob(rc *requestContext, user store.PublicUser, spec nar.NativeAppSpec, pin string) error {
	if s.jobs == nil || s.workers == nil {
		return errors.New("native image worker unavailable")
	}
	record, ok, err := s.narStore.NativeImageApproval(spec.Image)
	if err != nil || !ok || record.ImageID != pin {
		return errors.New("native image approval unavailable")
	}
	payload := nativeImageJobPayload{Spec: spec, ArtifactSHA256: record.ArtifactSHA256}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	key := hex.EncodeToString(sum[:])
	if err := s.retainNativeImageIntents(rc.Context, []nar.NativeAppSpec{spec}); err != nil {
		return err
	}
	// The existing idempotency contract recovers the enqueue even if Core
	// crashes immediately after the job was persisted.
	job, replay, err := s.jobs.Enqueue(rc.Context, store.EnqueueJobInput{OrganizationID: user.OrganizationID, Type: nativeImageJobType, OwnerID: user.ID, OwnerUsername: user.Username, CommandID: "native.image.prepare", Payload: payload, MaxAttempts: 3, RetryStrategy: "fixed", TimeoutMs: int((14 * time.Minute).Milliseconds()), RequestID: rc.request.ID, TraceID: rc.traceID}, store.MutationMeta{OrganizationID: user.OrganizationID, Scope: user.ID + ":" + user.OrganizationID, Key: "native-image:" + key, Operation: "native.image.prepare", Fingerprint: key, IdempotencyTTL: time.Hour})
	if err != nil {
		return err
	}
	if replay {
		current, found, readErr := s.jobs.Get(rc.Context, job.ID)
		if readErr != nil {
			return readErr
		}
		if !found {
			return errors.New("native image job record expired; retry after idempotency expiry")
		}
		job = current
		if job.State == store.JobFailed || job.State == store.JobDead || job.State == store.JobCancelled {
			job, err = s.jobs.Retry(rc.Context, job.ID)
			if err != nil {
				return err
			}
		}
	}
	s.workerJobUpdated(job)
	s.workers.Wake()
	ctx, cancel := context.WithTimeout(rc.Context, 100*time.Second)
	defer cancel()
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	lastPhase := ""
	for {
		current, found, readErr := s.jobs.Get(ctx, job.ID)
		if readErr != nil {
			if ctx.Err() != nil {
				return nativeImagePendingError{ID: job.ID}
			}
			return readErr
		}
		if !found {
			return errors.New("native image job unavailable")
		}
		if rc.client != nil && rc.client.conn != nil && current.Progress.Phase != lastPhase {
			lastPhase = current.Progress.Phase
			rc.Progress(protocol.ProgressValue{Current: current.Progress.Current, Total: current.Progress.Total, Percent: current.Progress.Percent, Phase: current.Progress.Phase, Message: current.Progress.Message})
		}
		switch current.State {
		case store.JobSuccess:
			return nil
		case store.JobFailed, store.JobDead, store.JobCancelled:
			return fmt.Errorf("native image preparation job %s ended: %s", current.ID, current.State)
		}
		select {
		case <-ctx.Done():
			return nativeImagePendingError{ID: job.ID}
		case <-ticker.C:
		}
	}
}

func (s *Server) executeNativeImageJob(ctx context.Context, job store.WorkerJob, report func(store.JobProgress)) (any, *worker.ExecutionError) {
	fail := func(code, msg string, retry bool) (any, *worker.ExecutionError) {
		return nil, &worker.ExecutionError{Code: code, Message: msg, Retryable: retry}
	}
	authority, readErr := s.store.AuthorizationSnapshot(ctx, job.OwnerID, job.OrganizationID, "")
	user, ok := authority.User, authority.Found
	if readErr != nil {
		return fail("SERVICE_UNAVAILABLE", "State unavailable; retry.", true)
	}
	if !ok || !technicalAdmin(user) || (!authz.DecideSnapshot(authority, "nelvi.bundles.manage").Allowed && !authz.DecideSnapshot(authority, "nelvi.repositories.manage").Allowed) {
		return fail("NATIVE_IMAGE_JOB_FORBIDDEN", "Native image job owner is no longer authorized.", false)
	}
	var payload nativeImageJobPayload
	if json.Unmarshal(job.Payload, &payload) != nil || payload.Spec.Validate() != nil || payload.Spec.ImageID == "" {
		return fail("NATIVE_IMAGE_JOB_INVALID", "Invalid native image job.", false)
	}
	spec := payload.Spec
	record, exists, err := s.narStore.NativeImageApproval(spec.Image)
	if err != nil || !exists || record.ImageID != spec.ImageID {
		return fail("NATIVE_IMAGE_APPROVAL_UNAVAILABLE", "Native image approval unavailable.", false)
	}
	// A job cannot acquire an approval by itself. A more recent approval of
	// the same immutable identity may replace provenance, but must still be trusted.
	if s.repositories == nil || !s.repositories.NativePublisherKeyCurrent(record.RepositoryID, record.Publisher, record.KeyFingerprint) {
		return fail("NATIVE_IMAGE_PUBLISHER_UNTRUSTED", "Native image publisher key is no longer trusted.", false)
	}
	if err := s.narStore.SetNativeImageStatus(ctx, spec.Image, spec.ImageID, "preparing"); err != nil {
		return fail("NATIVE_IMAGE_STATE_FAILED", "Unable to persist native image preparation state.", true)
	}
	report(store.JobProgress{Current: 1, Total: 3, Percent: 10, Phase: "validation", Message: "Checking trusted image identity"})
	client, err := servicecontroller.NewClient(s.cfg.ServiceControllerURL, s.cfg.ServiceControllerToken, &http.Client{Timeout: 14 * time.Minute})
	if err != nil {
		return fail("NATIVE_IMAGE_PROVIDER_UNAVAILABLE", "Native image provider unavailable.", true)
	}
	report(store.JobProgress{Current: 2, Total: 3, Percent: 35, Phase: "provisioning", Message: "Preparing OCI image on the selected Docker engine"})
	id, err := client.PrepareNativeImage(ctx, spec)
	if err != nil || id != spec.ImageID {
		if persistErr := s.narStore.SetNativeImageStatus(ctx, spec.Image, spec.ImageID, "failed"); persistErr != nil {
			return fail("NATIVE_IMAGE_STATE_FAILED", "Unable to persist native image preparation state.", true)
		}
		return fail("NATIVE_IMAGE_PREPARATION_FAILED", "Native image preparation or identity verification failed.", true)
	}
	if err = s.narStore.SetNativeImageStatus(ctx, spec.Image, id, "ready"); err != nil {
		return fail("NATIVE_IMAGE_STATE_FAILED", "Unable to persist native image preparation state.", true)
	}
	report(store.JobProgress{Current: 3, Total: 3, Percent: 100, Phase: "verified", Message: "OCI image identity verified"})
	return map[string]string{"imageId": id}, nil
}
