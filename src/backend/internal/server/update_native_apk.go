package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"nelvi/internal/buildinfo"
	"nelvi/internal/nar"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/servicecontroller"
	"nelvi/internal/store"
	"nelvi/internal/worker"
)

// Only the installed receipts of the selected managed provider participate.
// A disabled provider keeps its persistent roots and profiles untouched.
func (s *Server) finalizingAPKTargets() ([]finalizingTask, error) {
	if s.cfg.DistributionDir != filepath.Join("/nelvi/releases", runningReleaseArtifact(), "distribution") {
		return nil, nil
	}
	raw, err := os.ReadFile("/nelvi/instance/runtime/host-plan.json")
	if err != nil {
		return nil, err
	}
	return s.finalizingAPKTargetsForPlan(raw)
}
func (s *Server) finalizingAPKTargetsForPlan(raw []byte) ([]finalizingTask, error) {
	if disabledManagedNativeProvider(raw) != "" {
		return nil, nil
	}
	provider := selectedNativeV2Provider(raw)
	if provider == "" {
		return nil, errors.New("NATIVE_TARGET_PLAN_INVALID")
	}
	installations, err := s.narStore.List()
	if err != nil {
		return nil, err
	}
	var tasks []finalizingTask
	for _, inst := range installations {
		for _, receipt := range inst.NativeAPKPublications {
			if receipt.ProviderID != provider {
				return nil, errors.New("NATIVE_MIGRATION_PROVIDER_MISMATCH")
			}
			r := receipt
			tasks = append(tasks, finalizingTask{Reference: "apk:" + inst.ID + ":" + r.AppID, AppID: inst.ID, APK: &r, InstallationSHA256: inst.SHA256})
		}
	}
	return tasks, nil
}

func sameNativeAPKIdentity(a, b nar.NativeAPKPublication) bool {
	return a.AppID == b.AppID && a.ArtifactSHA256 == b.ArtifactSHA256 && a.ProviderID == b.ProviderID && b.RevisionSHA256 != "" && b.RootSHA256 != "" && (a.RevisionSHA256 != b.RevisionSHA256 || a.RootSHA256 == b.RootSHA256)
}

func (s *Server) verifyFinalizingAPKTargets(tasks []finalizingTask) error {
	current, err := s.finalizingAPKTargets()
	if err != nil {
		return err
	}
	if len(current) != len(tasks) {
		return errors.New("NATIVE_MIGRATION_INVENTORY_CHANGED")
	}
	for i, t := range current {
		old := tasks[i]
		if !old.Done || old.APKResult == nil || t.Reference != old.Reference || t.InstallationSHA256 != old.InstallationSHA256 || *t.APK != *old.APKResult {
			return errors.New("NATIVE_MIGRATION_INVENTORY_CHANGED")
		}
	}
	return nil
}

func (s *Server) executeFinalizingAPKJob(ctx context.Context, job store.WorkerJob, in finalizingIntent, report func(store.JobProgress)) (any, *worker.ExecutionError) {
	fail := func(code string) (any, *worker.ExecutionError) {
		return nil, &worker.ExecutionError{Code: code, Message: code, Retryable: false}
	}
	authorize := func() (finalizingTask, error) { return s.authorizeFinalizingAPK(job, in) }
	task, err := authorize()
	if err != nil {
		return fail(err.Error())
	}
	if s.locks == nil || s.narStore == nil {
		return fail("NATIVE_MIGRATION_DEPENDENCY_UNAVAILABLE")
	}
	guard, err := s.locks.Acquire(ctx, "nar.component-store")
	if err != nil {
		return fail("NATIVE_MIGRATION_LOCK_FAILED")
	}
	defer guard.Release()
	ctx = guard.Context()
	if _, err = authorize(); err != nil {
		return fail(err.Error())
	}
	selected, err := s.finalizingAPKTargets()
	if err != nil {
		return fail("NATIVE_MIGRATION_PROVIDER_UNAVAILABLE")
	}
	var receipt nar.NativeAPKPublication
	for _, t := range selected {
		if t.Reference == task.Reference && t.InstallationSHA256 == task.InstallationSHA256 && sameNativeAPKIdentity(*task.APK, *t.APK) {
			receipt = *t.APK
			break
		}
	}
	if receipt.AppID == "" {
		return fail("NATIVE_MIGRATION_INSTALLATION_CHANGED")
	}
	if err = s.narStore.VerifyRuntimeIntegrity(); err != nil {
		return fail("NATIVE_MIGRATION_INSTALLATION_INVALID")
	}
	client, err := servicecontroller.NewClient(s.cfg.ServiceControllerURL, s.cfg.ServiceControllerToken, &http.Client{Timeout: 14*time.Minute + 45*time.Second})
	if err != nil {
		return fail("NATIVE_MIGRATION_CONTROLLER_UNAVAILABLE")
	}
	report(store.JobProgress{Phase: "migrating", Message: "Checking and migrating native runtime revision"})
	provider, ready, err := s.finalizingProvider(ctx, receipt.ProviderID, buildinfo.Version, "")
	if err != nil {
		return fail(err.Error())
	}
	if !ready {
		return nil, &worker.ExecutionError{Code: finalizingProviderPending, Message: finalizingProviderPending, Retryable: true}
	}
	proof := runtimeprovider.NativeAPKInstallProof{JobID: job.ID, Attempt: job.Attempts, LeaseOwner: job.LeaseOwner, ProviderID: receipt.ProviderID, Generation: runtimeprovider.NativeProviderLifecycle(provider), AppID: receipt.AppID, ArtifactSHA256: receipt.ArtifactSHA256, Migration: &receipt}
	if _, err = s.nativeAPKMigrationDeclaration(ctx, proof); err != nil {
		return fail("NATIVE_MIGRATION_AUTHORITY_REQUIRED")
	}
	updated, err := client.MigrateNativeAPK(ctx, proof)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("update.native.apk_migration_failed", map[string]any{"error": err.Error()})
		}
		return fail("NATIVE_APK_MIGRATION_FAILED")
	}
	if _, err = s.nativeAPKMigrationDeclaration(ctx, proof); err != nil {
		return fail("NATIVE_MIGRATION_AUTHORITY_LOST")
	}
	if err = s.narStore.MigrateNativeAPKPublication(ctx, task.AppID, task.InstallationSHA256, receipt, updated); err != nil {
		return fail("NATIVE_MIGRATION_RECEIPT_COMMIT_FAILED")
	}
	return updated, nil
}

// The existing pending update and canonical job lease jointly authorize exact replay.
func (s *Server) authorizeFinalizingAPK(job store.WorkerJob, in finalizingIntent) (finalizingTask, error) {
	if job.Type != finalizingJobType || job.OwnerID != finalizingOwner || job.OrganizationID != store.DefaultOrganizationID || !in.APK || in.Base != "" {
		return finalizingTask{}, errors.New("NATIVE_MIGRATION_JOB_INVALID")
	}
	st, err := s.readPendingUpdate()
	if err != nil || st.Completed || st.ID != in.OperationID || st.TargetRelease != runningReleaseArtifact() || st.Finalization == nil || st.Finalization.Release != buildinfo.Version || !st.Finalization.Planned || st.Finalization.Error != "" || s.cfg.SafeMode || s.cfg.RecoveryMode || s.shuttingDown.Load() {
		return finalizingTask{}, errors.New("NATIVE_MIGRATION_INTENT_INVALID")
	}
	for _, task := range st.Finalization.Tasks {
		if task.APK != nil && !task.Done && task.Reference == in.Reference && task.JobID == job.ID && task.APK.ProviderID == in.ProviderID {
			return task, nil
		}
	}
	return finalizingTask{}, errors.New("NATIVE_MIGRATION_JOB_NOT_BOUND")
}
func (s *Server) nativeAPKMigrationDeclaration(ctx context.Context, proof runtimeprovider.NativeAPKInstallProof) (nar.NativeInstallDeclaration, error) {
	plan, err := os.ReadFile("/nelvi/instance/runtime/host-plan.json")
	if err != nil {
		return nar.NativeInstallDeclaration{}, err
	}
	return s.nativeAPKMigrationDeclarationForPlan(ctx, proof, plan)
}
func (s *Server) nativeAPKMigrationDeclarationForPlan(ctx context.Context, proof runtimeprovider.NativeAPKInstallProof, plan []byte) (nar.NativeInstallDeclaration, error) {
	var zero nar.NativeInstallDeclaration
	deny := errors.New("native APK migration authorization denied")
	if !proof.Valid() || proof.Migration == nil || s.jobs == nil || s.narStore == nil || s.runtime == nil || ctx.Err() != nil {
		return zero, deny
	}
	job, ok, err := s.jobs.Get(ctx, proof.JobID)
	if err != nil || !ok || job.State != store.JobRunning || job.CancelRequested || job.Attempts != proof.Attempt || job.LeaseOwner != proof.LeaseOwner || !job.LeaseExpiresAt.After(time.Now().UTC()) {
		return zero, deny
	}
	var in finalizingIntent
	if json.Unmarshal(job.Payload, &in) != nil {
		return zero, deny
	}
	task, err := s.authorizeFinalizingAPK(job, in)
	if err != nil || !sameNativeAPKIdentity(*task.APK, *proof.Migration) {
		return zero, deny
	}
	// The immutable installed receipt, not a new caller-supplied declaration,
	// remains the authorization for replaying its pinned package closure.
	if selectedNativeV2Provider(plan) != proof.ProviderID {
		return zero, deny
	}
	provider, err := s.runtime.GetProvider(ctx, proof.ProviderID)
	if err != nil || provider.Version != buildinfo.Version || runtimeprovider.NativeProviderLifecycle(provider) != proof.Generation || !s.installedProviderEnabled(provider) {
		return zero, deny
	}
	return s.narStore.NativeAPKMigrationDeclaration(task.AppID, task.InstallationSHA256, *proof.Migration)
}
