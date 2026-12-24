package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"nelvi.host/internal/engine"
	"nelvi.host/internal/instances"
	"nelvi.host/internal/update"
)

const installProjectReplacesLabel = "org.nelvi.install-project-replaces"

// Keep the volume's creation identity, not merely its reusable Docker name.
type installProjectVolume struct {
	Name, Driver, Scope, Mountpoint, CreatedAt string
	Labels, Options                            map[string]string
}

func inspectInstallProjectVolume(ctx context.Context, cli engine.Client, mount engine.Mount) (installProjectVolume, error) {
	var v installProjectVolume
	raw, err := cli.Run(ctx, "volume", "inspect", mount.Name)
	if err != nil {
		return v, err
	}
	var rows []installProjectVolume
	if json.Unmarshal([]byte(raw), &rows) != nil || len(rows) != 1 {
		return v, errors.New("INSTALL_PROJECT_VOLUME_PROOF_INVALID")
	}
	v = rows[0]
	if v.Name != mount.Name || v.Driver != "local" || v.Scope != "local" || v.Mountpoint != mount.Source || v.CreatedAt == "" || len(v.Options) != 0 {
		return v, errors.New("INSTALL_PROJECT_VOLUME_IDENTITY_CHANGED")
	}
	return v, nil
}

func captureInstallProjectVolumes(ctx context.Context, cli engine.Client, snap engine.Snapshot) (map[string]installProjectVolume, error) {
	volumes := map[string]installProjectVolume{}
	for _, c := range snap.Containers {
		for _, m := range c.Mounts {
			if m.Type != "volume" {
				continue
			}
			if v, ok := volumes[m.Name]; ok {
				if v.Mountpoint != m.Source {
					return nil, errors.New("INSTALL_PROJECT_VOLUME_IDENTITY_CHANGED")
				}
				continue
			}
			v, err := inspectInstallProjectVolume(ctx, cli, m)
			if err != nil {
				return nil, err
			}
			volumes[m.Name] = v
		}
	}
	return volumes, nil
}

func sameInstallProjectVolume(a, b installProjectVolume) bool {
	return a.Name == b.Name && a.Driver == b.Driver && a.Scope == b.Scope && a.Mountpoint == b.Mountpoint && a.CreatedAt == b.CreatedAt && maps.Equal(a.Labels, b.Labels) && maps.Equal(a.Options, b.Options)
}

// Initial creation uses the same deployment overlay and a durable operation
// label on each selected service. No writer has run at this boundary.
func installInitialProjectOverlay(overlay string, services, volumes []string, operation string) (string, error) {
	if !installOperationPattern.MatchString(operation) || len(services) == 0 {
		return "", errors.New("INSTALL_PROJECT_OPERATION_INVALID")
	}
	seen := map[string]bool{}
	for _, svc := range services {
		if seen[svc] || !recoverableInstallService(svc) {
			return "", errors.New("INSTALL_PROJECT_SERVICE_INVALID")
		}
		seen[svc] = true
		labels := fmt.Sprintf("    labels:\n      %s: %q\n", installOperationLabel, operation)
		if svc == "nelvi-service-controller" {
			const head = "services:\n  nelvi-service-controller:\n"
			if !strings.HasPrefix(overlay, head) {
				return "", errors.New("INSTALL_PROJECT_OVERLAY_INVALID")
			}
			overlay = head + labels + strings.TrimPrefix(overlay, head)
		} else {
			at := strings.Index(overlay, "\nvolumes:\n")
			if at < 0 {
				return "", errors.New("INSTALL_PROJECT_OVERLAY_INVALID")
			}
			overlay = overlay[:at] + "\n  " + svc + ":\n" + labels + overlay[at:]
		}
	}
	for _, key := range volumes {
		// These keys were obtained from the verified non-external Compose
		// volume declarations. Do not label or redefine private external mounts.
		overlay += fmt.Sprintf("  %q:\n    labels:\n      %s: %q\n", key, installOperationLabel, operation)
	}
	return overlay, nil
}

func verifyInstallProjectVolumes(ctx context.Context, cli engine.Client, original engine.Snapshot, expected map[string]installProjectVolume) error {
	actual, err := captureInstallProjectVolumes(ctx, cli, original)
	if err != nil {
		return err
	}
	if len(actual) == 0 || len(actual) != len(expected) {
		return errors.New("INSTALL_PROJECT_VOLUME_PROOF_MISSING")
	}
	for name, v := range actual {
		if old, ok := expected[name]; !ok || !sameInstallProjectVolume(v, old) {
			return errors.New("INSTALL_PROJECT_VOLUME_IDENTITY_CHANGED")
		}
	}
	return nil
}

// Start the pinned graph through the same actuator and dependency gates as
// updates. Only this entry point has first-install initializer authority.
func startPinnedInstallProject(ctx context.Context, reg instances.Registry, cli engine.Client, inst instances.Instance, r dindRunner, proof installPreparation, snapshot engine.Snapshot, token string) (engine.Snapshot, error) {
	var zero engine.Snapshot
	if err := verifyNativeInstallProject(proof, snapshot, inst, false); err != nil {
		return zero, err
	}
	if err := verifyInstallProjectVolumes(ctx, cli, *proof.NativeProject, proof.ProjectVolumes); err != nil {
		return zero, err
	}
	selected, err := r.compose(ctx, inst.ID, inst.SelectedRelease, token, inst.Configuration.ComposeEnabled, "config", "--services")
	if err != nil {
		return zero, err
	}
	if err = verifyInstallSelectedServices(snapshot, selected); err != nil {
		return zero, err
	}
	observe := func(ctx context.Context) (engine.Snapshot, error) {
		current, err := cli.SnapshotProject(ctx, reg.Home, inst)
		if err != nil {
			return zero, err
		}
		if err = verifyNativeInstallProject(proof, current, inst, false); err != nil {
			return zero, err
		}
		return current, nil
	}
	meta, err := update.VerifyRelease(reg.Home, inst.SelectedRelease)
	if err != nil {
		return zero, err
	}
	if err = update.ActivateDeploymentCore(ctx, cli, observe, meta, proof.ServiceRuntimeImageID, true); err != nil {
		return zero, err
	}
	if err = update.ActivateDeploymentWorkspace(ctx, cli, observe); err != nil {
		return zero, err
	}
	current, err := observe(ctx)
	if err != nil {
		return zero, err
	}
	if err = verifyInstallProjectVolumes(ctx, cli, *proof.NativeProject, proof.ProjectVolumes); err != nil {
		return zero, err
	}
	return current, nil
}

// The existing generated Compose overlay is the only container configuration
// source. Add the durable replacement proof to the selected service, not a
// second Compose implementation. Controller cutover retains its own authority.
func installProjectRecoveryOverlay(overlay, svc, operation, replaces string, volumes map[string]string) (string, error) {
	if !recoverableInstallService(svc) || !installOperationPattern.MatchString(operation) || !installOperationPattern.MatchString(replaces) {
		return "", errors.New("INSTALL_PROJECT_RECOVERY_INTENT_INVALID")
	}
	at := strings.Index(overlay, "\nvolumes:\n")
	if at < 0 {
		return "", errors.New("INSTALL_PROJECT_RECOVERY_OVERLAY_INVALID")
	}
	labels := fmt.Sprintf("    labels:\n      %s: %q\n      %s: %q\n", installOperationLabel, operation, installProjectReplacesLabel, replaces)
	if svc == "nelvi-service-controller" {
		const head = "services:\n  nelvi-service-controller:\n"
		if !strings.HasPrefix(overlay, head) {
			return "", errors.New("INSTALL_PROJECT_RECOVERY_OVERLAY_INVALID")
		}
		overlay = head + labels + strings.TrimPrefix(overlay, head)
	} else {
		overlay = overlay[:at] + "\n  " + svc + ":\n" + labels + overlay[at:]
	}
	// Existing Compose volumes are made external during recovery. Docker must
	// refuse a missing volume rather than create an empty one.
	for _, key := range slices.Sorted(maps.Keys(volumes)) {
		overlay += fmt.Sprintf("  %q:\n    external: true\n    name: %q\n", key, volumes[key])
	}
	return overlay, nil
}

func recoverableInstallService(svc string) bool {
	switch svc {
	case "postgres", "redis", "object-store", "object-store-init", "nelvi-core", "nelvi-frontend", "nelvi-file-service", "nelvi-compose", "nelvi-metrics-agent", "nelvi-docker-read-proxy", "nelvi-service-controller":
		return true
	}
	return false
}

// Restore only uncommitted first-install resources. Keep the original proof
// until every new stopped container has been checked and its ID durably bound.
func recoverInstallProject(ctx context.Context, reg instances.Registry, cli engine.Client, inst instances.Instance, r dindRunner, proof installPreparation, launch map[string]any, token string) (engine.Snapshot, error) {
	var zero engine.Snapshot
	bad := errors.New("INSTALL_PROJECT_RECOVERY_PROOF_INVALID")
	if inst.Status != "prepared" || inst.ActiveRelease != nil || inst.Configuration == nil || proof.NativeProject == nil || proof.NativeProject.Schema != "nelvi.host-container-evidence/v1" || proof.NativeProject.Instance != inst.ID || proof.NativeProject.Project != inst.DockerProject || proof.NativeProject.DaemonID != proof.DaemonID {
		return zero, bad
	}
	if proof.InstallStep != "project" && proof.InstallStep != "native" && proof.InstallStep != "controller" && proof.InstallStep != "complete" {
		return zero, bad
	}
	path := filepath.Join(r.base, "deployment", "launch.json")
	original := *proof.NativeProject
	original.Containers = slices.Clone(original.Containers)
	original.AppServices = slices.Clone(original.AppServices)
	intents := maps.Clone(proof.ProjectRecovery)
	if intents == nil {
		intents = map[string]string{}
	}
	byService := map[string]engine.ContainerEvidence{}
	for _, c := range original.Containers {
		if c.Service == "" || byService[c.Service].ID != "" || !installOperationPattern.MatchString(c.ID) || !installImagePattern.MatchString(c.ImageID) {
			return zero, bad
		}
		byService[c.Service] = c
	}
	for svc, id := range intents {
		if !recoverableInstallService(svc) || byService[svc].ID != id || (svc == "nelvi-service-controller" && proof.InstallStep == "controller") {
			return zero, bad
		}
	}
	check := func() error {
		fresh, err := reg.Read(inst.ID)
		if err != nil || fresh.Status != "prepared" || fresh.ActiveRelease != nil || fresh.SelectedRelease != inst.SelectedRelease || fresh.DockerProject != inst.DockerProject || fresh.Configuration == nil || *fresh.Configuration != *inst.Configuration {
			return errors.New("INSTALL_PROJECT_RECOVERY_AUTHORITY_CHANGED")
		}
		// InspectHost accepts only container IDs; r.outer is the carrier name.
		carrier, err := cli.InspectHost(ctx, proof.OuterContainerID)
		if err != nil || carrier.ID != proof.OuterContainerID || !carrier.State.Running || carrier.Config.Labels[installOperationLabel] != proof.InstallOperation || carrier.Config.Labels["org.nelvi.instance"] != inst.ID {
			return errors.New("INSTALL_PROJECT_RECOVERY_CARRIER_CHANGED")
		}
		daemon, err := cli.Daemon(ctx)
		if err != nil || daemon != proof.DaemonID {
			return errors.New("INSTALL_PROJECT_RECOVERY_DAEMON_CHANGED")
		}
		return nil
	}
	// Snapshot allows missing launchers only for this pinned recovery. All
	// present containers must still match their original image and mounts.
	inventory := func() (engine.Snapshot, map[string]engine.ContainerEvidence, error) {
		if err := check(); err != nil {
			return zero, nil, err
		}
		snap, err := cli.SnapshotDuringLauncherReplacement(ctx, reg.Home, inst, true, true, "")
		if err != nil {
			return zero, nil, err
		}
		seen := map[string]engine.ContainerEvidence{}
		for _, c := range snap.Containers {
			old, ok := byService[c.Service]
			if !ok || c.Component != old.Component || c.Image != old.Image || c.ImageID != old.ImageID || !slices.Equal(c.Mounts, old.Mounts) {
				return zero, nil, fmt.Errorf("INSTALL_PROJECT_RECOVERY_IDENTITY_CHANGED: %s", c.Service)
			}
			if c.ID != old.ID && !(c.Service == "nelvi-service-controller" && proof.InstallStep == "controller" && !inst.Configuration.NativeRuntimeDisabled) {
				if intents[c.Service] != old.ID {
					return zero, nil, errors.New("INSTALL_PROJECT_UNPLANNED_REPLACEMENT")
				}
				row, e := cli.Inspect(ctx, c.ID)
				if e != nil || row.ID != c.ID || row.State.Running || row.State.Status != "created" || row.Config.Labels[installOperationLabel] != proof.InstallOperation || row.Config.Labels[installProjectReplacesLabel] != old.ID {
					return zero, nil, errors.New("INSTALL_PROJECT_REPLACEMENT_ORIGIN_CHANGED")
				}
			} else if intents[c.Service] != "" {
				return zero, nil, bad
			}
			seen[c.Service] = c
		}
		return snap, seen, nil
	}
	snap, seen, err := inventory()
	if err != nil {
		return zero, err
	}
	needsRecovery := len(intents) != 0
	for svc := range byService {
		if seen[svc].ID == "" && (svc != "nelvi-service-controller" || proof.InstallStep != "controller") {
			needsRecovery = true
		}
	}
	if !needsRecovery {
		if err = verifyInstallProjectVolumes(ctx, cli, original, proof.ProjectVolumes); err != nil {
			return zero, err
		}
		return snap, nil
	}
	if seen["nelvi-service-controller"].ID == "" && proof.InstallStep == "controller" && inst.Configuration.NativeRuntimeDisabled {
		return zero, errors.New("INSTALL_PROJECT_CONTROLLER_MISSING")
	}
	selected, err := r.compose(ctx, inst.ID, inst.SelectedRelease, token, inst.Configuration.ComposeEnabled, "config", "--services")
	if err != nil {
		return zero, err
	}
	if err = verifyInstallSelectedServices(original, selected); err != nil {
		return zero, err
	}
	verifyVolumes := func() error { return verifyInstallProjectVolumes(ctx, cli, original, proof.ProjectVolumes) }
	if err = verifyVolumes(); err != nil {
		return zero, err
	}
	// Use the original Compose logical names for external declarations. Only
	// the controller's already-external private volumes are excluded.
	projectVolumes := map[string]string{}
	for _, c := range original.Containers {
		if !recoverableInstallService(c.Service) || c.Service == "nelvi-service-controller" {
			continue
		}
		for _, m := range c.Mounts {
			if m.Type != "volume" {
				continue
			}
			v := proof.ProjectVolumes[m.Name]
			key := v.Labels["com.docker.compose.volume"]
			if key == "" || v.Labels["com.docker.compose.project"] != inst.DockerProject || (projectVolumes[key] != "" && projectVolumes[key] != v.Name) {
				return zero, errors.New("INSTALL_PROJECT_VOLUME_NOT_OWNED")
			}
			projectVolumes[key] = v.Name
		}
	}
	verifyConsumers := func() error {
		for _, name := range projectVolumes {
			var expected []string
			for _, c := range seen {
				for _, m := range c.Mounts {
					if m.Type == "volume" && m.Name == name {
						expected = append(expected, c.ID)
						break
					}
				}
			}
			raw, e := cli.Run(ctx, "ps", "-aq", "--no-trunc", "--filter", "volume="+name, "--format", "{{.ID}}")
			if e != nil {
				return e
			}
			actual := strings.Fields(raw)
			slices.Sort(actual)
			slices.Sort(expected)
			if !slices.Equal(actual, expected) {
				return errors.New("INSTALL_PROJECT_VOLUME_CONSUMER_CHANGED")
			}
		}
		return nil
	}
	if err = verifyConsumers(); err != nil {
		return zero, err
	}
	for _, old := range original.Containers {
		svc := old.Service
		if seen[svc].ID == old.ID || (svc == "nelvi-service-controller" && proof.InstallStep == "controller") {
			continue
		}
		if !recoverableInstallService(svc) {
			return zero, bad
		}
		if err = check(); err != nil {
			return zero, err
		}
		ids, e := cli.Run(ctx, "ps", "-aq", "--no-trunc", "--filter", "id="+old.ID, "--format", "{{.ID}}")
		if e != nil || ids != "" {
			return zero, errors.New("INSTALL_PROJECT_ORIGINAL_STILL_PRESENT")
		}
		if seen[svc].ID != "" {
			continue
		}
		image, e := cli.Run(ctx, "image", "inspect", "--format", "{{.Id}}", old.Image)
		if e != nil || image != old.ImageID {
			return zero, errors.New("INSTALL_PROJECT_RECOVERY_IMAGE_CHANGED")
		}
		if err = verifyVolumes(); err != nil {
			return zero, err
		}
		for _, m := range old.Mounts {
			if m.Type == "bind" {
				if _, e = cli.RunHost(ctx, "exec", r.outer, "test", "-e", m.Source); e != nil {
					return zero, errors.New("INSTALL_PROJECT_BIND_MISSING")
				}
			}
		}
		if intents[svc] == "" {
			intents[svc] = old.ID
			launch["projectRecovery"] = intents
			if err = persistInstallLaunch(path, launch); err != nil {
				return zero, err
			}
		}
		replacement := r
		replacement.projectRecoveryService, replacement.projectRecoveryOperation, replacement.projectRecoveryReplaces = svc, proof.InstallOperation, old.ID
		replacement.projectRecoveryVolumes = projectVolumes
		if err = check(); err != nil {
			return zero, err
		}
		if _, err = replacement.compose(ctx, inst.ID, inst.SelectedRelease, token, inst.Configuration.ComposeEnabled, "up", "--no-start", "--no-deps", "--no-build", "--no-recreate", "--pull", "never", svc); err != nil {
			return zero, err
		}
		snap, seen, err = inventory()
		if err != nil {
			return zero, err
		}
		if seen[svc].ID == "" {
			return zero, errors.New("INSTALL_PROJECT_REPLACEMENT_MISSING")
		}
		if err = verifyConsumers(); err != nil {
			return zero, err
		}
	}
	if err = verifyVolumes(); err != nil {
		return zero, err
	}
	for i, c := range original.Containers {
		if intents[c.Service] == "" {
			continue
		}
		replacement := seen[c.Service]
		if replacement.ID == "" || replacement.ID == c.ID {
			return zero, bad
		}
		original.Containers[i].ID = replacement.ID
		for j, app := range original.AppServices {
			if app.Name == c.Service {
				original.AppServices[j].ID = replacement.ID
			}
		}
	}
	proof.NativeProject = &original
	if err = verifyNativeInstallProject(proof, snap, inst, proof.InstallStep == "controller" && !inst.Configuration.NativeRuntimeDisabled); err != nil {
		return zero, err
	}
	launch["nativeProject"] = original
	delete(launch, "projectRecovery")
	if err = persistInstallLaunch(path, launch); err != nil {
		return zero, err
	}
	return snap, nil
}

// Read only the service image and volume declarations from the verified Compose
// config. Do not persist the rendered config: it contains deployment secrets.
type installProjectDefinition struct {
	Services map[string]struct{ Image string }
	Volumes  map[string]struct {
		Name     string
		External bool
	}
}

func readInstallProjectDefinition(ctx context.Context, r dindRunner, inst instances.Instance, token string) (installProjectDefinition, error) {
	var definition installProjectDefinition
	raw, err := r.compose(ctx, inst.ID, inst.SelectedRelease, token, inst.Configuration.ComposeEnabled, "config", "--format", "json")
	if err != nil {
		return definition, err
	}
	if json.Unmarshal([]byte(raw), &definition) != nil || len(definition.Services) == 0 || len(definition.Volumes) == 0 {
		return definition, errors.New("INSTALL_PROJECT_DEFINITION_INVALID")
	}
	return definition, nil
}

func (d installProjectDefinition) managedVolumes(project string) ([]string, error) {
	var keys []string
	for key, volume := range d.Volumes {
		if volume.External {
			continue
		}
		if key == "" || volume.Name != project+"_"+key {
			return nil, errors.New("INSTALL_PROJECT_VOLUME_DECLARATION_INVALID")
		}
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys, nil
}

// Before initial creation, existing named data volumes must belong to this
// exact durable operation. An unrelated old volume is not fresh storage.
func verifyInitialProjectVolumes(ctx context.Context, cli engine.Client, d installProjectDefinition, project, operation string) error {
	keys, err := d.managedVolumes(project)
	if err != nil {
		return err
	}
	for _, key := range keys {
		name := d.Volumes[key].Name
		raw, err := cli.Run(ctx, "volume", "ls", "--filter", "name="+name, "--format", "{{.Name}}")
		if err != nil {
			return err
		}
		if !slices.Contains(strings.Fields(raw), name) {
			continue
		}
		raw, err = cli.Run(ctx, "volume", "inspect", name)
		if err != nil {
			return err
		}
		var volumes []installProjectVolume
		if json.Unmarshal([]byte(raw), &volumes) != nil || len(volumes) != 1 {
			return errors.New("INSTALL_PROJECT_VOLUME_PROOF_INVALID")
		}
		v := volumes[0]
		if v.Name != name || v.Driver != "local" || v.Scope != "local" || v.CreatedAt == "" || len(v.Options) != 0 || v.Labels[installOperationLabel] != operation || v.Labels["com.docker.compose.project"] != project || v.Labels["com.docker.compose.volume"] != key {
			return errors.New("INSTALL_PROJECT_VOLUME_ORIGIN_CHANGED")
		}
	}
	return nil
}

func verifyInitialProjectVolumeConsumers(ctx context.Context, cli engine.Client, snapshot engine.Snapshot, volumes map[string]installProjectVolume, definition installProjectDefinition, operation string) error {
	for name, v := range volumes {
		key := v.Labels["com.docker.compose.volume"]
		declared := false
		for k, def := range definition.Volumes {
			if def.Name != name {
				continue
			}
			if def.External || (k == key && v.Labels[installOperationLabel] == operation && v.Labels["com.docker.compose.project"] == snapshot.Project) {
				declared = true
			}
			break
		}
		if !declared {
			return errors.New("INSTALL_PROJECT_VOLUME_NOT_OWNED")
		}
		var expected []string
		for _, c := range snapshot.Containers {
			for _, mount := range c.Mounts {
				if mount.Type == "volume" && mount.Name == name {
					expected = append(expected, c.ID)
					break
				}
			}
		}
		raw, err := cli.Run(ctx, "ps", "-aq", "--no-trunc", "--filter", "volume="+name, "--format", "{{.ID}}")
		if err != nil {
			return err
		}
		actual := strings.Fields(raw)
		slices.Sort(actual)
		slices.Sort(expected)
		if !slices.Equal(actual, expected) {
			return errors.New("INSTALL_PROJECT_VOLUME_CONSUMER_CHANGED")
		}
	}
	return nil
}
