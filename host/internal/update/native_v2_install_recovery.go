package update

import (
	"context"
	"errors"
	"fmt"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/instances"
	"strings"
)

const nativeInstallOperationLabel = "org.nelvi.install-operation"
const nativeInstallReplacesLabel = "org.nelvi.install-replaces"

// RecoverInstallNativeWriters is restricted to an uncommitted first install.
// A missing pinned writer may be recreated from its exact image, but an
// unrelated container or missing persistent volume must never be adopted.
// The launch record owns the replacement intent, written before Docker create.
// New writers remain stopped until the caller atomically binds their IDs.
func RecoverInstallNativeWriters(ctx context.Context, reg instances.Registry, cli engine.Client, inst instances.Instance, t NativeV2Topology, controller engine.ContainerEvidence, operation string, intents map[string]string, persist func(map[string]string) error) (NativeV2Topology, bool, error) {
	bad := errors.New("INSTALL_NATIVE_WRITER_RECOVERY_INVALID")
	if inst.Status != "prepared" || inst.ActiveRelease != nil || inst.Configuration == nil || inst.Configuration.NativeRuntimeDisabled || t.Disabled || !t.Active || !t.GatewayReader || !nativeV2InstallOperation.MatchString(operation) || cli.InnerContainer != "nelvi-dind-"+inst.ID || nativeV2PlanFor(t).validate(inst.ID, t.Candidates.DaemonID) != nil || t.Candidates.Release != inst.SelectedRelease || persist == nil {
		return t, false, bad
	}
	p := t.Candidates
	old := [2]string{t.RuntimeContainer, t.GatewayContainer}
	names := [2]string{t.RuntimeVolume, t.GatewayVolume}
	for component, id := range intents {
		if (component != p.Images[0].Component || id != old[0]) && (component != p.Images[1].Component || id != old[1]) {
			return t, false, bad
		}
	}
	outer, err := getDinDOuter(ctx, cli, cli.InnerContainer)
	if err != nil || !outer.State.Running || verifyDinDOuterIdentity(outer, inst.ID) != nil {
		return t, false, bad
	}
	check := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		fresh, err := reg.Read(inst.ID)
		if err != nil || fresh.Status != "prepared" || fresh.ActiveRelease != nil || fresh.SelectedRelease != inst.SelectedRelease || fresh.DockerProject != inst.DockerProject {
			return errors.New("INSTALL_NATIVE_WRITER_RECOVERY_AUTHORITY_CHANGED")
		}
		current, err := getDinDOuter(ctx, cli, cli.InnerContainer)
		if err != nil || current.ID != outer.ID || !current.State.Running || verifyDinDOuterIdentity(current, inst.ID) != nil {
			return errors.New("INSTALL_NATIVE_WRITER_RECOVERY_CARRIER_CHANGED")
		}
		daemon, err := cli.Daemon(ctx)
		if err != nil || daemon != p.DaemonID {
			return errors.New("INSTALL_NATIVE_WRITER_RECOVERY_DAEMON_CHANGED")
		}
		return nil
	}
	run := func(args ...string) (string, error) {
		if err := check(); err != nil {
			return "", err
		}
		return cli.Run(ctx, args...)
	}
	// The usual resume path already verifies the intact writers and all
	// volumes in ActivateNativeV2Writers. Do not repeat that entire audit.
	if len(intents) == 0 {
		var present [2]string
		for i, name := range names {
			present[i], err = findNativeV2Writer(run, p.Images[i].Component, name)
			if err != nil {
				return t, false, err
			}
		}
		if present == old {
			return t, false, nil
		}
	}
	root, err := run("info", "--format", "{{.DockerRootDir}}")
	if err != nil || root != "/var/lib/docker" {
		return t, false, bad
	}
	if err = verifyNativeV2CandidateImages(ctx, func(_ context.Context, args ...string) (string, error) { return run(args...) }, p, inst.ID, p.DaemonID, inst.SelectedRelease, p.Architecture); err != nil {
		return t, false, err
	}
	// Verify the complete inventory, including old IDs that may have been
	// renamed, and all persistent/transport volume consumers. Do not initialize
	// or empty storage: this phase may already have run the manager.
	inventory := func() (ids [2]string, err error) {
		for i, name := range names {
			component := p.Images[i].Component
			ids[i], err = findNativeV2Writer(run, component, name)
			if err != nil {
				return
			}
			if ids[i] == old[i] {
				if intents[component] != "" {
					err = bad
					return
				}
				err = verifyNativeV2Writer(run, p, t, i, ids[i])
				if err != nil {
					return
				}
				continue
			}
			var existing string
			existing, err = run("ps", "-aq", "--no-trunc", "--filter", "id="+old[i], "--format", "{{.ID}}")
			if err != nil {
				return
			}
			if existing != "" {
				err = errors.New("INSTALL_NATIVE_ORIGINAL_WRITER_STILL_PRESENT")
				return
			}
			if ids[i] == "" {
				continue
			}
			if intents[component] != old[i] {
				err = errors.New("INSTALL_NATIVE_UNPLANNED_WRITER")
				return
			}
			var row engine.Container
			row, err = cli.Inspect(ctx, ids[i])
			if err != nil {
				return
			}
			if row.ID != ids[i] || row.Config.Labels[nativeInstallOperationLabel] != operation || row.Config.Labels[nativeInstallReplacesLabel] != old[i] {
				err = errors.New("INSTALL_NATIVE_REPLACEMENT_ORIGIN_CHANGED")
				return
			}
			staged := t
			staged.Active = false
			err = verifyNativeV2Writer(run, p, staged, i, ids[i])
			if err != nil {
				return
			}
		}
		directory := func(dir string, fresh, empty bool) error {
			return nativeV2VolumeDirectory(ctx, cli, check, dir, fresh, empty, false)
		}
		observed := t
		observed.RuntimeContainer, observed.GatewayContainer = ids[0], ids[1]
		err = verifyNativeV2VolumeConsumers(run, directory, inst.ID, nativeV2PlanFor(observed), controller, false)
		return
	}
	ids, err := inventory()
	if err != nil {
		return t, false, err
	}
	if ids == old {
		return t, false, nil
	}
	if intents == nil {
		intents = map[string]string{}
	}
	for i := range names {
		if ids[i] != "" {
			continue
		}
		component := p.Images[i].Component
		if intents[component] == "" {
			intents[component] = old[i]
			if err = persist(intents); err != nil {
				return t, false, err
			}
		}
		ids, err = inventory()
		if err != nil {
			return t, false, err
		}
		if ids[i] != "" {
			continue
		}
		args := nativeV2WriterCreateArgs(t, i)
		// Append the recovery provenance before the immutable image argument.
		args = append(args[:len(args)-1], "--label", nativeInstallOperationLabel+"="+operation, "--label", nativeInstallReplacesLabel+"="+old[i], p.Images[i].ImageID)
		created, err := run(args...)
		if err != nil {
			return t, false, err
		}
		ids, err = inventory()
		if err != nil {
			return t, false, err
		}
		if !nativeV2FullID.MatchString(created) || strings.TrimSpace(created) != ids[i] {
			return t, false, fmt.Errorf("INSTALL_NATIVE_REPLACEMENT_UNVERIFIED: %s", component)
		}
	}
	if ids[0] == "" || ids[1] == "" {
		return t, false, bad
	}
	t.RuntimeContainer, t.GatewayContainer = ids[0], ids[1]
	if err = verifyNativeV2ControllerVolumes(ctx, cli, inst.ID, p.DaemonID, nativeV2PlanFor(t), controller, false); err != nil {
		return t, false, err
	}
	return t, true, check()
}
