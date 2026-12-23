package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/services"
	"path/filepath"
	"reflect"
	"strings"
)

// The existing FilesActivated intent is the only authority for replacing
// never-started v2 candidates. No active runtime or user data is removed.
func sameNativeV2Topology(a, b *NativeV2Topology) bool {
	return a != nil && b != nil && reflect.DeepEqual(a, b)
}

func (j DurableJournal) nativeRuntimeDisabled() bool {
	if j.ConfigurationCutover != nil {
		return j.ConfigurationCutover.Target.NativeRuntimeDisabled
	}
	return j.NativeV2Mounts != nil && j.NativeV2Mounts.Staged != nil && j.NativeV2Mounts.Staged.Disabled
}

func (j DurableJournal) validateNativeV2Reconciliation() error {
	if err := j.validateNativeV2Profiles(); err != nil {
		return err
	}
	if j.ConfigurationCutover != nil {
		oldDisabled := j.NativeV2Mounts != nil && j.NativeV2Mounts.Staged != nil && j.NativeV2Mounts.Staged.Disabled
		if oldDisabled != j.ConfigurationCutover.Source.NativeRuntimeDisabled || (!j.NativeV2Reconcile && oldDisabled != j.nativeRuntimeDisabled()) {
			return errors.New("NATIVE_CONFIGURATION_SOURCE_OR_RECONCILIATION_MISMATCH")
		}
	}
	if !j.NativeV2Reconcile {
		if j.NativeV2Target != nil {
			return errors.New("P11_UNPLANNED_TARGET_TOPOLOGY")
		}
		return nil
	}
	if j.NativeV2Mounts == nil || j.NativeV2Candidates == nil {
		return errors.New("P11_RECONCILIATION_PLAN_MISSING")
	}
	if j.NativeV2Candidates.validateSelection(j.InstanceID, j.EngineID, j.TargetRelease, j.NativeV2Candidates.Architecture, j.nativeRuntimeDisabled()) != nil {
		return errors.New("P11_RECONCILIATION_CANDIDATES_INVALID")
	}
	phase := j.Phase
	after := false
	switch phase {
	case FilesActivated, ControllerActivated, CoreStarting, FrontendStarting, HandoverReady, CoreCompleted, Committed:
		after = true
	}
	if j.NativeV2Target == nil {
		if after {
			return errors.New("P11_TARGET_TOPOLOGY_MISSING")
		}
		return nil
	}
	if !after && j.PendingStep != FilesActivated {
		return errors.New("P11_TARGET_TOPOLOGY_OUTSIDE_INTENT")
	}
	t := j.NativeV2Target
	plan := *j.NativeV2Mounts
	plan.Staged = t
	if t.Disabled != j.nativeRuntimeDisabled() || (!t.Disabled && (!t.Active || !t.GatewayReader)) || plan.validate(j.InstanceID, j.EngineID) != nil || !reflect.DeepEqual(t.Candidates, *j.NativeV2Candidates) {
		return errors.New("P11_TARGET_TOPOLOGY_INVALID")
	}
	if old := j.NativeV2Mounts.Staged; old != nil && !old.Disabled && !t.Disabled && ((old.RuntimeContainer == t.RuntimeContainer && !reusableNativeV2Writer(old, *t, 0)) || (old.GatewayContainer == t.GatewayContainer && !reusableNativeV2Writer(old, *t, 1))) {
		return errors.New("P11_TARGET_REUSES_OLD_WRITER")
	}
	return nil
}

// Release-backed system writers may keep their identity across releases.
func reusableNativeV2Writer(old *NativeV2Topology, target NativeV2Topology, index int) bool {
	if (index != 0 && index != 1) || old == nil || !old.Active || old.Disabled || !target.Active || target.Disabled || len(old.Candidates.Images) != 2 || len(target.Candidates.Images) != 2 {
		return false
	}
	a, b := old.Candidates.Images[index], target.Candidates.Images[index]
	return a.ArtifactSHA256 != "" && b.ArtifactSHA256 != "" && a.ImageID == b.ImageID && a.SourceSHA256 == b.SourceSHA256 && a.Tag == b.Tag
}

// Bind the independently verified target in the checksummed upgrade journal
// before any release metadata changes. Recovery never guesses a target ID.
func (s JournalStore) bindNativeV2Target(expected DurableJournal, target NativeV2Topology) (DurableJournal, error) {
	j, err := s.Read()
	if err != nil {
		return j, err
	}
	if j.OperationID != expected.OperationID || j.EngineID != expected.EngineID || j.Checksum != expected.Checksum || j.PendingStep != FilesActivated || !j.NativeV2Reconcile || j.NativeV2Target != nil {
		return j, errors.New("P11_TARGET_BINDING_NOT_AUTHORIZED")
	}
	if j.NativeV2ProfileFence && j.NativeV2Mounts.Staged != nil && j.NativeV2Profiles == nil {
		return j, errors.New("NATIVE_PROFILE_FENCE_REQUIRED_BEFORE_REPLACEMENT")
	}
	j.NativeV2Target = &target
	if err = j.validateNativeV2Reconciliation(); err != nil {
		return j, err
	}
	lock, err := s.lockDir()
	if err != nil {
		return j, err
	}
	if err = writeJournal(filepath.Join(lock, "journal.json"), j, false); err != nil {
		return j, err
	}
	j.Checksum, _ = j.digest()
	return j, nil
}

// Name and component-label inventories must identify the same single writer.
// This also rejects renamed old writers and duplicate/foreign containers.
func findNativeV2Writer(run func(...string) (string, error), component, name string) (string, error) {
	a, e := run("ps", "-a", "--no-trunc", "--filter", "label=org.nelvi.component="+component, "--format", "{{.ID}}")
	if e != nil {
		return "", e
	}
	b, e := run("ps", "-a", "--no-trunc", "--filter", "name=^/"+name+"$", "--format", "{{.ID}}")
	if e != nil {
		return "", e
	}
	if a != b || (a != "" && !nativeV2FullID.MatchString(a)) {
		return "", errors.New("P11_CONTAINER_OWNERSHIP_CONFLICT")
	}
	return a, nil
}

func nativeV2ImageEnv(run func(...string) (string, error), p NativeV2Candidates, image NativeV2Candidate) ([]string, error) {
	raw, e := run("image", "inspect", image.ImageID)
	if e != nil {
		return nil, e
	}
	actual, e := parseNativeV2Candidate(raw, p.Release, p.Architecture, image)
	if e != nil || actual != image.ImageID {
		return nil, errors.New("P11_IMAGE_PROOF_CHANGED")
	}
	var rows []struct{ Config struct{ Env []string } }
	if json.Unmarshal([]byte(raw), &rows) != nil || len(rows) != 1 {
		return nil, errors.New("P11_IMAGE_ENV_INVALID")
	}
	return rows[0].Config.Env, nil
}

func verifyNativeV2Writer(run func(...string) (string, error), p NativeV2Candidates, t NativeV2Topology, index int, id string, quiescent ...bool) error {
	image := p.Images[index]
	env, e := nativeV2ImageEnv(run, p, image)
	if e != nil {
		return e
	}
	raw, e := run("inspect", id)
	if e != nil {
		return e
	}
	if len(quiescent) > 0 && quiescent[0] {
		var rows []engine.Container
		if json.Unmarshal([]byte(raw), &rows) != nil || len(rows) != 1 || rows[0].State.Running {
			return errors.New("P11_WRITER_NOT_QUIESCED")
		}
	}
	var got string
	if index == 0 {
		var gateway []string
		if t.GatewayReader {
			gateway = []string{t.GatewayVolume}
		}
		verify := services.VerifyNativeRuntimeCandidate
		if t.Active {
			verify = services.VerifyNativeRuntimeWriter
		}
		if image.ArtifactSHA256 != "" {
			got, e = services.VerifyNativeRuntimeArtifact(raw, p.Instance, t.RuntimeVolume, t.RuntimeVolume, image.SourceSHA256, image.ImageID, t.ControlVolume, env, t.Active, gateway...)
		} else {
			got, e = verify(raw, p.Instance, t.RuntimeVolume, t.RuntimeVolume, image.SourceSHA256, image.ImageID, t.ControlVolume, env, gateway...)
		}
	} else {
		got, e = verifyNativeV2GatewayPolicy(raw, p.Instance, t.GatewayVolume, t.GatewayVolume, image.ImageID, env, false, t.Active, image.ArtifactSHA256 != "")
	}
	if e != nil {
		return fmt.Errorf("P11_STAGED_WRITER_CHANGED (%s, release=%s): %w", image.Component, p.Release, e)
	}
	if got != id {
		return fmt.Errorf("P11_STAGED_WRITER_ID_CHANGED (%s)", image.Component)
	}
	return nil
}

// This is an idempotent physical reconciliation of the existing stopped
// topology, not a second updater or a live cutover. The pinned original writer
// may be removed (without -v or -f) only inside the durable FilesActivated
// intent. A crash between remove/create is recovered from actual inventory.
func reconcileNativeV2Topology(ctx context.Context, cli engine.Client, j DurableJournal, controller engine.ContainerEvidence, mutate bool) (NativeV2Topology, bool, error) {
	var zero NativeV2Topology
	if !j.NativeV2Reconcile || j.NativeV2Target != nil || j.PendingStep != FilesActivated || !operationRe.MatchString(j.OperationID) || j.validateNativeV2Reconciliation() != nil || cli.InnerContainer != "nelvi-dind-"+j.InstanceID || controller.Running {
		return zero, false, errors.New("P11_RECONCILIATION_NOT_AUTHORIZED")
	}
	outer, e := getDinDOuter(ctx, cli, cli.InnerContainer)
	if e != nil || !outer.State.Running || verifyDinDOuterIdentity(outer, j.InstanceID) != nil {
		return zero, false, errors.New("P11_OUTER_IDENTITY_INVALID")
	}
	check := func() error {
		if e := ctx.Err(); e != nil {
			return e
		}
		current, e := getDinDOuter(ctx, cli, cli.InnerContainer)
		if e != nil || current.ID != outer.ID || !current.State.Running || verifyDinDOuterIdentity(current, j.InstanceID) != nil {
			return errors.New("P11_OUTER_IDENTITY_CHANGED")
		}
		d, e := cli.Daemon(ctx)
		if e != nil || d != j.EngineID {
			return errors.New("P11_DAEMON_CHANGED")
		}
		return nil
	}
	run := func(args ...string) (string, error) {
		if e := check(); e != nil {
			return "", e
		}
		return cli.Run(ctx, args...)
	}
	root, e := run("info", "--format", "{{.DockerRootDir}}")
	if e != nil || root != "/var/lib/docker" {
		return zero, false, errors.New("P11_ENGINE_STORAGE_ROOT_INVALID")
	}
	p := *j.NativeV2Candidates
	if e = verifyNativeV2CandidateImages(ctx, func(_ context.Context, args ...string) (string, error) { return run(args...) }, p, j.InstanceID, j.EngineID, j.TargetRelease, p.Architecture, j.nativeRuntimeDisabled()); e != nil {
		return zero, false, e
	}
	directory := func(dir string, fresh, empty bool) error {
		return nativeV2VolumeDirectory(ctx, cli, check, dir, fresh, empty, false)
	}
	target, complete, e := reconcileNativeV2Writers(run, directory, j, controller, mutate)
	if e != nil {
		return zero, false, e
	}
	if e = check(); e != nil {
		return zero, false, e
	}
	return target, complete, nil
}

func reconcileNativeV2Writers(run func(...string) (string, error), directory func(string, bool, bool) error, j DurableJournal, controller engine.ContainerEvidence, mutate bool) (NativeV2Topology, bool, error) {
	var zero NativeV2Topology
	if j.NativeV2Mounts == nil || j.NativeV2Candidates == nil || j.validateNativeV2Reconciliation() != nil {
		return zero, false, errors.New("P11_RECONCILIATION_PLAN_MISSING")
	}
	plan := *j.NativeV2Mounts
	p := *j.NativeV2Candidates
	target := NativeV2Topology{Candidates: p, RuntimeVolume: "nelvi-native-runtime-v2-" + j.InstanceID, ControlVolume: plan.ControlVolume, GatewayVolume: plan.GatewayVolume, GatewayReader: true, Active: true}
	if j.nativeRuntimeDisabled() {
		target.Disabled = true
		target.Active = false
		target.GatewayReader = false
	}
	names := []string{target.RuntimeVolume, target.GatewayVolume}
	old := []string{"", ""}
	if plan.Staged != nil {
		old[0] = plan.Staged.RuntimeContainer
		old[1] = plan.Staged.GatewayContainer
	}
	// Verify both writer states and all volume consumers before each mutation.
	inspect := func() (ids [2]string, isTarget [2]bool, missingRuntime bool, err error) {
		for i, name := range names {
			component := [2]string{"native-runtime-system", "native-gateway-system"}[i]
			ids[i], err = findNativeV2Writer(run, component, name)
			if err != nil {
				return
			}
			if ids[i] == "" {
				continue
			}
			if ids[i] == old[i] && old[i] != "" {
				err = verifyNativeV2Writer(run, plan.Staged.Candidates, *plan.Staged, i, ids[i], true)
				if err == nil && reusableNativeV2Writer(plan.Staged, target, i) {
					err = verifyNativeV2Writer(run, p, target, i, ids[i], true)
					isTarget[i] = err == nil
				}
			} else {
				if target.Disabled {
					err = errors.New("P11_DISABLED_UNPLANNED_WRITER")
					return
				}
				err = verifyNativeV2Writer(run, p, target, i, ids[i], true)
				isTarget[i] = err == nil
			}
			if err != nil {
				return
			}
		}
		list, e := run("volume", "ls", "--filter", "name="+target.RuntimeVolume, "--format", "{{.Name}}")
		if e != nil {
			err = e
			return
		}
		found := false
		for _, v := range strings.Fields(list) {
			if v == target.RuntimeVolume {
				found = true
			}
		}
		if !found {
			if plan.Staged != nil || ids[0] != "" {
				err = errors.New("P11_CANDIDATE_VOLUME_MISSING")
				return
			}
			missingRuntime = true
		} else {
			users := []string{}
			if ids[0] != "" {
				users = append(users, ids[0])
			}
			err = ensureNativeV2Volume(run, directory, j.InstanceID, target.RuntimeVolume, "native-runtime-system", users, plan.Staged == nil, false)
			if err != nil {
				return
			}
		}
		for i, m := range plan.specs() {
			users, e := m.controllerUsers(controller)
			if e != nil {
				err = e
				return
			}
			if ids[i] != "" {
				users = append(users, ids[i])
			}
			if i == 1 && ids[0] != "" && (isTarget[0] || (plan.Staged != nil && plan.Staged.GatewayReader)) {
				users = append(users, ids[0])
			}
			err = ensureNativeV2Volume(run, directory, j.InstanceID, m.name, m.component, users, plan.Staged == nil || (!plan.Staged.Active && !plan.Staged.Disabled), false)
			if err != nil {
				return
			}
		}
		return
	}
	ids, ready, missing, e := inspect()
	if e != nil {
		return zero, false, e
	}
	if mutate && missing {
		if e = ensureNativeV2Volume(run, directory, j.InstanceID, target.RuntimeVolume, "native-runtime-system", nil, true, true); e != nil {
			return zero, false, e
		}
	}
	if mutate {
		for i := range names {
			ids, ready, missing, e = inspect()
			if e != nil {
				return zero, false, e
			}
			if missing {
				return zero, false, errors.New("P11_RUNTIME_VOLUME_MISSING")
			}
			if ready[i] {
				continue
			}
			if ids[i] != "" {
				if ids[i] != old[i] {
					return zero, false, errors.New("P11_UNPLANNED_WRITER")
				}
				if _, e = run("container", "rm", ids[i]); e != nil {
					return zero, false, e
				}
				ids, ready, missing, e = inspect()
				if e != nil {
					return zero, false, e
				}
				if ids[i] != "" || missing {
					return zero, false, errors.New("P11_OLD_WRITER_REMOVAL_UNVERIFIED")
				}
			}
			if target.Disabled {
				continue
			}
			created, e := run(nativeV2WriterCreateArgs(target, i)...)
			if e != nil {
				return zero, false, e
			}
			ids, ready, missing, e = inspect()
			if e != nil {
				return zero, false, e
			}
			if !ready[i] || ids[i] != created || missing {
				return zero, false, errors.New("P11_TARGET_WRITER_UNVERIFIED")
			}
		}
	}
	ids, ready, missing, e = inspect()
	if e != nil {
		return zero, false, e
	}
	if target.Disabled {
		if missing || ids[0] != "" || ids[1] != "" {
			return zero, false, nil
		}
		return target, true, nil
	}
	if missing || !ready[0] || !ready[1] {
		return zero, false, nil
	}
	target.RuntimeContainer = ids[0]
	target.GatewayContainer = ids[1]
	target.Staged = true
	target.Active = true
	return target, true, nil
}
