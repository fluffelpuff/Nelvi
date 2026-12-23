package update

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"nelvi.host/internal/engine"
)

const composeRuntimeService = "nelvi-compose"

func (j DurableJournal) validateComposeChange() error {
	p := j.ConfigurationCutover
	if !p.composeChanged() {
		if j.ComposeTargetID != "" {
			return errors.New("UNEXPECTED_COMPOSE_TARGET")
		}
		return nil
	}
	if j.ServiceRuntimeImageID == "" || (j.DockerContainerIDs[composeRuntimeService] != "") != p.Source.ComposeEnabled {
		return errors.New("COMPOSE_SOURCE_PROOF_INVALID")
	}
	if _, ok := j.ServiceRuntimeMigrations[composeRuntimeService]; ok {
		return errors.New("COMPOSE_CONFLICTING_MIGRATION")
	}
	if j.ComposeTargetID != "" && (!p.Target.ComposeEnabled || !fullServiceID.MatchString(j.ComposeTargetID)) {
		return errors.New("COMPOSE_TARGET_PROOF_INVALID")
	}
	if p.Target.ComposeEnabled && phaseAtLeast(j.Phase, FilesActivated) && j.ComposeTargetID == "" {
		return errors.New("COMPOSE_TARGET_UNBOUND")
	}
	return nil
}

// Only the explicitly selected component may change membership in the pinned
// inventory. Normalization preserves all original mount and identity evidence.
func normalizeComposeChange(j DurableJournal, s engine.Snapshot, ids, mounts map[string]string) error {
	p := j.ConfigurationCutover
	if !p.composeChanged() {
		return nil
	}
	c, err := service(s, composeRuntimeService)
	pending := j.PendingStep == FilesActivated && !phaseAtLeast(j.Phase, FilesActivated)
	applied := phaseAtLeast(j.Phase, FilesActivated)
	if p.Target.ComposeEnabled {
		if err != nil {
			if applied || j.ComposeTargetID != "" {
				return errors.New("COMPOSE_TARGET_MISSING")
			}
			return nil
		}
		if (!pending && !applied) || (j.ComposeTargetID == "" && c.Running) || (j.ComposeTargetID != "" && c.ID != j.ComposeTargetID) {
			return errors.New("COMPOSE_ADDITION_NOT_AUTHORIZED")
		}
		if e := verifyAddedCompose(j, c); e != nil {
			return e
		}
		delete(ids, composeRuntimeService)
		for k := range mounts {
			if strings.HasPrefix(k, composeRuntimeService+":") {
				delete(mounts, k)
			}
		}
		return nil
	}
	if err == nil {
		if applied || c.ID != j.DockerContainerIDs[composeRuntimeService] {
			return errors.New("COMPOSE_REMOVAL_NOT_AUTHORIZED")
		}
		return nil
	}
	if !pending && !applied {
		return errors.New("COMPOSE_SOURCE_MISSING")
	}
	ids[composeRuntimeService] = j.DockerContainerIDs[composeRuntimeService]
	for k, v := range j.VolumeIDs {
		if strings.HasPrefix(k, composeRuntimeService+":") {
			mounts[k] = v
		}
	}
	return nil
}

func verifyAddedCompose(j DurableJournal, c engine.ContainerEvidence) error {
	tag, id := j.runtimeImage(composeRuntimeService)
	if !fullServiceID.MatchString(c.ID) || c.Component != "compose" || c.Image != tag || c.ImageID != id {
		return errors.New("COMPOSE_TARGET_IMAGE_MISMATCH")
	}
	// The launcher has only its immutable release and runtime binds. Docker
	// may additionally report the explicitly configured /tmp tmpfs mount.
	_, actual := containerIdentity(engine.Snapshot{Containers: []engine.ContainerEvidence{c}})
	for k, v := range runtimeMounts(j, composeRuntimeService) {
		if actual[k] != v {
			return errors.New("COMPOSE_TARGET_MOUNT_MISMATCH")
		}
		delete(actual, k)
	}
	if v, ok := actual[composeRuntimeService+":/tmp"]; ok && strings.HasPrefix(v, "tmpfs|") {
		delete(actual, composeRuntimeService+":/tmp")
	}
	if len(actual) != 0 {
		return errors.New("COMPOSE_TARGET_UNEXPECTED_MOUNT")
	}
	return nil
}

func composeChangeApplied(j DurableJournal, s engine.Snapshot) bool {
	p := j.ConfigurationCutover
	if !p.composeChanged() {
		return true
	}
	c, err := service(s, composeRuntimeService)
	if !p.Target.ComposeEnabled {
		return err != nil
	}
	return err == nil && j.ComposeTargetID != "" && c.ID == j.ComposeTargetID
}

func (d liveDriver) applyComposeChange(ctx context.Context, j DurableJournal) (DurableJournal, error) {
	p := j.ConfigurationCutover
	if !p.composeChanged() {
		return j, nil
	}
	if j.PendingStep != FilesActivated {
		return j, errors.New("COMPOSE_CUTOVER_PHASE_INVALID")
	}
	snap, err := d.host.pinnedSnapshot(ctx, j)
	if err != nil {
		return j, err
	}
	if !stopped(snap) {
		return j, errors.New("COMPOSE_CUTOVER_REQUIRES_QUIESCENCE")
	}
	c, missing := service(snap, composeRuntimeService)
	if !p.Target.ComposeEnabled {
		if missing != nil {
			return j, nil
		}
		// Never remove a volume, network, or any other container.
		if c.ID != j.DockerContainerIDs[composeRuntimeService] || c.Running {
			return j, errors.New("COMPOSE_SOURCE_CHANGED")
		}
		if _, err = d.host.Docker.Run(ctx, "container", "rm", c.ID); err != nil {
			return j, err
		}
		snap, err = d.host.pinnedSnapshot(ctx, j)
		if err != nil {
			return j, err
		}
		if !composeChangeApplied(j, snap) {
			return j, errors.New("COMPOSE_REMOVAL_UNVERIFIED")
		}
		return j, nil
	}
	if missing != nil {
		tag, id := j.runtimeImage(composeRuntimeService)
		image, err := inspectRuntimeLauncher(ctx, d.host.Docker.Run, tag, true, j.RuntimeLauncher)
		if err != nil || image != id {
			return j, errors.New("COMPOSE_TARGET_IMAGE_MISMATCH")
		}
		if err = d.createRuntimeContainer(ctx, j, composeRuntimeService); err != nil {
			return j, err
		}
		snap, err = d.host.pinnedSnapshot(ctx, j)
		if err != nil {
			return j, err
		}
		c, err = service(snap, composeRuntimeService)
		if err != nil {
			return j, err
		}
	}
	if c.Running {
		return j, errors.New("COMPOSE_TARGET_ALREADY_RUNNING")
	}
	if err = verifyAddedCompose(j, c); err != nil {
		return j, err
	}
	if j.ComposeTargetID != "" {
		return j, nil
	}
	actual, err := d.store.Read()
	if err != nil {
		return j, err
	}
	if actual.Checksum != j.Checksum || actual.PendingStep != FilesActivated || actual.ComposeTargetID != "" {
		return j, errors.New("COMPOSE_BINDING_NOT_AUTHORIZED")
	}
	actual.ComposeTargetID = c.ID
	lock, err := d.store.lockDir()
	if err != nil {
		return j, err
	}
	if err = writeJournal(filepath.Join(lock, "journal.json"), actual, false); err != nil {
		return j, err
	}
	actual.Checksum, _ = actual.digest()
	return actual, nil
}
