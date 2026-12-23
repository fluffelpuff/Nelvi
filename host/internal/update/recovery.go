package update

import (
	"context"
	"errors"
	"fmt"
	"nelvi.host/internal/deployment"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
)

// RecoveryReport reconciles facts without changing service, registry or journal.
// It intentionally never offers a "clear lock" action: completing a Core
// maintenance record is different from proving an entire upgrade succeeded.
type RecoveryReport struct {
	Schema                 string                `json:"schema"`
	Instance               string                `json:"instance"`
	Locked                 bool                  `json:"locked"`
	PendingStep            Phase                 `json:"pendingStep,omitempty"`
	PendingAt              string                `json:"pendingAt,omitempty"`
	SourceManifestSHA256   string                `json:"sourceManifestSha256,omitempty"`
	ReleaseManifestSHA256  string                `json:"releaseManifestSha256,omitempty"`
	ReleaseProofError      string                `json:"releaseProofError,omitempty"`
	JournalPhase           string                `json:"journalPhase,omitempty"`
	OperationID            string                `json:"operationId,omitempty"`
	SourceRelease          string                `json:"sourceRelease,omitempty"`
	TargetRelease          string                `json:"targetRelease,omitempty"`
	RegisteredRelease      string                `json:"registeredRelease,omitempty"`
	ConfigurationCutover   *ConfigurationCutover `json:"configurationCutover,omitempty"`
	ConfigurationCommitted *bool                 `json:"configurationCommitted,omitempty"`
	Core                   *deployment.Status    `json:"core,omitempty"`
	CoreError              string                `json:"coreError,omitempty"`
	Frontend               *Diagnosis            `json:"frontend,omitempty"`
	FrontendError          string                `json:"frontendError,omitempty"`
	CoreUpdateMatches      bool                  `json:"coreUpdateMatches"`
	FrontendMatchesTarget  bool                  `json:"frontendMatchesTarget"`
	SafeToUnlock           bool                  `json:"safeToUnlock"`
	Action                 string                `json:"action"`
	Blockers               []string              `json:"blockers"`
}

// ClassifyRecovery only identifies a *candidate* for a future independently
// verified reconciliation. No assessment is sufficient to authorize mutation.
func ClassifyRecovery(id string, journal map[string]any, registered string, core *deployment.Status, frontend *Diagnosis) RecoveryReport {
	r := RecoveryReport{Schema: "nelvi.host-recovery-diagnosis/v1", Instance: id, Locked: journal != nil, RegisteredRelease: registered,
		Core: core, Frontend: frontend, Action: "manual-recovery-required", Blockers: []string{}}
	if journal == nil {
		r.Action = "none"
		return r
	}
	r.JournalPhase, _ = journal["phase"].(string)
	r.OperationID, _ = journal["operationId"].(string)
	r.SourceRelease, _ = journal["from"].(string)
	r.TargetRelease, _ = journal["to"].(string)
	if !operationRe.MatchString(r.OperationID) {
		r.Blockers = append(r.Blockers, "UNKNOWN_UPDATE_OPERATION")
	}
	if r.TargetRelease == "" || registered != r.TargetRelease {
		r.Blockers = append(r.Blockers, "REGISTRY_TARGET_MISMATCH")
	}
	if core == nil {
		r.Blockers = append(r.Blockers, "CORE_NOT_ATTESTED")
	} else {
		r.CoreUpdateMatches = core.OperationID == r.OperationID && core.Phase == "completed" && core.CoreVersion == r.TargetRelease
		if !r.CoreUpdateMatches {
			r.Blockers = append(r.Blockers, "CORE_UPDATE_NOT_COMPLETED_OR_VERSION_MISMATCH")
		}
	}
	r.FrontendMatchesTarget = frontend != nil && frontend.Ready && frontend.Release == r.TargetRelease && frontend.NginxServedVersion == hostpath.ProductVersion(r.TargetRelease)
	if !r.FrontendMatchesTarget {
		r.Blockers = append(r.Blockers, "FRONTEND_NOT_VERIFIED")
	}
	if r.JournalPhase != "completed" && r.JournalPhase != string(Committed) {
		r.Blockers = append(r.Blockers, "JOURNAL_NOT_COMPLETED")
	}
	if len(r.Blockers) == 0 {
		// A live snapshot alone cannot verify historical volume/DB migration
		// evidence or safely archive the authoritative existing JS journal.
		r.Action = "reconciliation-candidate-manual-review"
		r.Blockers = append(r.Blockers, "DB_AND_VOLUME_EVIDENCE_REQUIRED")
	}
	return r
}

// DiagnoseRecovery is read-only. Failure to query one service is reported as
// evidence missing, never as proof of success or permission to remove a lock.
func DiagnoseRecovery(ctx context.Context, reg instances.Registry, cli engine.Client, id string) (RecoveryReport, error) {
	inst, err := reg.Read(id)
	if err != nil {
		return RecoveryReport{}, err
	}
	locked, err := reg.Locked(id)
	if err != nil {
		return RecoveryReport{}, fmt.Errorf("unsafe recovery lock: %w", err)
	}
	if !locked {
		return ClassifyRecovery(id, nil, release(inst), nil, nil), nil
	}
	journal, err := reg.Journal(id)
	if err != nil {
		return RecoveryReport{}, err
	}
	var durable *DurableJournal
	if journal["schema"] == journalSchema {
		goJournal, err := (JournalStore{Registry: reg, InstanceID: id}).Read()
		if err != nil {
			return RecoveryReport{}, err
		}
		project, err := inst.Project()
		if err != nil {
			return RecoveryReport{}, err
		}
		if goJournal.Project != project {
			return RecoveryReport{}, errors.New("RECOVERY_JOURNAL_OWNER_MISMATCH")
		}
		durable = &goJournal
		journal = map[string]any{"schema": journalSchema, "instance": id, "engine": inst.Engine,
			"phase": string(goJournal.Phase), "operationId": goJournal.OperationID,
			"from": goJournal.SourceRelease, "to": goJournal.TargetRelease}
	} else if journal["instance"] != id || journal["engine"] != inst.Engine {
		return RecoveryReport{}, errors.New("RECOVERY_JOURNAL_OWNER_MISMATCH")
	}
	var core *deployment.Status
	var front *Diagnosis
	var coreErr, frontErr string
	c, e := deployment.Observe(ctx, reg, cli, id)
	if e == nil {
		core = &c
	} else {
		coreErr = e.Error()
	}
	d, e := Diagnose(ctx, reg, cli, id)
	if e == nil {
		front = &d
	} else {
		frontErr = e.Error()
	}
	report := ClassifyRecovery(id, journal, release(inst), core, front)
	if durable != nil {
		report.PendingStep, report.PendingAt = durable.PendingStep, durable.PendingAt
		if plan := durable.ConfigurationCutover; plan != nil {
			report.ConfigurationCutover = plan
			applied := inst.Configuration != nil && *inst.Configuration == plan.Target && durable.verifyTargetConfiguration(reg) == nil
			report.ConfigurationCommitted = &applied
			if !applied {
				report.Blockers = append(report.Blockers, "TARGET_CONFIGURATION_NOT_COMMITTED")
			}
		}
		report.SourceManifestSHA256, report.ReleaseManifestSHA256 = durable.SourceManifestSHA256, durable.ReleaseManifestSHA256
		if _, e := recoveryDeploymentRoot(reg.Home, *durable); e != nil {
			report.ReleaseProofError = e.Error()
			report.Blockers = append(report.Blockers, "PINNED_RELEASE_UNVERIFIED")
		}
	}
	if durable != nil && report.ReleaseProofError == "" {
		report.Action = "resume-on-update"
	}
	report.CoreError = coreErr
	report.FrontendError = frontErr
	return report, nil
}

func release(inst instances.Instance) string {
	if inst.ActiveRelease == nil {
		return ""
	}
	return *inst.ActiveRelease
}

// pendingBatchRecoveries validates every selection before any transaction is
// resumed. The requested release may equal or follow an outstanding target,
// never replace it or implicitly downgrade it.
func pendingBatchRecoveries(reg instances.Registry, ids []string, target string) ([]DurableJournal, error) {
	if _, err := IsNewerRelease(target, target); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var pending []DurableJournal
	for _, id := range ids {
		if seen[id] {
			return nil, fmt.Errorf("INSTANZ_DOPPELT: %s", id)
		}
		seen[id] = true
		inst, err := reg.Read(id)
		if err != nil {
			return nil, err
		}
		if inst.Status != "running" || inst.ActiveRelease == nil || inst.Legacy != nil {
			return nil, fmt.Errorf("INSTANZ_NICHT_IM_GO_HOSTPFAD: %s", id)
		}
		locked, err := reg.Locked(id)
		if err != nil {
			return nil, fmt.Errorf("UPDATE_RECOVERY_LOCK_INVALID_%s: %w", id, err)
		}
		if !locked {
			if newer, e := IsNewerRelease(target, *inst.ActiveRelease); e != nil || (!newer && hostpath.ProductVersion(target) != hostpath.ProductVersion(*inst.ActiveRelease)) {
				return nil, fmt.Errorf("KEIN_NEUERES_RELEASE_FUER_%s: %s → %s", id, *inst.ActiveRelease, target)
			}
			continue
		}
		j, err := (JournalStore{Registry: reg, InstanceID: id}).Read()
		if err != nil {
			return nil, fmt.Errorf("UPDATE_RECOVERY_JOURNAL_INVALID_%s: %w", id, err)
		}
		project, err := inst.Project()
		if err != nil || project != j.Project || (*inst.ActiveRelease != j.SourceRelease && *inst.ActiveRelease != j.TargetRelease) {
			return nil, fmt.Errorf("RECOVERY_TRANSACTION_IDENTITY_CHANGED: %s", id)
		}
		if newer, e := IsNewerRelease(target, j.TargetRelease); e != nil || (!newer && hostpath.ProductVersion(target) != hostpath.ProductVersion(j.TargetRelease)) {
			return nil, fmt.Errorf("UPDATE_RECOVERY_TARGET_NEWER_THAN_REQUEST_%s: %s", id, j.TargetRelease)
		}
		pending = append(pending, j)
	}
	return pending, nil
}

// Recovery is a barrier before new batch preparation, using the same locked
// Resume driver as the explicit diagnostic command. No new maintenance window
// or transaction is created while a selected original journal remains open,
// except that a newer release takes over one that cannot be resumed. Those
// journals are returned by instance and replaced once the new plan is sealed.
func recoverBatch(ctx context.Context, reg instances.Registry, cli engine.Client, ids []string, target string, report func(string)) ([]UpdateResult, map[string]*DurableJournal, error) {
	pending, err := pendingBatchRecoveries(reg, ids, target)
	if err != nil {
		return nil, nil, err
	}
	type recoveryMember struct {
		journal DurableJournal
		host    LiveUpdate
	}
	members := make([]recoveryMember, 0, len(pending))
	// Verify every selected recovery daemon before advancing any transaction.
	for _, j := range pending {
		if err = ctx.Err(); err != nil {
			return nil, nil, err
		}
		inst, e := reg.Read(j.InstanceID)
		if e != nil {
			return nil, nil, e
		}
		if j.PendingStep == DinDOuterActivated {
			if e = RecoverPendingDinDOuter(ctx, reg, cli, j.InstanceID, j.OperationID, j.EngineID); e != nil {
				return nil, nil, e
			}
		}
		inner, e := cli.ForInstance(ctx, reg.Home, inst)
		if e != nil {
			return nil, nil, fmt.Errorf("UPDATE_RECOVERY_ENGINE_%s: %w", j.InstanceID, e)
		}
		daemon, e := inner.Daemon(ctx)
		if e != nil || daemon != j.EngineID {
			return nil, nil, fmt.Errorf("UPDATE_RECOVERY_ENGINE_CHANGED_%s", j.InstanceID)
		}
		members = append(members, recoveryMember{j, LiveUpdate{Registry: reg, Docker: inner, Progress: func(id string, phase Phase) { report("NELVI_RECOVERY_PHASE|" + id + "|" + string(phase)) }}})
	}
	resume := func(m recoveryMember) (UpdateResult, DurableJournal, error) {
		j, host := m.journal, m.host
		current, e := (JournalStore{Registry: reg, InstanceID: j.InstanceID}).Read()
		if e != nil || current.OperationID != j.OperationID || current.EngineID != j.EngineID {
			return UpdateResult{}, j, fmt.Errorf("UPDATE_RECOVERY_TRANSACTION_CHANGED_%s", j.InstanceID)
		}
		j = current
		report("NELVI_RECOVERY_BEGIN|" + j.InstanceID + "|" + j.TargetRelease + "|" + string(j.Phase) + "|" + string(j.PendingStep))
		res, e := host.Resume(ctx, j.InstanceID, j.OperationID, j.EngineID, true)
		if e != nil {
			current, readErr := (JournalStore{Registry: reg, InstanceID: j.InstanceID}).Read()
			if readErr == nil && current.OperationID == j.OperationID && current.EngineID == j.EngineID {
				j = current
			}
			return res, j, fmt.Errorf("UPDATE_RECOVERY_BLOCKED_%s [target=%s phase=%s pending=%s]: %w", j.InstanceID, j.TargetRelease, j.Phase, j.PendingStep, e)
		}
		return res, j, nil
	}
	var results []UpdateResult
	takeovers := map[string]*DurableJournal{}
	for _, m := range members {
		j := m.journal
		res, stuck, e := resume(m)
		if e != nil {
			if ctx.Err() != nil {
				return results, nil, e
			}
			if blocked := takeoverAllowed(stuck, target); blocked != nil {
				return results, nil, errors.Join(e, blocked)
			}
			takeovers[j.InstanceID] = &stuck
			report(fmt.Sprintf("%s: the update to %s cannot be resumed (%v); release %s takes it over", j.InstanceID, stuck.TargetRelease, e, target))
			continue
		}
		locked, e := reg.Locked(j.InstanceID)
		if e != nil || locked || res.Phase != Committed || res.OperationID != j.OperationID || res.To != j.TargetRelease {
			return results, nil, fmt.Errorf("UPDATE_RECOVERY_COMMIT_UNVERIFIED_%s", j.InstanceID)
		}
		results = append(results, res)
		report("NELVI_RECOVERY_DONE|" + j.InstanceID + "|" + j.TargetRelease)
		if res.RetentionWarning != "" {
			report(fmt.Sprintf("%s: Release cleanup incomplete: %s", j.InstanceID, res.RetentionWarning))
		}
	}
	return results, takeovers, nil
}

func recoveryIncluded(results []UpdateResult, id, target string) bool {
	for _, r := range results {
		if r.Instance == id && r.To == target && r.Phase == Committed {
			return true
		}
	}
	return false
}

// A retry after a partially completed batch may include already-current
// instances. They are no-ops only after independent live readiness checks.
func verifyAlreadyUpdated(ctx context.Context, reg instances.Registry, cli engine.Client, id, target string) error {
	meta, err := VerifyRelease(reg.Home, target)
	if err != nil {
		return err
	}
	if err := VerifyDinDRelease(ctx, reg, cli, target); err != nil {
		return err
	}
	inst, err := reg.Read(id)
	if err != nil {
		return err
	}
	if inst.ActiveRelease == nil || *inst.ActiveRelease != target || inst.SelectedRelease != target {
		return errors.New("UPDATE_CURRENT_RELEASE_CHANGED")
	}
	configuration, err := reg.DeploymentConfiguration(inst)
	if err != nil {
		return err
	}
	// Keep the host-side release and ownership proof (not merely the HTTP
	// version), then use the same live configuration gate as installation.
	front, err := Diagnose(ctx, reg, cli, id)
	if err != nil {
		return err
	}
	if !front.Ready || front.Release != target {
		return errors.New("UPDATE_CURRENT_FRONTEND_NOT_READY")
	}
	snap, err := cli.SnapshotProject(ctx, reg.Home, inst)
	if err != nil {
		return err
	}
	if snap.DaemonID != front.DaemonID {
		return errors.New("UPDATE_CURRENT_DAEMON_CHANGED")
	}
	if err = VerifyQuiescentConfiguration(ctx, cli, snap, meta, configuration); err != nil {
		return err
	}
	if meta.RuntimeContract == serviceRuntimeContract {
		p, e := readServiceLaunch(reg.Home, id, snap.DaemonID)
		if e != nil {
			return e
		}
		if p.Mode != configuration.InstallMode() {
			return errors.New("MANAGED_SERVICE_PROFILE_CONFIGURATION_MISMATCH")
		}
		image, err := ServiceRuntimeImage(ctx, cli, meta.Architecture, meta.RuntimeLauncher)
		if err != nil {
			return err
		}
		if image != p.ServiceRuntimeImageID || p.RuntimeLauncher != meta.RuntimeLauncher {
			return errors.New("MANAGED_SERVICE_LAUNCH_IMAGE_CHANGED")
		}
		if meta.RuntimeLauncher == runtimeLauncherV2 {
			core, e := CoreRuntimeImage(ctx, cli, meta.Architecture, meta.RuntimeLauncher)
			if e != nil || core != p.CoreRuntimeImageID {
				return errors.New("CORE_RUNTIME_LAUNCH_IMAGE_CHANGED")
			}
		}
		if p.FrontendRuntimeImage == instances.FrontendRuntimeV3 {
			front, e := service(snap, "nelvi-frontend")
			if e != nil {
				return e
			}
			target, e := FrontendRuntimeImage(ctx, cli, meta.Architecture)
			if e != nil || front.ImageID != target || (p.FrontendRuntimeImageID != "" && p.FrontendRuntimeImageID != target) {
				return errors.New("FRONTEND_RUNTIME_IMAGE_MISMATCH")
			}
			if e = VerifyFileIngressConfiguration(ctx, reg, cli, snap); e != nil {
				return e
			}
		}
		return VerifyManagedServiceReadiness(ctx, cli, snap, meta, image)
	}
	return verifyProjectReadiness(ctx, cli, snap, target)
}
