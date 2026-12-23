package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// The journal pins the two private volume identities and, if already staged,
// the exact stopped writers. It does not authorize v2 provider activation.
type NativeV2MountPlan struct {
	ControlVolume string            `json:"controlVolume"`
	GatewayVolume string            `json:"gatewayVolume"`
	Staged        *NativeV2Topology `json:"staged,omitempty"`
}

type nativeV2MountSpec struct{ name, target, component, writer string }

func (p NativeV2MountPlan) specs() []nativeV2MountSpec {
	var runtimeID, gatewayID string
	if p.Staged != nil {
		runtimeID, gatewayID = p.Staged.RuntimeContainer, p.Staged.GatewayContainer
	}
	return []nativeV2MountSpec{
		{p.ControlVolume, "/run/nelvi-native-control", "native-runtime-control", runtimeID},
		{p.GatewayVolume, "/run/nelvi-native-gateway", "native-gateway-control", gatewayID},
	}
}
func nativeV2MountPlan(id string) NativeV2MountPlan {
	return NativeV2MountPlan{ControlVolume: "nelvi-native-control-v2-" + id, GatewayVolume: "nelvi-native-gateway-v2-" + id}
}
func (p NativeV2MountPlan) validate(id, daemon string) error {
	want := nativeV2MountPlan(id)
	if hostpath.ValidateID(id) != nil || !nativeEgressDaemonID.MatchString(daemon) || p.ControlVolume != want.ControlVolume || p.GatewayVolume != want.GatewayVolume {
		return errors.New("P11_CONTROLLER_VOLUME_IDENTITY_INVALID")
	}
	if t := p.Staged; t != nil {
		if t.ControlVolume != p.ControlVolume || t.GatewayVolume != p.GatewayVolume || t.RuntimeVolume != "nelvi-native-runtime-v2-"+id || t.validateCandidates(id, daemon, t.Candidates.Release, t.Candidates.Architecture) != nil {
			return errors.New("P11_CONTROLLER_STAGED_TOPOLOGY_INVALID")
		}
		if t.Disabled {
			if t.Active || t.Staged || t.GatewayReader || t.RuntimeContainer != "" || t.GatewayContainer != "" {
				return errors.New("P11_DISABLED_TOPOLOGY_INVALID")
			}
			return nil
		}
		if !t.Staged || !nativeV2FullID.MatchString(t.RuntimeContainer) || !nativeV2FullID.MatchString(t.GatewayContainer) || t.RuntimeContainer == t.GatewayContainer {
			return errors.New("P11_CONTROLLER_STAGED_TOPOLOGY_INVALID")
		}
	}
	return nil
}
func (m nativeV2MountSpec) key() string { return "nelvi-service-controller:" + m.target }
func (m nativeV2MountSpec) source() string {
	return path.Join("/var/lib/docker/volumes", m.name, "_data")
}
func (m nativeV2MountSpec) identity() string { return "volume|" + m.name + "|" + m.source() + "|false" }

func (m nativeV2MountSpec) controllerUsers(controller engine.ContainerEvidence) ([]string, error) {
	var users []string
	for _, mount := range controller.Mounts {
		if mount.Destination != m.target && mount.Name != m.name {
			continue
		}
		if len(users) != 0 || controller.Service != "nelvi-service-controller" || controller.ID == "" || mount.Type != "volume" || mount.Name != m.name || mount.Source != m.source() || mount.Destination != m.target || mount.RW {
			return nil, errors.New("P11_CONTROLLER_MOUNT_CHANGED")
		}
		users = append(users, controller.ID)
	}
	return users, nil
}

func (p NativeV2MountPlan) checkOriginal(mounts map[string]string) error {
	for _, m := range p.specs() {
		if old, ok := mounts[m.key()]; ok && old != m.identity() {
			return errors.New("P11_CONTROLLER_ORIGINAL_MOUNT_CHANGED")
		}
	}
	return nil
}

// DeploymentControllerOverlay builds the Native provider configuration for
// both initial and subsequent controller activation. The caller supplies the
// mount plan authorized by its existing launch record or update journal.
func DeploymentControllerOverlay(id, daemon string, gid uint32, images bool, baseID string, plan *NativeV2MountPlan, disabled bool) (string, error) {
	if gid == 0 && !images {
		return "", nil
	}
	if disabled {
		baseID = ""
	}
	overlay, err := NativeProviderOverlay(gid, daemon, images, baseID)
	if err != nil || plan == nil {
		return overlay, err
	}
	return NativeV2ControllerOverlay(overlay, id, daemon, *plan, disabled)
}

// Extend the existing generated Compose overlay, not the public Compose graph.
// External volumes must already exist and must not be copied into or created by Compose.
func NativeV2ControllerOverlay(overlay, id, daemon string, p NativeV2MountPlan, disabled ...bool) (string, error) {
	if err := p.validate(id, daemon); err != nil {
		return "", err
	}
	off := p.Staged != nil && p.Staged.Disabled
	if len(disabled) > 1 || (len(disabled) == 1 && p.Staged != nil && disabled[0] != off) {
		return "", errors.New("P11_CONTROLLER_SELECTION_MISMATCH")
	}
	if len(disabled) == 1 {
		off = disabled[0]
	}
	if off {
		for _, key := range []string{"NELVI_NATIVE_EGRESS_MANAGED", "NELVI_NATIVE_IMAGE_PROVIDER"} {
			if strings.Count(overlay, key+`: "true"`) != 1 {
				return "", errors.New("NATIVE_CONTROLLER_PROVIDER_FLAG_MISSING")
			}
			overlay = strings.Replace(overlay, key+`: "true"`, key+`: "false"`, 1)
		}
	}
	if p.Staged != nil && p.Staged.Active {
		t := p.Staged
		if t.Candidates.Instance != id || len(t.Candidates.Images) != 2 || !t.GatewayReader || !strings.Contains(overlay, "    environment:\n") {
			return "", errors.New("P11_CONTROLLER_TOPOLOGY_INVALID")
		}
		env := fmt.Sprintf("    environment:\n      NELVI_NATIVE_V2_RUNTIME_CONTAINER: %q\n      NELVI_NATIVE_V2_GATEWAY_CONTAINER: %q\n      NELVI_NATIVE_V2_RUNTIME_IMAGE: %q\n      NELVI_NATIVE_V2_GATEWAY_IMAGE: %q\n", t.RuntimeContainer, t.GatewayContainer, t.Candidates.Images[0].ImageID, t.Candidates.Images[1].ImageID)
		overlay = strings.Replace(overlay, "    environment:\n", env, 1)
	}
	if !strings.HasPrefix(overlay, "services:\n  nelvi-service-controller:\n") || !strings.Contains(overlay, "    volumes:\n") {
		return "", errors.New("P11_CONTROLLER_OVERLAY_MISSING")
	}
	for i, m := range p.specs() {
		overlay += fmt.Sprintf("      - type: volume\n        source: nelvi-native-private-%d\n        target: %s\n        read_only: true\n        volume:\n          nocopy: true\n", i, m.target)
	}
	overlay += "volumes:\n"
	for i, m := range p.specs() {
		overlay += fmt.Sprintf("  nelvi-native-private-%d:\n    external: true\n    name: %s\n", i, m.name)
	}
	return overlay, nil
}

// Shared P11 volume provisioning: exact local-driver backing, consumer set and
// root-owned directory. Only newly created empty storage is initialized.
func ensureNativeV2Volume(run func(...string) (string, error), directory func(string, bool, bool) error, id, name, component string, users []string, transport, create bool) error {
	list, err := run("volume", "ls", "--filter", "name="+name, "--format", "{{.Name}}")
	if err != nil {
		return err
	}
	exists := slices.Contains(strings.Fields(list), name)
	if !exists {
		if !create || len(users) != 0 {
			return errors.New("P11_CANDIDATE_VOLUME_MISSING")
		}
		args := []string{"volume", "create", "--driver", "local"}
		for _, k := range []string{"org.nelvi.instance", "org.nelvi.managed", "org.nelvi.component", "org.nelvi.native.runtime-contract"} {
			args = append(args, "--label", k+"="+nativeV2VolumeLabels(id, component)[k])
		}
		got, e := run(append(args, name)...)
		if e != nil || got != name {
			return errors.New("P11_VOLUME_CREATE_FAILED")
		}
	}
	raw, err := run("volume", "inspect", name)
	if err != nil {
		return err
	}
	proof, err := nativeV2StageVolumeProof(raw, id, name, component)
	if err != nil {
		return err
	}
	actual, err := run("ps", "-a", "--no-trunc", "--filter", "volume="+name, "--format", "{{.ID}}")
	if err != nil {
		return err
	}
	have := strings.Fields(actual)
	want := slices.Clone(users)
	slices.Sort(have)
	slices.Sort(want)
	if !slices.Equal(have, want) {
		return errors.New("P11_VOLUME_CONSUMER_CONFLICT")
	}
	return directory(proof.Mountpoint, !exists, transport)
}

func nativeV2VolumeDirectory(ctx context.Context, cli engine.Client, check func() error, dir string, fresh, empty, resumeEmpty bool) error {
	if err := check(); err != nil {
		return err
	}
	yes := func(v bool) string {
		if v {
			return "yes"
		}
		return "no"
	}
	_, err := cli.RunHost(ctx, "exec", cli.InnerContainer, "sh", "-ec", `p=$1; fresh=$2; empty=$3; resume_empty=$4
 test "$(readlink -f "$p")" = "$p"
 test -d "$p"
 test ! -L "$p"
 test "$(stat -c '%u:%g' "$p")" = 0:0
 if test "$resume_empty" = yes && test "$(stat -c '%a' "$p")" = 755; then fresh=yes; fi
 if test "$fresh" = yes || test "$empty" = yes; then entries=$(ls -A "$p"); test -z "$entries"; fi
 if test "$fresh" = yes; then chmod 0700 "$p"; fi
 test "$(stat -c '%u:%g:%a' "$p")" = 0:0:700`, "sh", dir, yes(fresh), yes(empty), yes(resumeEmpty))
	if err != nil {
		return fmt.Errorf("P11_VOLUME_DIRECTORY_INVALID: %w", err)
	}
	return check()
}

// Re-read the exact staged writers, including their immutable images and full
// stopped-container configurations. No previously started writer is adopted.
func verifyNativeV2MountWriters(run func(...string) (string, error), p NativeV2MountPlan) error {
	if p.Staged == nil {
		return nil
	}
	t := p.Staged
	if t.Disabled {
		for i, name := range []string{t.RuntimeVolume, t.GatewayVolume} {
			component := []string{"native-runtime-system", "native-gateway-system"}[i]
			if got, err := findNativeV2Writer(run, component, name); err != nil || got != "" {
				return errors.New("P11_DISABLED_WRITER_PRESENT")
			}
		}
		return nil
	}
	for i := range t.Candidates.Images {
		writer := t.RuntimeContainer
		if i == 1 {
			writer = t.GatewayContainer
		}
		name := t.RuntimeVolume
		if i == 1 {
			name = t.GatewayVolume
		}
		got, err := findNativeV2Writer(run, t.Candidates.Images[i].Component, name)
		if err != nil || got != writer {
			return errors.New("P11_STAGED_WRITER_CHANGED")
		}
		if err = verifyNativeV2Writer(run, t.Candidates, *t, i, writer); err != nil {
			return err
		}
	}
	return nil
}

// For a fresh install no controller or writer exists. An update supplies the
// audited controller and the recorded install topology. Recovery uses the same
// journaled proof, never adopts a newly discovered writer or recreates storage.
func verifyNativeV2ControllerVolumes(ctx context.Context, cli engine.Client, id, daemon string, p NativeV2MountPlan, controller engine.ContainerEvidence, create bool) error {
	if err := p.validate(id, daemon); err != nil {
		return err
	}
	if cli.InnerContainer != "nelvi-dind-"+id {
		return errors.New("P11_CONTROLLER_INNER_ENGINE_REQUIRED")
	}
	outer, err := getDinDOuter(ctx, cli, cli.InnerContainer)
	if err != nil {
		return err
	}
	check := func() error {
		current, e := getDinDOuter(ctx, cli, cli.InnerContainer)
		if e != nil || current.ID != outer.ID || !current.State.Running || verifyDinDOuterIdentity(current, id) != nil {
			return errors.New("P11_CONTROLLER_OUTER_CHANGED")
		}
		actual, e := cli.Daemon(ctx)
		if e != nil || actual != daemon {
			return errors.New("P11_CONTROLLER_DAEMON_CHANGED")
		}
		return nil
	}
	run := func(args ...string) (string, error) {
		if e := check(); e != nil {
			return "", e
		}
		return cli.Run(ctx, args...)
	}
	root, err := run("info", "--format", "{{.DockerRootDir}}")
	if err != nil || root != "/var/lib/docker" {
		return errors.New("P11_ENGINE_STORAGE_ROOT_INVALID")
	}
	if err = verifyNativeV2MountWriters(run, p); err != nil {
		return err
	}
	directory := func(dir string, fresh, empty bool) error {
		// A first installation can have stopped immediately after volume creation.
		// Only reinitialize a verified, empty, unconsumed install volume.
		return nativeV2VolumeDirectory(ctx, cli, check, dir, fresh || (create && p.Staged == nil && controller.ID == "" && empty), empty, false)
	}
	if err = verifyNativeV2VolumeConsumers(run, directory, id, p, controller, create); err != nil {
		return err
	}
	return check()
}

// Both the ordinary topology verification and install recovery use the same
// volume/consumer contract. Recovery supplies observed writer IDs (possibly
// absent) and never permits volume creation or directory initialization.
func verifyNativeV2VolumeConsumers(run func(...string) (string, error), directory func(string, bool, bool) error, id string, p NativeV2MountPlan, controller engine.ContainerEvidence, create bool) error {
	if t := p.Staged; t != nil {
		var users []string
		if !t.Disabled && t.RuntimeContainer != "" {
			users = []string{t.RuntimeContainer}
		}
		if err := ensureNativeV2Volume(run, directory, id, t.RuntimeVolume, "native-runtime-system", users, false, false); err != nil {
			return err
		}
	}
	for _, m := range p.specs() {
		users, err := m.controllerUsers(controller)
		if err != nil {
			return err
		}
		if m.writer != "" {
			users = append(users, m.writer)
		}
		if m.name == p.GatewayVolume && p.Staged != nil && p.Staged.GatewayReader && p.Staged.RuntimeContainer != "" {
			users = append(users, p.Staged.RuntimeContainer)
		}
		if err = ensureNativeV2Volume(run, directory, id, m.name, m.component, users, p.Staged == nil || (!p.Staged.Active && !p.Staged.Disabled), create); err != nil {
			return err
		}
	}
	return nil
}

func PrepareNativeV2InstallMounts(ctx context.Context, cli engine.Client, id, daemon string) (NativeV2MountPlan, error) {
	p := nativeV2MountPlan(id)
	return p, verifyNativeV2ControllerVolumes(ctx, cli, id, daemon, p, engine.ContainerEvidence{}, true)
}

func (x LiveUpdate) planNativeV2Mounts(ctx context.Context, inst instances.Instance, snap engine.Snapshot) (*NativeV2MountPlan, error) {
	p := nativeV2MountPlan(inst.ID)
	base, err := x.Registry.Dir(inst.ID)
	if err != nil {
		return nil, err
	}
	raw, err := hostpath.SafeFile(filepath.Join(base, "deployment", "launch.json"))
	if err != nil {
		return nil, err
	}
	var launch struct {
		Schema, Instance, DaemonID string
		NativeV2Topology           *NativeV2Topology `json:"nativeV2Topology"`
	}
	if json.Unmarshal(raw, &launch) != nil || launch.Schema != "nelvi.host-launch/v1" || launch.Instance != inst.ID || launch.DaemonID != snap.DaemonID {
		return nil, errors.New("P11_CONTROLLER_LAUNCH_IDENTITY_INVALID")
	}
	p.Staged = launch.NativeV2Topology
	// Current installations always record their active or explicitly disabled
	// v2 topology. Do not convert an obsolete DEV installation during update.
	if p.Staged == nil || (!p.Staged.Disabled && !p.Staged.Active) {
		return nil, errors.New("NATIVE_RUNTIME_SOURCE_TOPOLOGY_UNSUPPORTED")
	}
	if inst.Configuration != nil && inst.Configuration.NativeRuntimeDisabled != (p.Staged != nil && p.Staged.Disabled) {
		return nil, errors.New("NATIVE_RUNTIME_CONFIGURATION_MISMATCH")
	}
	if err = p.validate(inst.ID, snap.DaemonID); err != nil {
		return nil, err
	}
	_, mounts := containerIdentity(snap)
	if err = p.checkOriginal(mounts); err != nil {
		return nil, err
	}
	c, err := service(snap, "nelvi-service-controller")
	if err != nil {
		return nil, err
	}
	if err = verifyNativeV2ControllerVolumes(ctx, x.Docker, inst.ID, snap.DaemonID, p, c, true); err != nil {
		return nil, err
	}
	if p.Staged != nil && p.Staged.Disabled {
		if err = verifyNativeControllerDisabled(ctx, x.Docker, c.ID, false); err != nil {
			return nil, err
		}
	}
	return &p, nil
}

func (j DurableJournal) validateNativeV2Mounts() error {
	if j.NativeV2Mounts == nil {
		return nil
	}
	if j.NativeV2Candidates == nil || j.ControllerImageID == "" || !(j.NativeEgressMount || j.NativeImageMount) {
		return errors.New("P11_CONTROLLER_MOUNT_PLAN_INCOMPLETE")
	}
	if err := j.NativeV2Mounts.validate(j.InstanceID, j.EngineID); err != nil {
		return err
	}
	return j.NativeV2Mounts.checkOriginal(j.VolumeIDs)
}

// A fresh install must actually mount both volumes, not merely create them.
func VerifyNativeV2InstalledMounts(ctx context.Context, cli engine.Client, id, daemon string, p NativeV2MountPlan, c engine.ContainerEvidence) error {
	return verifyNativeV2InstalledMounts(ctx, cli, id, daemon, p, c)
}

// VerifyNativeV2InstalledMountIdentities checks the pinned controller mounts
// before staging. The staged topology is needed to verify volume consumers.
func VerifyNativeV2InstalledMountIdentities(id, daemon string, p NativeV2MountPlan, c engine.ContainerEvidence) error {
	if err := p.validate(id, daemon); err != nil {
		return err
	}
	_, mounts := containerIdentity(engine.Snapshot{Containers: []engine.ContainerEvidence{c}})
	for _, m := range p.specs() {
		if mounts[m.key()] != m.identity() {
			return errors.New("P11_CONTROLLER_PLANNED_MOUNT_MISSING_OR_CHANGED")
		}
	}
	return nil
}

func verifyNativeV2InstalledMounts(ctx context.Context, cli engine.Client, id, daemon string, p NativeV2MountPlan, c engine.ContainerEvidence) error {
	if err := VerifyNativeV2InstalledMountIdentities(id, daemon, p, c); err != nil {
		return err
	}
	return verifyNativeV2ControllerVolumes(ctx, cli, id, daemon, p, c, false)
}
