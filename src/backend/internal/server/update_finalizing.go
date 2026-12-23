package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"time"

	"nelvi/internal/buildinfo"
	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/servicecontroller"
	"nelvi/internal/store"
	"nelvi/internal/worker"
)

const finalizingJobType = "update-native-refresh"
const finalizingOwner = "host-update"
const finalizingProviderPending = "FINALIZING_PROVIDER_PENDING"

// Unregistered, offline or stale providers can become available again. A
// live provider with a changed release, selection or base is an integrity
// error, and must never be treated as permission to repeat a migration.
func (s *Server) finalizingProvider(ctx context.Context, id, release, base string) (runtimeprovider.Provider, bool, error) {
	if s.runtime == nil {
		return runtimeprovider.Provider{}, false, nil
	}
	p, err := s.runtime.GetProvider(ctx, id)
	if err != nil || p.State != runtimeprovider.ProviderOnline || p.LastSeenAt.Before(time.Now().UTC().Add(-s.cfg.RuntimeProviderTimeout)) {
		return p, false, nil
	}
	if p.Version != release || !s.installedProviderEnabled(p) || (base != "" && (p.Metadata["nativeRuntimeImageId"] != base || !runtimeprovider.HasCapabilities(p, []string{runtimeprovider.NativeImageBuildCapability}))) {
		return p, false, errors.New("FINALIZING_PROVIDER_IDENTITY_CHANGED")
	}
	return p, true, nil
}

type finalizingTask struct {
	Reference          string                    `json:"reference"`
	AppID              string                    `json:"appId"`
	JobID              string                    `json:"jobId,omitempty"`
	Done               bool                      `json:"done"`
	APK                *nar.NativeAPKPublication `json:"apk,omitempty"`
	APKResult          *nar.NativeAPKPublication `json:"apkResult,omitempty"`
	InstallationSHA256 string                    `json:"installationSha256,omitempty"`
}
type updateFinalization struct {
	Release               string           `json:"release"`
	Planned               bool             `json:"planned"`
	Base                  string           `json:"base,omitempty"`
	ProviderID            string           `json:"providerId,omitempty"`
	Tasks                 []finalizingTask `json:"tasks"`
	NativeRefreshDeferred bool             `json:"nativeRefreshDeferred,omitempty"`
	DeferredReferences    []string         `json:"deferredReferences,omitempty"`
	Error                 string           `json:"error,omitempty"`
}
type finalizingIntent struct {
	OperationID string `json:"operationId"`
	Reference   string `json:"reference"`
	Base        string `json:"base"`
	ProviderID  string `json:"providerId"`
	APK         bool   `json:"apk,omitempty"`
	Attempt     int    `json:"attempt,omitempty"`
}

// The current installed package inventory is authoritative. Historical rollback
// and pending packages are not additional installed applications. The existing
// refresh CAS still rejects conflicting retained references and active sessions.
// A deferred refresh only remembers which images exist: with the Native Runtime
// off, an image without a ready approval must not block the update.
func finalizingTargets(records []narstore.NativeImageRecord, refs []narstore.NativeImageReference, base string, deferred bool) ([]finalizingTask, error) {
	approvals := map[string]narstore.NativeImageRecord{}
	for _, r := range records {
		approvals[r.Reference] = r
	}
	seen := map[string]bool{}
	tasks := []finalizingTask{}
	for _, ref := range refs {
		if ref.Rollback || ref.Pending || !nar.IsNativeBuildReference(ref.Reference) || seen[ref.Reference] {
			continue
		}
		seen[ref.Reference] = true
		r, ok := approvals[ref.Reference]
		if !deferred && (!ok || r.Status != "ready") {
			return nil, errors.New("NATIVE_IMAGE_APPROVAL_UNAVAILABLE")
		}
		tasks = append(tasks, finalizingTask{Reference: ref.Reference, AppID: ref.InstallationID, Done: r.BaseImageID == base})
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].Reference < tasks[j].Reference })
	return tasks, nil
}

func (s *Server) tickFinalizing(st pendingCoreUpdate) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	f := st.Finalization
	if f == nil || f.Release != buildinfo.Version || f.Error != "" {
		return
	}
	persist := func() bool { return s.writePendingUpdate(st) == nil }
	fail := func(code string) { f.Error = code; persist() }
	if s.cfg.SafeMode || s.cfg.RecoveryMode || s.shuttingDown.Load() {
		return
	}
	if s.narStore == nil || s.jobs == nil || s.workers == nil {
		fail("FINALIZING_DEPENDENCY_UNAVAILABLE")
		return
	}
	if !f.Planned {
		// The pending update is processed only after Core startup and database
		// migration. Ask the Native manager even when no native apps are installed.
		if err := s.checkManagedNativeUpdate(ctx); err != nil {
			s.logger.Warn("update.native_manager_pending", map[string]any{"error": err.Error()})
			return
		}
		if err := s.narStore.VerifyRuntimeIntegrity(); err != nil {
			fail("FINALIZING_APP_INTEGRITY_FAILED")
			return
		}
		// A failed, incomplete planning attempt must not retain a partial
		// provider choice across a retry or a Core restart.
		f.ProviderID, f.Base = "", ""
		records, refs, err := s.narStore.NativeImageInventory()
		if err != nil {
			fail("FINALIZING_INVENTORY_FAILED")
			return
		}
		deferred := disabledNativeProviderID() != ""
		targets, err := finalizingTargets(records, refs, "", deferred)
		if err != nil {
			fail(err.Error())
			return
		}
		f.NativeRefreshDeferred = deferred
		f.DeferredReferences = nil
		if f.NativeRefreshDeferred {
			for _, target := range targets {
				f.DeferredReferences = append(f.DeferredReferences, target.Reference)
			}
			targets = nil
		}
		if len(targets) > 0 {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			providers, err := s.activeRuntimeProviders(ctx)
			if err != nil {
				return
			}
			for _, p := range providers {
				base, _ := p.Metadata["nativeRuntimeImageId"].(string)
				if p.State != runtimeprovider.ProviderOnline || !s.installedProviderEnabled(p) || p.Version != f.Release || p.Metadata["managedNative"] != true || !nativeBaseIDPattern.MatchString(base) || !runtimeprovider.HasCapabilities(p, []string{runtimeprovider.NativeImageBuildCapability}) {
					continue
				}
				if f.ProviderID != "" {
					fail("FINALIZING_PROVIDER_AMBIGUOUS")
					return
				}
				f.ProviderID = p.ID
				f.Base = base
			}
			if f.ProviderID == "" {
				return
			} // provider registration/build readiness may be delayed
			targets, err = finalizingTargets(records, refs, f.Base, false)
			if err != nil {
				fail(err.Error())
				return
			}
		}
		apkTasks, err := s.finalizingAPKTargets()
		if err != nil {
			fail("FINALIZING_APK_INVENTORY_FAILED")
			return
		}
		if len(apkTasks) > 0 {
			if _, err := s.nativeAPKProvider(ctx); err != nil {
				return
			}
		}
		f.Tasks = append(targets, apkTasks...)
		f.Planned = true
		if !persist() {
			return
		}
	}
	// One image build at a time. Previously completed image approvals are not rebuilt.
	for i := range f.Tasks {
		task := &f.Tasks[i]
		if task.Done {
			continue
		}
		intent := finalizingIntent{OperationID: st.ID, Reference: task.Reference, Base: f.Base, ProviderID: f.ProviderID, Attempt: st.Attempt}
		if task.APK != nil {
			intent.APK = true
			intent.Base = ""
			intent.ProviderID = task.APK.ProviderID
		}
		if task.JobID == "" {
			raw, _ := json.Marshal(intent)
			sum := sha256.Sum256(raw)
			key := hex.EncodeToString(sum[:])
			maxAttempts := 1
			if task.APK != nil {
				maxAttempts = 3
			}
			job, _, err := s.jobs.Enqueue(ctx, store.EnqueueJobInput{OrganizationID: store.DefaultOrganizationID, Type: finalizingJobType, OwnerID: finalizingOwner, CommandID: "update.native.refresh", Payload: intent, MaxAttempts: maxAttempts, TimeoutMs: int((15 * time.Minute).Milliseconds()), Priority: 100}, store.MutationMeta{OrganizationID: store.DefaultOrganizationID, Scope: finalizingOwner, Key: "finalizing:" + key, Operation: "update.native.refresh", Fingerprint: key, IdempotencyTTL: 48 * time.Hour})
			if err != nil {
				if errors.Is(err, store.ErrIdempotencyConflict) {
					fail("FINALIZING_ENQUEUE_IDENTITY_CONFLICT")
				} else {
					// Queue backpressure or a lost scheduling response must not
					// poison the marker. Retry the identical idempotency key.
					s.observeDependency("jobQueue", err)
				}
				return
			}
			task.JobID = job.ID
			if persist() {
				s.workers.Wake()
			}
			return
		}
		job, ok, readErr := s.jobs.Get(ctx, task.JobID)
		if readErr != nil {
			s.observeDependency("jobQueue", readErr)
			return
		}
		if !ok {
			fail("FINALIZING_JOB_MISSING")
			return
		}
		switch job.State {
		case store.JobSuccess:
			if task.APK != nil {
				var receipt nar.NativeAPKPublication
				if json.Unmarshal(job.Result, &receipt) != nil || !sameNativeAPKIdentity(*task.APK, receipt) {
					fail("FINALIZING_APK_NOT_VERIFIED")
					return
				}
				task.APKResult = &receipt
				task.Done = true
				if !persist() {
					return
				}
				continue
			}
			record, ok, err := s.narStore.NativeImageApproval(task.Reference)
			if err != nil || !ok || record.Status != "ready" || record.BaseImageID != f.Base {
				fail("FINALIZING_IMAGE_NOT_VERIFIED")
				return
			}
			task.Done = true
			if !persist() {
				return
			}
		case store.JobFailed, store.JobDead:
			if job.ErrorCode == finalizingProviderPending && store.JobCanRetry(job) {
				// This error is emitted exclusively before any build/migration
				// mutation. Only replay the same durable job after the pinned
				// provider becomes ready; never retry an integrity failure.
				var recorded finalizingIntent
				if job.Type != finalizingJobType || job.OwnerID != finalizingOwner || job.OrganizationID != store.DefaultOrganizationID || json.Unmarshal(job.Payload, &recorded) != nil || recorded != intent {
					fail("FINALIZING_JOB_IDENTITY_CHANGED")
					return
				}
				_, ready, err := s.finalizingProvider(ctx, intent.ProviderID, f.Release, intent.Base)
				if err != nil {
					fail(err.Error())
					return
				}
				if !ready {
					return
				}
				if _, err := s.jobs.Retry(ctx, task.JobID); err != nil {
					s.observeDependency("jobQueue", err)
					return
				}
				s.workers.Wake()
				return
			}
			fail("NATIVE_IMAGE_REFRESH_FAILED")
			return
		case store.JobCancelled:
			fail("NATIVE_IMAGE_REFRESH_FAILED")
			return
		default:
			return
		}
	}
	// Verify all installed packages and the exact installed native set before reporting update completion.
	if err := s.narStore.VerifyRuntimeIntegrity(); err != nil {
		fail("FINALIZING_APP_INTEGRITY_FAILED")
		return
	}
	if f.ProviderID != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, ready, err := s.finalizingProvider(ctx, f.ProviderID, f.Release, f.Base)
		cancel()
		if err != nil {
			fail(err.Error())
			return
		}
		if !ready {
			return
		}
	}
	records, refs, err := s.narStore.NativeImageInventory()
	if err != nil {
		fail("FINALIZING_INVENTORY_FAILED")
		return
	}
	targets, err := finalizingTargets(records, refs, f.Base, f.NativeRefreshDeferred)
	if err != nil {
		fail(err.Error())
		return
	}
	if f.NativeRefreshDeferred {
		if disabledNativeProviderID() == "" || len(f.Tasks) != 0 || f.ProviderID != "" || f.Base != "" || len(targets) != len(f.DeferredReferences) {
			fail("FINALIZING_NATIVE_SELECTION_CHANGED")
			return
		}
		for i, target := range targets {
			if target.Reference != f.DeferredReferences[i] {
				fail("FINALIZING_INVENTORY_CHANGED")
				return
			}
		}
		targets = nil
	}
	var legacyTasks []finalizingTask
	var apkTasks []finalizingTask
	for _, task := range f.Tasks {
		if task.APK == nil {
			legacyTasks = append(legacyTasks, task)
		} else {
			apkTasks = append(apkTasks, task)
		}
	}
	if err := s.verifyFinalizingAPKTargets(apkTasks); err != nil {
		fail("FINALIZING_APK_INVENTORY_CHANGED")
		return
	}
	if len(targets) != len(legacyTasks) {
		fail("FINALIZING_INVENTORY_CHANGED")
		return
	}
	for i, target := range targets {
		if !target.Done || target.Reference != legacyTasks[i].Reference {
			fail("FINALIZING_INVENTORY_CHANGED")
			return
		}
	}
	if err := s.verifyManagedUpdateReadiness(ctx); err != nil {
		s.logger.Warn("update.internal_readiness_pending", map[string]any{"error": err.Error()})
		return
	}
	if err := s.store.CompleteEditionDeployment(ctx, st.ID, st.TargetRelease, s.cfg.WorkspaceAdminAddr != ""); err != nil {
		fail(err.Error())
		return
	}
	st.Completed = true
	persist()
}

func (s *Server) checkManagedNativeUpdate(ctx context.Context) error {
	if s.cfg.DistributionDir != filepath.Join("/nelvi/releases", runningReleaseArtifact(), "distribution") {
		return nil // non-managed deployments
	}
	plan, err := os.ReadFile("/nelvi/instance/runtime/host-plan.json")
	if err != nil {
		return err
	}
	return s.checkNativeUpdatePlan(ctx, plan)
}

func (s *Server) checkNativeUpdatePlan(ctx context.Context, plan []byte) error {
	if disabledManagedNativeProvider(plan) != "" {
		return nil // explicitly disabled; persistent native data is left intact
	}
	if selectedNativeV2Provider(plan) == "" {
		return errors.New("NATIVE_TARGET_PLAN_INVALID")
	}
	controller, err := servicecontroller.NewClient(s.cfg.ServiceControllerURL, s.cfg.ServiceControllerToken, nil)
	if err != nil {
		return err
	}
	_, err = controller.CheckNativeUpdate(ctx)
	return err
}

// Only a matching unfinished task may wait for its durable job binding.
// A different job ID, changed update or invalid intent is rejected immediately.
func (s *Server) awaitFinalizingJobBinding(ctx context.Context, job store.WorkerJob, in finalizingIntent) (pendingCoreUpdate, error) {
	if job.Type != finalizingJobType || job.ID == "" {
		return pendingCoreUpdate{}, errors.New("FINALIZING_JOB_INVALID")
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return pendingCoreUpdate{}, err
		}
		st, err := s.readPendingUpdate()
		f := st.Finalization
		if err != nil || st.Completed || st.ID != in.OperationID || st.TargetRelease != runningReleaseArtifact() || f == nil || f.Release != buildinfo.Version || !f.Planned || f.Error != "" || s.cfg.SafeMode || s.cfg.RecoveryMode || s.shuttingDown.Load() {
			return pendingCoreUpdate{}, errors.New("FINALIZING_INTENT_INVALID")
		}
		waiting := false
		for _, task := range f.Tasks {
			if task.Done || task.Reference != in.Reference || (task.APK != nil) != in.APK {
				continue
			}
			if in.APK {
				if in.Base != "" || task.APK.ProviderID != in.ProviderID {
					continue
				}
			} else if f.Base != in.Base || f.ProviderID != in.ProviderID {
				continue
			}
			if task.JobID == job.ID {
				return st, nil
			}
			waiting = task.JobID == ""
			break
		}
		if !waiting {
			return pendingCoreUpdate{}, errors.New("FINALIZING_JOB_NOT_BOUND")
		}
		select {
		case <-ctx.Done():
			return pendingCoreUpdate{}, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (s *Server) executeFinalizingJob(ctx context.Context, job store.WorkerJob, report func(store.JobProgress)) (any, *worker.ExecutionError) {
	fail := func(code string) (any, *worker.ExecutionError) {
		return nil, &worker.ExecutionError{Code: code, Message: code, Retryable: false}
	}
	var in finalizingIntent
	if job.OwnerID != finalizingOwner || job.OrganizationID != store.DefaultOrganizationID || json.Unmarshal(job.Payload, &in) != nil {
		return fail("FINALIZING_JOB_INVALID")
	}
	// Enqueue publishes to the worker queue before the returned job ID can be
	// persisted. The worker must not fail (or perform any migration) in that
	// interval, including after a restart before the marker was committed.
	st, err := s.awaitFinalizingJobBinding(ctx, job, in)
	if err != nil {
		return fail(err.Error())
	}
	if in.APK {
		return s.executeFinalizingAPKJob(ctx, job, in, report)
	}
	if !nativeBaseIDPattern.MatchString(in.Base) {
		return fail("FINALIZING_JOB_INVALID")
	}
	p, ready, err := s.finalizingProvider(ctx, in.ProviderID, buildinfo.Version, in.Base)
	if err != nil {
		return fail(err.Error())
	}
	if !ready {
		return nil, &worker.ExecutionError{Code: finalizingProviderPending, Message: finalizingProviderPending, Retryable: true}
	}
	old, ok, err := s.narStore.NativeImageApproval(in.Reference)
	if err != nil || !ok || old.Status != "ready" {
		return fail("FINALIZING_IMAGE_UNAVAILABLE")
	}
	if old.BaseImageID != in.Base {
		report(store.JobProgress{Phase: "building", Message: "Preparing native application image"})
		if err := s.refreshNativeBuild(ctx, old, p, in.Base, st.ID); err != nil {
			if s.logger != nil {
				s.logger.Warn("update.native.build_failed", map[string]any{"error": err.Error()})
			}
			return fail("NATIVE_IMAGE_REFRESH_FAILED")
		}
	}
	return map[string]any{"verified": true}, nil
}
