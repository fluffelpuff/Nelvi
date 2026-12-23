package update

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"nelvi.host/internal/deployment"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// LiveUpdate owns the one offline source-to-target transaction. There is no
// secondary updater, no wholesale Compose redeployment or volume mutation,
// and no implicit rollback after the target Core could have migrated its DB.
// Controller activation uses the verified release-backed runtime.
type LiveUpdate struct {
	Registry instances.Registry
	Docker   engine.Client
	// Progress observes already committed phases; it cannot alter the transaction.
	Progress func(string, Phase)
	// PhaseStarted reports actual work, not an anticipated phase or proof.
	PhaseStarted                  func(string, Phase)
	hostLockHeld                  bool
	hostConsumers                 []string
	nativeV2Prepared              *NativeV2Candidates
	outerPrepared                 *preparedDinDOuter
	desiredConfiguration          *instances.SystemConfiguration
	releaseManifestSHA            string
	resumeOperation, resumeDaemon string
	// takeover is the interrupted journal that a newer release replaces.
	takeover *DurableJournal
}
type UpdateResult struct {
	Schema           string `json:"schema"`
	Instance         string `json:"instance"`
	OperationID      string `json:"operationId"`
	From             string `json:"from"`
	To               string `json:"to"`
	Phase            Phase  `json:"phase"`
	RetentionWarning string `json:"retentionWarning,omitempty"`
	AlreadyCurrent   bool   `json:"alreadyCurrent,omitempty"`
}

func (x LiveUpdate) deploymentRoot(j DurableJournal) string {
	return j.deploymentRoot(x.Registry.Home)
}

func updateUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}
func evidence(j DurableJournal, info string) []byte {
	return []byte(fmt.Sprintf("instance=%s\noperation=%s\ndaemon=%s\nphase=%s\n%s", j.InstanceID, j.OperationID, j.EngineID, j.Phase, info))
}
func containerIdentity(s engine.Snapshot) (map[string]string, map[string]string) {
	ids := map[string]string{}
	mounts := map[string]string{}
	for _, c := range s.Containers {
		ids[c.Service] = c.ID
		for _, m := range c.Mounts {
			mounts[c.Service+":"+m.Destination] = fmt.Sprintf("%s|%s|%s|%t", m.Type, m.Name, m.Source, m.RW)
		}
	}
	return ids, mounts
}
func (x LiveUpdate) pinnedComposeSnapshot(ctx context.Context, j DurableJournal) (engine.Snapshot, error) {
	var zero engine.Snapshot
	inst, err := x.Registry.Read(j.InstanceID)
	if err != nil {
		return zero, err
	}
	var s engine.Snapshot
	if j.FrontendRuntimeImageID != "" {
		s, err = x.Docker.SnapshotDuringLauncherReplacement(ctx, x.Registry.Home, inst, j.coreReplacementPending(), j.frontendReplacementPending(), instances.FrontendRuntimeV3)
	} else if j.coreReplacementPending() {
		s, err = x.Docker.SnapshotDuringCoreReplacement(ctx, x.Registry.Home, inst)
	} else {
		s, err = x.Docker.SnapshotProject(ctx, x.Registry.Home, inst)
	}
	if err != nil {
		return zero, err
	}
	if s.DaemonID != j.EngineID || s.Project != j.Project {
		return zero, errors.New("DOCKER_ENGINE_CHANGED")
	}
	if err := checkPinnedInventory(j, s); err != nil {
		return zero, err
	}
	return s, nil
}

func (x LiveUpdate) pinnedSnapshot(ctx context.Context, j DurableJournal) (engine.Snapshot, error) {
	var zero engine.Snapshot
	s, err := x.pinnedComposeSnapshot(ctx, j)
	if err != nil {
		return zero, err
	}
	if j.NativeV2Mounts != nil {
		controller, e := service(s, "nelvi-service-controller")
		if e != nil {
			return zero, e
		}
		plan := *j.NativeV2Mounts
		if j.NativeV2Target != nil {
			plan.Staged = j.NativeV2Target
		}
		if j.NativeV2Reconcile && j.PendingStep == FilesActivated && j.NativeV2Target == nil {
			// An interrupted replacement may have removed one exact old writer
			// already. Verify only the journal-authorized transitional topology.
			if !stopped(s) {
				return zero, errors.New("P11_CUTOVER_REQUIRES_STOPPED_WRITERS")
			}
			_, _, e = reconcileNativeV2Topology(ctx, x.Docker, j, controller, false)
		} else {
			e = verifyNativeV2ControllerVolumes(ctx, x.Docker, j.InstanceID, j.EngineID, plan, controller, false)
		}
		if e != nil {
			return zero, e
		}
	}
	return s, nil
}

// Validate the controller shell and its release mounts. An unchanged shell
// is valid; a necessary replacement is pinned to the prepared image and the
// authorized cutover. Other services retain their existing inventory checks.
func checkPinnedInventory(j DurableJournal, s engine.Snapshot) error {
	ids, mounts := containerIdentity(s)
	if err := normalizeServiceRuntimeInventory(j, s, ids, mounts); err != nil {
		return err
	}
	expectedMounts := len(j.VolumeIDs)
	if j.ControllerImageID != "" {
		allowed, required := controllerMountCutover(j)
		replaced := ids["nelvi-service-controller"] != j.DockerContainerIDs["nelvi-service-controller"]
		if replaced && !allowed {
			return errors.New("CONTROLLER_CUTOVER_PHASE_MISMATCH")
		}
		if replaced || required {
			c, err := service(s, "nelvi-service-controller")
			if err != nil || c.Image != ControllerRuntimeTag || c.ImageID != j.ControllerImageID {
				return errors.New("CONTROLLER_RUNTIME_IMAGE_MISMATCH")
			}
			for k, v := range runtimeMounts(j, "nelvi-service-controller") {
				if mounts[k] != v {
					return errors.New("CONTROLLER_RUNTIME_MOUNT_MISMATCH")
				}
				if _, existing := j.VolumeIDs[k]; !existing {
					expectedMounts++
				}
			}
		}
	}
	if j.NativeEgressMount {
		allowed, required := controllerMountCutover(j)
		replaced := ids["nelvi-service-controller"] != j.DockerContainerIDs["nelvi-service-controller"]
		if replaced && !allowed {
			return errors.New("NATIVE_EGRESS_CONTROLLER_CUTOVER_PHASE_MISMATCH")
		}
		if _, existing := j.VolumeIDs[nativeEgressMountKey]; !existing && (replaced || required) {
			if mounts[nativeEgressMountKey] != nativeEgressMountIdentity {
				return errors.New("NATIVE_EGRESS_PLANNED_MOUNT_MISSING_OR_CHANGED")
			}
			expectedMounts++
		}
	}
	if j.NativeImageMount {
		allowed, required := controllerMountCutover(j)
		replaced := ids["nelvi-service-controller"] != j.DockerContainerIDs["nelvi-service-controller"]
		if replaced && !allowed {
			return errors.New("NATIVE_IMAGE_COORDINATION_CUTOVER_PHASE_MISMATCH")
		}
		if _, existing := j.VolumeIDs[nativeImageLockKey]; !existing && (replaced || required) {
			if mounts[nativeImageLockKey] != nativeImageLockIdentity {
				return errors.New("NATIVE_IMAGE_COORDINATION_MOUNT_MISSING_OR_CHANGED")
			}
			expectedMounts++
		}
	}
	if j.NativeV2Mounts != nil {
		if err := j.validateNativeV2Mounts(); err != nil {
			return err
		}
		allowed, required := controllerMountCutover(j)
		replaced := ids["nelvi-service-controller"] != j.DockerContainerIDs["nelvi-service-controller"]
		if replaced && !allowed {
			return errors.New("P11_CONTROLLER_CUTOVER_PHASE_MISMATCH")
		}
		for _, m := range j.NativeV2Mounts.specs() {
			if _, existing := j.VolumeIDs[m.key()]; !existing && (replaced || required) {
				if mounts[m.key()] != m.identity() {
					return errors.New("P11_CONTROLLER_PLANNED_MOUNT_MISSING_OR_CHANGED")
				}
				expectedMounts++
			}
		}
	}
	if len(ids) != len(j.DockerContainerIDs) || len(mounts) != expectedMounts {
		return errors.New("UPDATE_CONTAINER_OR_VOLUME_SET_CHANGED")
	}
	for key, v := range j.DockerContainerIDs {
		if ids[key] != v {
			if key != "nelvi-service-controller" || j.ControllerImageID == "" {
				return fmt.Errorf("UPDATE_CONTAINER_ID_CHANGED: %s", key)
			}
			matched := false
			for _, c := range s.Containers {
				if c.Service == key && c.ID == ids[key] && c.Image == ControllerRuntimeTag && c.ImageID == j.ControllerImageID {
					matched = true
				}
			}
			if !matched {
				return errors.New("CONTROLLER_REPLACEMENT_NOT_VERIFIED")
			}
		}
	}
	for key, v := range j.VolumeIDs {
		if mounts[key] != v {
			return fmt.Errorf("UPDATE_MOUNT_ID_CHANGED: %s", key)
		}
	}
	return nil
}
func (x LiveUpdate) preflight(ctx context.Context, id, target, expectedDaemon string) (engine.Snapshot, instances.Instance, error) {
	inst, err := x.Registry.Read(id)
	if err != nil {
		return engine.Snapshot{}, inst, err
	}
	configuration, err := x.Registry.DeploymentConfiguration(inst)
	if err != nil {
		return engine.Snapshot{}, inst, err
	}
	if err = VerifyDistribution(x.Registry.Home, target, configuration.Distribution); err != nil {
		return engine.Snapshot{}, inst, err
	}
	if x.Docker.InnerContainer != "nelvi-dind-"+inst.ID {
		return engine.Snapshot{}, inst, errors.New("DIND_REQUIRES_INNER_ENGINE")
	}
	p, err := planUpgradeConfiguration(ctx, x.Registry, x.Docker, id, target, x.desiredConfiguration, x.takeover)
	if err != nil {
		return engine.Snapshot{}, inst, err
	}
	if !p.Ready {
		return engine.Snapshot{}, inst, fmt.Errorf("UPDATE_PREFLIGHT_BLOCKED: %s", strings.Join(p.Blockers, ","))
	}
	snapshot, err := x.Docker.SnapshotProject(ctx, x.Registry.Home, inst)
	if err != nil {
		return snapshot, inst, err
	}
	if snapshot.DaemonID != expectedDaemon || expectedDaemon == "" {
		return snapshot, inst, errors.New("DOCKER_ENGINE_CHANGED")
	}
	if err = VerifyWorkspacePortTopology(ctx, x.Docker, configuration, snapshot); err != nil {
		return snapshot, inst, err
	}
	if x.desiredConfiguration != nil {
		if err = verifyCoreConfiguration(ctx, x.Docker, snapshot, *inst.ActiveRelease, configuration, nil, false); err != nil {
			return snapshot, inst, err
		}
	}
	for _, c := range snapshot.Containers {
		if c.Service == "object-store-init" {
			if c.Running {
				return snapshot, inst, errors.New("OBJECT_STORE_INITIALIZER_STILL_RUNNING")
			}
		} else if !c.Running && !isManagedRuntimeService(c.Service) && x.takeover == nil {
			return snapshot, inst, fmt.Errorf("APPLICATION_NOT_RUNNING: %s", c.Service)
		}
	}
	return snapshot, inst, nil
}
func (x LiveUpdate) Apply(ctx context.Context, id, target, expectedDaemon string, confirm bool) (_ UpdateResult, retErr error) {
	if !confirm || target == "" || expectedDaemon == "" {
		return UpdateResult{}, errors.New("UPGRADE_REQUIRES_RELEASE_DAEMON_AND_CONFIRMATION")
	}
	snapshot, inst, err := x.preflight(ctx, id, target, expectedDaemon)
	if err != nil {
		return UpdateResult{}, err
	}
	if err = recoverNativePreparation(ctx, x.Registry, x.Docker, id); err != nil {
		return UpdateResult{}, err
	}
	// The single-instance entry point must prepare the image as carefully as
	// the interactive batch path; an immutable Core-only release is not enough.
	root, meta, manifestSHA, err := DeploymentRelease(x.Registry.Home, target)
	if err != nil {
		return UpdateResult{}, err
	}
	config, err := x.Registry.DeploymentConfiguration(inst)
	if err != nil {
		return UpdateResult{}, err
	}
	if x.desiredConfiguration != nil {
		config = *x.desiredConfiguration
	}
	if err = VerifyComponentArtifacts(meta, config); err != nil {
		return UpdateResult{}, err
	}
	x.Docker.WorkDir = root
	sealed := false
	defer func() {
		if !sealed {
			retErr = errors.Join(retErr, cleanupNativePreparation(ctx, x.Registry, x.Docker, id))
		}
	}()
	managed, err := planUpdateImagePreparation(ctx, x.Docker, snapshot, root, target)
	if err != nil {
		return UpdateResult{}, err
	}
	images, err := prepareUpdateImages(ctx, x.Registry, x.Docker, inst, snapshot, root, target, meta.Architecture, expectedDaemon, config, managed, x.desiredConfiguration != nil, nil)
	if err != nil {
		return UpdateResult{}, err
	}
	x.nativeV2Prepared, x.outerPrepared = images.native, images.outer
	x.releaseManifestSHA = manifestSHA
	j, err := x.planUpdate(ctx, id, target, expectedDaemon, images.controller, images.terminal, images.nativeBase, root)
	if err != nil {
		return UpdateResult{}, err
	}

	store := JournalStore{Registry: x.Registry, InstanceID: id}
	if err = store.Create(j); err != nil {
		return UpdateResult{}, err
	}
	sealed = true
	// From here, even cancellation retains the journal and original operation.
	return x.execute(ctx, store)
}

func (x LiveUpdate) planUpdate(ctx context.Context, id, target, expectedDaemon, controllerImageID, terminalImageID, nativeRuntimeImageID, sourceRoot string) (DurableJournal, error) {
	root, meta, manifestSHA, err := DeploymentRelease(x.Registry.Home, target)
	if err != nil {
		return DurableJournal{}, err
	}
	if x.releaseManifestSHA == "" || x.releaseManifestSHA != manifestSHA {
		return DurableJournal{}, errors.New("UPDATE_PINNED_RELEASE_MANIFEST_CHANGED")
	}
	if sourceRoot != root {
		return DurableJournal{}, errors.New("UPDATE_DEPLOYMENT_SOURCE_NOT_CANONICAL")
	}
	if meta.Services["nelvi-service-controller"].Executable != "bin/nelvi-service-controller" || !validControllerProof(controllerImageID, sourceRoot, target) {
		return DurableJournal{}, errors.New("CONTROLLER_RELEASE_IMAGE_NOT_VERIFIED")
	}
	snapshot, inst, err := x.preflight(ctx, id, target, expectedDaemon)
	if err != nil {
		return DurableJournal{}, err
	}
	terminalDisabled := inst.Configuration != nil && inst.Configuration.TerminalRuntimeDisabled
	nativeDisabled := inst.Configuration != nil && inst.Configuration.NativeRuntimeDisabled
	if x.desiredConfiguration != nil {
		terminalDisabled = x.desiredConfiguration.TerminalRuntimeDisabled
		nativeDisabled = x.desiredConfiguration.NativeRuntimeDisabled
	}
	if (!terminalDisabled && !validControllerProof(terminalImageID, sourceRoot, target)) || (terminalDisabled && terminalImageID != "") {
		return DurableJournal{}, errors.New("TERMINAL_RUNTIME_IMAGE_NOT_VERIFIED")
	}
	prepared := x.nativeV2Prepared
	if prepared == nil || x.outerPrepared == nil {
		return DurableJournal{}, errors.New("UPDATE_IMAGES_NOT_PREPARED")
	}
	if err := verifyNativeV2CandidateImages(ctx, x.Docker.Run, *prepared, id, expectedDaemon, target, meta.Architecture, nativeDisabled); err != nil {
		return DurableJournal{}, err
	}
	// Verified outer DinD upgrade is prepared before the immutable journal exists.
	// Build against the selected outer Docker context, never the inner daemon.
	// A missing proof means the existing outer daemon is already healthy.
	egressMount, egressGID, err := checkNativeEgressPlan(ctx, x.Docker, snapshot, sourceRoot, target, x.hostConsumers...)
	if err != nil {
		return DurableJournal{}, err
	}

	hostDigest, err := plannedNativeEgressHostDigest(sourceRoot, egressMount)
	if err != nil {
		return DurableJournal{}, err
	}
	if egressMount {
		if _, e := NativeEgressOverlay(egressGID, expectedDaemon); e != nil {
			return DurableJournal{}, e
		}
	}
	_, originalMounts := containerIdentity(snapshot)
	imageMount, err := planNativeImageMount(x.Docker, originalMounts)
	if err != nil {
		return DurableJournal{}, err
	}
	if imageMount {
		if err = PrepareNativeImageMount(ctx, x.Docker, id, expectedDaemon); err != nil {
			return DurableJournal{}, err
		}
	}
	if !nativeDisabled && (egressMount || imageMount) {
		imageID, e := inspectNativeRuntimeImage(ctx, x.Docker, target)
		if e != nil || !dockerImageDigest.MatchString(nativeRuntimeImageID) || imageID != nativeRuntimeImageID {
			return DurableJournal{}, errors.New("NATIVE_RUNTIME_IMAGE_NOT_VERIFIED")
		}
	} else if nativeRuntimeImageID != "" {
		return DurableJournal{}, errors.New("NATIVE_EGRESS_PLAN_CHANGED_DURING_BUILD")
	}
	if err = verifyPreparedOuter(ctx, x.Docker, id, target, *x.outerPrepared); err != nil {
		return DurableJournal{}, err
	}
	dindImageID, dindOriginalID := x.outerPrepared.image, x.outerPrepared.original
	op, err := updateUUID()
	if err != nil {
		return DurableJournal{}, err
	}
	ids, mounts := containerIdentity(snapshot)
	project, err := inst.Project()
	if err != nil {
		return DurableJournal{}, err
	}
	sourceSHA, err := sourceReleaseDigest(x.Registry.Home, *inst.ActiveRelease)
	if err != nil {
		return DurableJournal{}, err
	}
	j := DurableJournal{InstanceID: id, OperationID: op, EngineID: expectedDaemon, Project: project,
		SourceRelease: *inst.ActiveRelease, TargetRelease: target, Phase: Planned,
		ControllerImageID: controllerImageID, ControllerArtifact: true, TerminalImageID: terminalImageID, TerminalRuntimeDisabled: terminalDisabled, DinDImageID: dindImageID, DinDOriginalID: dindOriginalID, SourceManifestSHA256: sourceSHA, ReleaseManifestSHA256: manifestSHA, NativeEgressMount: egressMount, NativeImageMount: imageMount, NativeEgressGID: egressGID, NativeEgressHostDigest: hostDigest, NativeRuntimeImageID: nativeRuntimeImageID,
		DockerContainerIDs: ids, VolumeIDs: mounts, SupersededReleases: supersededReleases(x.takeover)}
	j.ReleaseImageProofs = captureReleaseImageProofs(ctx, x.Docker, j, snapshot)
	j.NativeV2Candidates = prepared
	if x.desiredConfiguration != nil {
		j.ConfigurationCutover, err = planConfigurationCutover(x.Registry, inst, *x.desiredConfiguration)
		if err != nil {
			return DurableJournal{}, err
		}
	}
	if err = x.planServiceRuntime(ctx, &j, snapshot, meta); err != nil {
		return DurableJournal{}, err
	}
	if err = verifyPreparedReleaseImages(ctx, x.Docker, j, meta.Architecture, nativeDisabled); err != nil {
		return DurableJournal{}, err
	}
	j.NativeV2Mounts, err = x.planNativeV2Mounts(ctx, inst, snapshot)
	if err != nil {
		return DurableJournal{}, err
	}
	j.NativeV2Reconcile = true
	j.NativeV2ProfileFence = true
	return j, nil
}

func (x LiveUpdate) Resume(ctx context.Context, id, operationID, expectedDaemon string, confirm bool) (UpdateResult, error) {
	if !confirm || expectedDaemon == "" {
		return UpdateResult{}, errors.New("RESUME_REQUIRES_DAEMON_AND_CONFIRMATION")
	}
	store := JournalStore{Registry: x.Registry, InstanceID: id}
	j, err := store.Read()
	if err != nil {
		return UpdateResult{}, err
	}
	if j.EngineID != expectedDaemon || (operationID != "" && j.OperationID != operationID) {
		return UpdateResult{}, errors.New("RECOVERY_TRANSACTION_IDENTITY_CHANGED")
	}
	x.resumeOperation, x.resumeDaemon = j.OperationID, j.EngineID
	return x.execute(ctx, store)
}
func (x LiveUpdate) execute(ctx context.Context, store JournalStore) (UpdateResult, error) {
	unlock, err := lockUpdateProcess(store)
	if err != nil {
		return UpdateResult{}, err
	}
	defer unlock()
	j, err := store.Read()
	if err != nil {
		return UpdateResult{}, err
	}
	result := func(j DurableJournal) UpdateResult {
		return UpdateResult{Schema: "nelvi.host-update-result/v1", Instance: j.InstanceID, OperationID: j.OperationID, From: j.SourceRelease, To: j.TargetRelease, Phase: j.Phase}
	}
	root, err := recoveryDeploymentRoot(x.Registry.Home, j)
	if err != nil {
		return result(j), err
	}
	x.Docker.WorkDir = root
	if x.resumeOperation != "" {
		if j.OperationID != x.resumeOperation || j.EngineID != x.resumeDaemon {
			return result(j), errors.New("RECOVERY_TRANSACTION_IDENTITY_CHANGED")
		}
		if _, e := x.pinnedSnapshot(ctx, j); e != nil {
			return result(j), e
		}
		meta, e := VerifyRelease(x.Registry.Home, j.TargetRelease)
		if e != nil {
			return result(j), e
		}
		if _, e = VerifyRelease(x.Registry.Home, j.SourceRelease); e != nil {
			return result(j), e
		}
		if e = verifyPreparedReleaseImages(ctx, x.Docker, j, meta.Architecture, j.nativeRuntimeDisabled()); e != nil {
			return result(j), e
		}
		if j.PendingStep != DinDOuterActivated {
			if e = VerifyDinDRelease(ctx, x.Registry, x.Docker, j.TargetRelease); e != nil {
				return result(j), e
			}
		}
	}
	if j.Phase == Committed {
		if err = x.finishCommit(ctx, store, j); err != nil {
			return result(j), err
		}
		r := result(j)
		if cleanupErr := x.retainCommitted(ctx, j); cleanupErr != nil {
			r.RetentionWarning = cleanupErr.Error()
		}
		return r, nil
	}
	if x.resumeOperation == "" && j.PendingStep != DinDOuterActivated {
		if e := VerifyDinDRelease(ctx, x.Registry, x.Docker, j.TargetRelease); e != nil {
			return result(j), e
		}
	}
	if j.NativeEgressMount {
		if e := verifyNativeEgressDigestAt(j, x.deploymentRoot(j)); e != nil {
			return result(j), e
		}
		snap, e := x.pinnedSnapshot(ctx, j)
		if e != nil {
			return result(j), e
		}
		allowed, e := nativeEgressConsumer(x.Docker, snap)
		if e != nil {
			return result(j), e
		}
		if e = CheckNativeEgressHost(ctx, x.Docker, x.deploymentRoot(j), j.TargetRelease, j.NativeEgressGID, append(x.hostConsumers, allowed)...); e != nil {
			return result(j), e
		}
	}
	driver := liveDriver{host: x, store: store}
	for i := 0; i <= len(succession); i++ {
		if err = ctx.Err(); err != nil {
			return result(j), fmt.Errorf("UPDATE_RECOVERY_REQUIRED: %w", err)
		}
		next, exists := nextJournalPhase(j)
		if !exists {
			return result(j), errors.New("UPDATE_JOURNAL_PHASE_REQUIRES_MANUAL_RECOVERY")
		}
		if j.PendingStep != "" {
			if err = driver.reconcilePending(ctx, j); err != nil {
				return result(j), fmt.Errorf("UPDATE_RECOVERY_REQUIRED: %w", err)
			}
		}
		j, err = AdvanceOne(ctx, store, j.OperationID, j.EngineID, next, driver)
		if err != nil {
			return result(j), err
		}
		if x.Progress != nil && j.Phase != Committed {
			x.Progress(j.InstanceID, j.Phase)
		}
		if j.Phase == Committed {
			if err = x.finishCommit(ctx, store, j); err != nil {
				return result(j), err
			}
			if x.Progress != nil {
				x.Progress(j.InstanceID, j.Phase)
			}
			r := result(j)
			if cleanupErr := x.retainCommitted(ctx, j); cleanupErr != nil {
				r.RetentionWarning = cleanupErr.Error()
			}
			return r, nil
		}
	}
	return result(j), errors.New("UPDATE_TRANSACTION_STEP_LIMIT_EXCEEDED")
}

// A container may be stopped or started only if the current observed snapshot
// still matches the original transaction's exact IDs, labels and mounts.
func (x LiveUpdate) setService(ctx context.Context, j DurableJournal, service string, running bool) error {
	return setDeploymentService(ctx, x.Docker, func(ctx context.Context) (engine.Snapshot, error) {
		return x.pinnedSnapshot(ctx, j)
	}, service, running)
}
func isInfrastructure(service string) bool {
	return service == "postgres" || service == "redis" || service == "object-store" || service == "object-store-init"
}
func serviceOrder(snapshot engine.Snapshot, started bool) []string {
	out := []string{}
	// When stopping, block browser/writer access before Core, then physical DB.
	// When starting, storage first, then Core; remaining apps follow Core restart.
	for _, c := range snapshot.Containers {
		if started == c.Running {
			out = append(out, c.Service)
		}
	}
	sort.SliceStable(out, func(i, k int) bool {
		rank := func(s string) int {
			switch s {
			case "nelvi-frontend":
				return 0
			case "nelvi-core":
				return 2
			case "postgres", "redis", "object-store":
				return 3
			default:
				return 1
			}
		}
		return rank(out[i]) < rank(out[k])
	})
	return out
}
func stopped(s engine.Snapshot) bool {
	for _, c := range s.Containers {
		if c.Running {
			return false
		}
	}
	return true
}
func service(s engine.Snapshot, name string) (engine.ContainerEvidence, error) {
	for _, c := range s.Containers {
		if c.Service == name {
			return c, nil
		}
	}
	return engine.ContainerEvidence{}, errors.New("MISSING_SERVICE_" + name)
}

// A journal lock excludes new Apply transactions. This advisory OS lock also
// excludes two concurrent Resume processes sharing the SAME journal.
func lockUpdateProcess(store JournalStore) (func(), error) {
	dir, err := store.lockDir()
	if err != nil {
		return nil, err
	}
	file := filepath.Join(dir, "operation.flock")
	if err = hostpath.NoSymlinkPath(dir); err != nil {
		return nil, err
	}
	fd, err := syscall.Open(file, syscall.O_CREAT|syscall.O_RDWR|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), file)
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
		f.Close()
		return nil, errors.New("UNSAFE_UPDATE_PROCESS_LOCK")
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("CONCURRENT_UPDATE_RESUME: %w", err)
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close() }, nil
}

type liveDriver struct {
	host  LiveUpdate
	store JournalStore
}

func (d liveDriver) inspectCore(ctx context.Context, j DurableJournal, version string) (deployment.Status, error) {
	snap, err := d.host.pinnedSnapshot(ctx, j)
	if err != nil {
		return deployment.Status{}, err
	}
	c, err := service(snap, "nelvi-core")
	if err != nil {
		return deployment.Status{}, err
	}
	if !c.Running {
		return deployment.Status{}, errors.New("CORE_STOPPED")
	}
	st, err := deployment.ReadContainerStatus(ctx, d.host.Docker, c.ID, version)
	if err != nil {
		return st, err
	}
	if st.CoreVersion != version || st.OperationID != j.OperationID || st.TargetRelease != j.TargetRelease {
		return st, errors.New("CORE_RUNTIME_OR_UPDATE_CHANGED")
	}
	return st, nil
}

// Recovery never replays ambiguous Core RPC authorization. Only idempotent
// filesystem, service or read-only readiness steps are reconciled, with the
// original journal, operation, Docker daemon and container identities pinned.
func (d liveDriver) reconcilePending(ctx context.Context, j DurableJournal) error {
	_, done, err := d.Inspect(ctx, j, j.PendingStep)
	if err != nil {
		return err
	}
	if done {
		return nil
	}
	switch j.PendingStep {
	case FilesActivated, ControllerActivated, CoreStarting,
		FrontendStarting, HandoverReady,
		CoreCompleted, Committed:
		return d.Perform(ctx, j, j.PendingStep)
	case AppStopped:
		// The stopped state is already observable without an extra operation.
		return d.Perform(ctx, j, AppStopped)
	case DinDOuterActivated:
		// Carrier recovery has already resolved the journal-owned names before
		// engine selection. Verify the replacement and complete the probe.
		if j.DinDImageID == "" {
			return errors.New("DIND_OUTER_RECOVERY_PROOF_MISSING")
		}
		snap, err := d.host.pinnedSnapshot(ctx, j)
		if err != nil {
			return err
		}
		if !stopped(snap) {
			return errors.New("DIND_CUTOVER_REQUIRES_STOPPED_INNER_CONTAINERS")
		}
		verified, err := d.host.inspectDinDOuter(ctx, j)
		if err != nil {
			return err
		}
		if !verified {
			return errors.New("DIND_OUTER_MIGRATION_UNVERIFIED")
		}
		probe, err := d.host.dinDProbeRecorded(j)
		if err != nil || probe {
			return err
		}
		if err := d.host.smokeDinDTerminal(ctx, j); err != nil {
			return err
		}
		return d.host.recordDinDProbe(j)
	default:
		return errors.New("PENDING_STEP_CANNOT_BE_SAFELY_REPLAYED")
	}
}

func (d liveDriver) Inspect(ctx context.Context, j DurableJournal, phase Phase) ([]byte, bool, error) {
	if j.PendingStep == FilesActivated && (j.ServiceRuntimeImageID != "" || (j.NativeV2Reconcile && (j.NativeV2Target == nil || (j.NativeV2ProfileFence && j.NativeV2Profiles == nil)))) {
		// Perform may have durably bound the target in the same journal.
		actual, err := d.store.Read()
		if err != nil {
			return nil, false, err
		}
		if actual.OperationID != j.OperationID || actual.EngineID != j.EngineID || actual.PendingStep != j.PendingStep || actual.Phase != j.Phase {
			return nil, false, errors.New("P11_JOURNAL_CHANGED")
		}
		j = actual
	}
	snap, err := d.host.pinnedSnapshot(ctx, j)
	if err != nil {
		return nil, false, err
	}
	switch phase {
	case BuiltVerified:
		if err = verifyNativeEgressDigestAt(j, d.host.deploymentRoot(j)); err != nil {
			return nil, false, err
		}
		meta, err := VerifyRelease(d.host.Registry.Home, j.TargetRelease)
		if err != nil {
			return nil, false, err
		}
		if err = verifyPreparedReleaseImages(ctx, d.host.Docker, j, meta.Architecture, j.nativeRuntimeDisabled()); err != nil {
			return nil, false, err
		}
		return evidence(j, "immutable source and target releases verified"), true, nil
	case AppStopped:
		if j.NativeV2Mounts != nil {
			ready, e := nativeV2WritersRunning(ctx, d.host.Docker, j.NativeV2Mounts.Staged, false)
			if e != nil || !ready {
				return nil, false, e
			}
		}
		if !stopped(snap) {
			return nil, false, nil
		}
		if closed, e := d.applicationWritersStopped(ctx, j, snap); e != nil || !closed {
			return nil, false, e
		}
		return evidence(j, "all application containers stopped"), true, nil
	case DinDOuterActivated:
		if !stopped(snap) {
			return nil, false, errors.New("DIND_CUTOVER_REQUIRES_STOPPED_INNER_CONTAINERS")
		}
		valid, e := d.host.inspectDinDOuter(ctx, j)
		if e != nil || !valid {
			return nil, false, e
		}
		probe, e := d.host.dinDProbeRecorded(j)
		if e != nil || !probe {
			return nil, false, e
		}
		if j.ReleaseManifestSHA256 != "" {
			if e := VerifyDinDRelease(ctx, d.host.Registry, d.host.Docker, j.TargetRelease); e != nil {
				return nil, false, e
			}
		}
		return evidence(j, "pinned DinD outer image, volumes, cgroup delegation and limited container probe verified"), true, nil
	case FilesActivated:
		if !stopped(snap) {
			return nil, false, errors.New("CUTOVER_REQUIRES_STOPPED_CONTAINERS")
		}
		if !migrationsBound(j) || !composeChangeApplied(j, snap) {
			return nil, false, nil
		}
		if j.NativeV2Reconcile && j.NativeV2Target == nil {
			return nil, false, nil
		}
		if j.NativeV2ProfileFence && j.PendingStep == FilesActivated {
			if j.NativeV2Profiles == nil {
				return nil, false, nil
			}
			proof, e := d.host.observeNativeV2Profiles(ctx, j, false)
			if e != nil || proof != *j.NativeV2Profiles {
				return nil, false, errors.Join(errors.New("NATIVE_PROFILE_FENCE_CHANGED"), e)
			}
		}
		if err = VerifyCutover(d.host.Registry, j); err != nil {
			return nil, false, nil
		}
		if err = verifyDinDRuntime(ctx, d.host.Docker, j); err != nil {
			return nil, false, nil
		}
		return evidence(j, "all local release pointers and target frontend location verified"), true, nil
	case ControllerActivated:
		if j.NativeRuntimeImageID != "" {
			imageID, e := inspectNativeRuntimeImage(ctx, d.host.Docker, j.TargetRelease)
			if e != nil || imageID != j.NativeRuntimeImageID {
				return nil, false, errors.New("NATIVE_RUNTIME_IMAGE_CHANGED_AT_CONTROLLER_ACTIVATION")
			}
		}
		if j.ControllerImageID == "" {
			return nil, false, errors.New("CONTROLLER_IMAGE_PROOF_REQUIRED")
		}
		controller, err := service(snap, "nelvi-service-controller")
		if err != nil {
			return nil, false, err
		}
		if controller.ImageID != j.ControllerImageID || controller.Image != ControllerRuntimeTag {
			if controller.ID == j.DockerContainerIDs["nelvi-service-controller"] {
				return nil, false, nil
			}
			return nil, false, errors.New("CONTROLLER_REPLACEMENT_IMAGE_CHANGED")
		}
		if !controller.Running {
			return nil, false, nil
		}
		_, meta, _, e := DeploymentRelease(d.host.Registry.Home, j.TargetRelease)
		if e != nil {
			return nil, false, e
		}
		if e = verifyControllerArtifact(ctx, d.host.Docker, controller, meta); e != nil {
			return nil, false, nil
		}
		if e := VerifyTerminalController(ctx, d.host.Docker, controller.ID, j.InstanceID, j.TargetRelease, j.TerminalRuntimeDisabled); e != nil {
			return nil, false, e
		}
		if j.nativeRuntimeDisabled() {
			if e := VerifyNativeControllerDisabled(ctx, d.host.Docker, controller.ID); e != nil {
				return nil, false, e
			}
		}
		if j.NativeV2Target != nil && j.NativeV2Target.Active {
			ready, e := nativeV2WritersRunning(ctx, d.host.Docker, j.NativeV2Target, true)
			if e != nil || !ready {
				return nil, false, e
			}
			if _, e = d.host.Docker.Run(ctx, "exec", controller.ID, "wget", "-q", "-O", "/dev/null", "http://127.0.0.1:8091/native-readyz"); e != nil {
				return nil, false, nil
			}
		}
		return evidence(j, "controller target image, original mounts, health and selected daemon verified"), true, nil
	case CoreStarting:
		core, err := service(snap, "nelvi-core")
		if err != nil {
			return nil, false, err
		}
		if !core.Running {
			return nil, false, nil
		}
		for _, name := range []string{"postgres", "redis", "object-store"} {
			c, e := service(snap, name)
			if e != nil || !c.Running {
				return nil, false, nil
			}
		}
		if j.ServiceRuntimeImageID != "" {
			for _, name := range []string{"nelvi-file-service", "nelvi-docker-read-proxy"} {
				c, e := service(snap, name)
				if e != nil || !c.Running {
					return nil, false, nil
				}
			}
		}
		return evidence(j, "infrastructure and Core container started"), true, nil
	case FrontendStarting:
		pending, err := pendingDeploymentService(snap)
		if err != nil || pending != "" {
			return nil, false, err
		}
		return evidence(j, "all original project containers restored to running state"), true, nil
	case HandoverReady:
		core, err := service(snap, "nelvi-core")
		if err != nil || !core.Running {
			return nil, false, err
		}
		// The Core may consume the marker before the host records the phase.
		// Its matching update status is the authoritative acknowledgement.
		if st, e := d.inspectCore(ctx, j, j.TargetRelease); e == nil && coreAcceptedUpdate(st) {
			return evidence(j, "target Core accepted update"), true, nil
		}
		signaled, err := coreUpdateSignaled(ctx, d.host.Docker, core.ID, j)
		if signaled && err == nil {
			return evidence(j, "target Core update marker persisted"), true, nil
		}
		if st, e := d.inspectCore(ctx, j, j.TargetRelease); e == nil && coreAcceptedUpdate(st) {
			return evidence(j, "target Core accepted update"), true, nil
		}
		return nil, false, err
	case CoreCompleted:
		st, err := d.inspectCore(ctx, j, j.TargetRelease)
		if err != nil {
			return nil, false, nil
		}
		if st.Phase != "completed" {
			return nil, false, nil
		}
		inst, e := d.host.Registry.Read(j.InstanceID)
		if e != nil {
			return nil, false, e
		}
		config := inst.Configuration
		if j.ConfigurationCutover != nil {
			config = &j.ConfigurationCutover.Target
		}
		if config != nil {
			if e = verifyAppliedConfiguration(ctx, d.host.Docker, snap, j.TargetRelease, *config, j.editionIntent(), true); e != nil {
				return nil, false, e
			}
			if e = VerifyPublishedWorkspace(ctx, *config); e != nil {
				return nil, false, e
			}
		}
		if e = verifyPinnedFileServiceConfig(ctx, d.host.Docker, j, snap); e != nil {
			return nil, false, e
		}
		return evidence(j, "target Core completed update and host configuration verified"), true, nil
	case Committed:
		var expected *instances.SystemConfiguration
		if j.ConfigurationCutover != nil {
			expected = &j.ConfigurationCutover.Target
		}
		committed, err := d.host.Registry.CommittedDeployment(j.InstanceID, j.TargetRelease, expected)
		if err != nil || !committed {
			return nil, false, err
		}
		return evidence(j, "instance registry committed target release and configuration"), true, nil
	}
	return nil, false, fmt.Errorf("UNSUPPORTED_UPDATE_PHASE: %s", phase)
}
func (d liveDriver) Perform(ctx context.Context, j DurableJournal, phase Phase) error {
	if err := verifyJournalDeployment(d.host.Registry.Home, j); err != nil {
		return err
	}
	snap, err := d.host.pinnedSnapshot(ctx, j)
	if err != nil {
		return err
	}
	if d.host.PhaseStarted != nil {
		d.host.PhaseStarted(j.InstanceID, phase)
	}
	switch phase {
	case BuiltVerified:
		return errors.New("BUILD_PROOF_MISSING") // Inspect supplies proof from an immutable staged release.
	case AppStopped:
		if plan := j.editionIntent(); plan != nil {
			core, err := service(snap, "nelvi-core")
			if err != nil {
				return err
			}
			if core.Running {
				inst, err := d.host.Registry.Read(j.InstanceID)
				if err != nil {
					return err
				}
				if err = j.verifyConfigurationSource(d.host.Registry, inst); err != nil {
					return err
				}
				if err = deployment.PrepareEdition(ctx, d.host.Docker, core.ID, j.SourceRelease, plan); err != nil {
					return err
				}
			}
		}
		if j.NativeV2Mounts != nil && j.NativeV2Mounts.Staged != nil && j.NativeV2Mounts.Staged.Active {
			controller, e := service(snap, "nelvi-service-controller")
			if e != nil {
				return e
			}
			if e = ActivateNativeV2Writers(ctx, d.host.Docker, *j.NativeV2Mounts.Staged, controller, false); e != nil {
				return e
			}
		}
		order := serviceOrder(snap, true)
		for _, name := range order {
			if err = d.host.setService(ctx, j, name, false); err != nil {
				return err
			}
		}
		return nil
	case DinDOuterActivated:
		if !stopped(snap) {
			return errors.New("DIND_CUTOVER_REQUIRES_STOPPED_INNER_CONTAINERS")
		}
		if err = d.host.migrateDinDOuter(ctx, j, snap); err != nil {
			return err
		}
		if err = d.host.smokeDinDTerminal(ctx, j); err != nil {
			return err
		}
		return d.host.recordDinDProbe(j)
	case FilesActivated:
		if !stopped(snap) {
			return errors.New("CUTOVER_REQUIRES_STOPPED_CONTAINERS")
		}
		if j.NativeV2ProfileFence && j.NativeV2Mounts.Staged != nil && j.NativeV2Target == nil && j.NativeV2Profiles == nil {
			ready, e := nativeV2WritersRunning(ctx, d.host.Docker, j.NativeV2Mounts.Staged, false)
			if e != nil {
				return e
			}
			if !ready {
				return errors.New("NATIVE_PROFILE_WRITERS_ACTIVE")
			}
			proof, err := d.host.observeNativeV2Profiles(ctx, j, true)
			if err != nil {
				return err
			}
			if j.NativeV2Profiles == nil {
				j, err = d.store.bindNativeV2Profiles(j, proof)
				if err != nil {
					return err
				}
			} else if proof != *j.NativeV2Profiles {
				return errors.New("NATIVE_PROFILE_FENCE_CHANGED")
			}
		}
		if j.NativeV2Reconcile && j.NativeV2Target == nil {
			controller, err := service(snap, "nelvi-service-controller")
			if err != nil {
				return err
			}
			target, complete, err := reconcileNativeV2Topology(ctx, d.host.Docker, j, controller, true)
			if err != nil {
				return err
			}
			if !complete {
				return errors.New("P11_TARGET_TOPOLOGY_INCOMPLETE")
			}
			j, err = d.store.bindNativeV2Target(j, target)
			if err != nil {
				return err
			}
			if _, err = d.host.pinnedSnapshot(ctx, j); err != nil {
				return err
			}
		}
		if j.NativeV2ProfileFence {
			proof, err := d.host.observeNativeV2Profiles(ctx, j, j.NativeV2Profiles == nil)
			if err != nil {
				return err
			}
			if j.NativeV2Profiles == nil {
				j, err = d.store.bindNativeV2Profiles(j, proof)
				if err != nil {
					return err
				}
			} else if proof != *j.NativeV2Profiles {
				return errors.New("NATIVE_PROFILE_FENCE_CHANGED")
			}
		}
		if err = j.activateConfigurationEnvironment(d.host.Registry); err != nil {
			return err
		}
		j, err = d.migrateServiceRuntime(ctx, j)
		if err != nil {
			return err
		}
		j, err = d.applyComposeChange(ctx, j)
		if err != nil {
			return err
		}
		if err = ActivateCutover(d.host.Registry, j); err != nil {
			return err
		}
		return syncDinDRuntime(ctx, d.host.Registry, d.host.Docker, j)
	case ControllerActivated:
		if err = d.host.activateController(ctx, j); err != nil {
			return err
		}
		if j.NativeV2Target != nil && j.NativeV2Target.Active {
			current, e := d.host.pinnedSnapshot(ctx, j)
			if e != nil {
				return e
			}
			controller, e := service(current, "nelvi-service-controller")
			if e != nil {
				return e
			}
			return WaitNativeV2Controller(ctx, d.host.Docker, controller.ID)
		}
		return nil
	case CoreStarting:
		if err = VerifyCutover(d.host.Registry, j); err != nil {
			return err
		}
		return startDeploymentCore(ctx, d.host.Docker, func(ctx context.Context) (engine.Snapshot, error) {
			return d.host.pinnedSnapshot(ctx, j)
		}, j.ServiceRuntimeImageID, false)
	case FrontendStarting:
		return ActivateDeploymentWorkspace(ctx, d.host.Docker, func(ctx context.Context) (engine.Snapshot, error) {
			return d.host.pinnedSnapshot(ctx, j)
		})
	case HandoverReady:
		if err := VerifyCutover(d.host.Registry, j); err != nil {
			return err
		}
		if err := VerifyDeploymentStarted(ctx, d.host.Docker, snap); err != nil {
			return err
		}
		if j.NativeEgressMount {
			if e := verifyNativeEgressDigestAt(j, d.host.deploymentRoot(j)); e != nil {
				return e
			}
			c, e := service(snap, "nelvi-service-controller")
			if e != nil {
				return e
			}
			if e = ReconcileNativeEgressHost(ctx, d.host.Docker, d.host.deploymentRoot(j), j.TargetRelease, j.NativeEgressGID, c.ID); e != nil {
				return e
			}
		}
		core, err := service(snap, "nelvi-core")
		if err != nil {
			return err
		}
		return signalCoreUpdate(ctx, d.host.Docker, core.ID, j)
	case CoreCompleted:
		// HandoverReady already published the marker. Stage two is owned by
		// the Core; the host only observes its completion from this point on.
		// A resumed update whose finalization failed earlier is handed over
		// again, so that a corrected cause lets it finish.
		if d.host.resumeOperation != "" {
			if st, e := d.inspectCore(ctx, j, j.TargetRelease); e == nil && st.Phase == "failed" {
				core, err := service(snap, "nelvi-core")
				if err != nil {
					return err
				}
				if err = retryCoreFinalization(ctx, d.host.Docker, core.ID, j); err != nil {
					return err
				}
			}
		}
		return waitForCoreFinalization(ctx, 30*time.Minute, func(watchCtx context.Context) (deployment.Status, error) {
			return d.inspectCore(watchCtx, j, j.TargetRelease)
		})
	case Committed:
		return d.host.commitInstance(j)
	}
	return fmt.Errorf("UNSUPPORTED_UPDATE_PHASE: %s", phase)
}

// A bounded observation is separate from Core's durable finalization. A
// pending timeout never completes, cancels or replaces the update journal.
func waitForCoreFinalization(ctx context.Context, timeout time.Duration, inspect func(context.Context) (deployment.Status, error)) error {
	watchCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	unavailableSince := time.Now()
	for {
		st, err := inspect(watchCtx)
		if err == nil {
			unavailableSince = time.Now()
			if st.Phase == "completed" {
				return nil
			}
			if st.Phase == "failed" {
				return fmt.Errorf("CORE_UPDATE_FINALIZATION_FAILED: %s", st.Error)
			}
			if st.Phase != "pending" {
				return errors.New("CORE_UPDATE_HANDOVER_NOT_CONFIRMED")
			}
		} else if time.Since(unavailableSince) >= 8*time.Minute {
			return errors.Join(errors.New("TARGET_CORE_STATUS_UNAVAILABLE"), err)
		}
		select {
		case <-watchCtx.Done():
			if ctx.Err() != nil {
				return errors.Join(ctx.Err(), err)
			}
			// The Core continues its work. Keep the durable intent pending
			// so Resume can observe completion without redoing the handover.
			return errors.Join(errors.New("CORE_UPDATE_FINALIZATION_PENDING"), err)
		case <-ticker.C:
		}
	}
}

func (x LiveUpdate) commitInstance(j DurableJournal) error {
	if err := VerifyCutover(x.Registry, j); err != nil {
		return err
	}
	if err := x.pinServiceLaunch(j); err != nil {
		return err
	}
	meta, err := VerifyRelease(x.Registry.Home, j.TargetRelease)
	if err != nil {
		return err
	}
	mode, err := ResolveBuildMode(meta.BuildMode)
	if err != nil {
		return err
	}
	var expected *instances.SystemConfiguration
	if j.ConfigurationCutover != nil {
		if err = j.verifyTargetConfiguration(x.Registry); err != nil {
			return err
		}
		expected = &j.ConfigurationCutover.Target
	}
	_, err = x.Registry.CommitDeployment(j.InstanceID, j.SourceRelease, j.TargetRelease, mode, expected)
	return err
}
func (x LiveUpdate) finishCommit(ctx context.Context, store JournalStore, j DurableJournal) error {
	if j.Phase != Committed {
		return errors.New("UPDATE_NOT_COMMITTED")
	}
	if err := verifyJournalDeployment(x.Registry.Home, j); err != nil {
		return err
	}
	if err := VerifyCutover(x.Registry, j); err != nil {
		return err
	}
	var expected *instances.SystemConfiguration
	if j.ConfigurationCutover != nil {
		expected = &j.ConfigurationCutover.Target
	}
	committed, err := x.Registry.CommittedDeployment(j.InstanceID, j.TargetRelease, expected)
	if err != nil || !committed {
		return errors.Join(errors.New("COMMITTED_REGISTRY_STATE_CHANGED"), err)
	}
	x.Docker.WorkDir = x.deploymentRoot(j)
	driver := liveDriver{host: x, store: store}
	for _, phase := range []Phase{CoreCompleted} {
		_, ok, e := driver.Inspect(ctx, j, phase)
		if e != nil || !ok {
			return errors.Join(errors.New("COMMITTED_RUNTIME_NOT_VERIFIED"), e)
		}
	}
	return store.archiveJournal("history", j.OperationID)
}

// The authenticated begin response must survive a crash before any writer is
// stopped. An interrupted write leaves only a disposable temporary file.
func publishExclusiveProof(path string, raw []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".quiescence-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	// Link is exclusive: never overwrite a previously authenticated proof.
	if err = os.Link(f.Name(), path); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}
