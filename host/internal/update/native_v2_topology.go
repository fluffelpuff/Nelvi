package update

import (
	"context"
	"encoding/json"
	"errors"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
	"nelvi.host/internal/services"
	"nelvi.host/internal/services/native-runtime/sandbox"
	"path"
	"slices"
	"strings"
)

// A P11 staged topology is not provider registration or release activation.
// This preparation operation creates only stopped, exact-image candidates.
// The existing lifecycle lock is held by the caller. No start, replace or delete.
type NativeV2Topology struct {
	Candidates       NativeV2Candidates `json:"candidates"`
	RuntimeContainer string             `json:"runtimeContainer,omitempty"`
	GatewayContainer string             `json:"gatewayContainer,omitempty"`
	RuntimeVolume    string             `json:"runtimeVolume,omitempty"`
	ControlVolume    string             `json:"controlVolume,omitempty"`
	GatewayVolume    string             `json:"gatewayVolume,omitempty"`
	GatewayReader    bool               `json:"gatewayReader,omitempty"`
	Staged           bool               `json:"staged"`
	Active           bool               `json:"active"`
	Disabled         bool               `json:"disabled,omitempty"`
}

// An explicitly disabled installation may have no image proofs. All other
// topologies still require the complete immutable candidate pair.
func (t NativeV2Topology) validateCandidates(instance, daemon, release, arch string) error {
	return t.Candidates.validateSelection(instance, daemon, release, arch, t.Disabled)
}

type nativeV2StageVolume struct {
	Name, Driver, Scope, Mountpoint string
	Labels, Options                 map[string]string
}

func nativeV2VolumeLabels(id, component string) map[string]string {
	return map[string]string{"org.nelvi.instance": id, "org.nelvi.managed": "true", "org.nelvi.component": component, "org.nelvi.native.runtime-contract": "nelvi.native-runtime/v2"}
}
func nativeV2StageVolumeProof(raw, id, name, component string) (nativeV2StageVolume, error) {
	var rows []nativeV2StageVolume
	bad := errors.New("P11_VOLUME_OWNERSHIP_INVALID")
	if json.Unmarshal([]byte(raw), &rows) != nil || len(rows) != 1 {
		return nativeV2StageVolume{}, bad
	}
	v := rows[0]
	if v.Name != name || v.Driver != "local" || v.Scope != "local" || len(v.Options) != 0 || v.Mountpoint != path.Join("/var/lib/docker/volumes", name, "_data") {
		return nativeV2StageVolume{}, bad
	}
	for k, want := range nativeV2VolumeLabels(id, component) {
		if v.Labels[k] != want {
			return nativeV2StageVolume{}, bad
		}
	}
	return v, nil
}

// Gateway candidate budget is a bounded DEV fixture, not a product default.
// No network interface, device, host namespace, Docker socket or public port.
func nativeV2GatewayArgs(id, name, volume, image string, artifact ...bool) []string {
	return nativeV2GatewayArgsAt(id, name, volume, image, nativeEgressDir, artifact...)
}
func nativeV2GatewayArgsAt(id, name, volume, image, guardSource string, artifact ...bool) []string {
	args := []string{"create", "--name", name, "--label", "org.nelvi.instance=" + id, "--label", "org.nelvi.managed=true", "--label", "org.nelvi.component=native-gateway-system", "--label", "org.nelvi.native.runtime-contract=nelvi.native-runtime/v2", "--network", "none", "--cgroupns", "private", "--ipc", "private", "--read-only", "--cap-drop", "ALL", "--cap-add", "CHOWN", "--group-add", "65532", "--memory", "128m", "--cpus", "0.5", "--pids-limit", "64", "--restart", "unless-stopped", "--mount", "type=volume,source=" + volume + ",target=/run/nelvi-native-gateway,volume-nocopy", "--mount", "type=bind,source=" + guardSource + ",target=" + nativeEgressDir + ",readonly"}
	if len(artifact) > 0 && artifact[0] {
		for _, m := range nativeGatewayReleaseMounts(id) {
			args = append(args, "--mount", "type=bind,source="+m.Source+",target="+m.Destination+",readonly")
		}
	}
	return append(append(args, engine.SeccompCreateArgs(sandbox.GatewaySeccomp())...), image)
}

func nativeGatewayReleaseMounts(id string) []engine.Mount {
	return []engine.Mount{
		{Type: "bind", Source: dinDReleaseBase, Destination: "/nelvi/releases"},
		{Type: "bind", Source: "/opt/nelvi/host/instances/" + id + "/runtime", Destination: "/nelvi/instance/runtime"},
	}
}

// The exact writer constructors are shared by initial staging, update
// reconciliation and first-install recovery. Recovery adds only provenance.
func nativeV2WriterCreateArgs(t NativeV2Topology, index int) []string {
	image := t.Candidates.Images[index]
	if index == 0 {
		if image.ArtifactSHA256 != "" {
			return services.NativeRuntimeArtifactArgs(t.Candidates.Instance, t.RuntimeVolume, t.RuntimeVolume, image.SourceSHA256, image.ImageID, t.ControlVolume, t.GatewayVolume)
		}
		return services.NativeRuntimeCandidateArgs(t.Candidates.Instance, t.RuntimeVolume, t.RuntimeVolume, image.SourceSHA256, image.ImageID, t.ControlVolume, t.GatewayVolume)
	}
	return nativeV2GatewayArgs(t.Candidates.Instance, t.GatewayVolume, t.GatewayVolume, image.ImageID, image.ArtifactSHA256 != "")
}

func verifyNativeV2Gateway(raw, id, name, volume, image string, imageEnv []string, artifact ...bool) (string, error) {
	return verifyNativeV2GatewayPolicy(raw, id, name, volume, image, imageEnv, false, false, artifact...)
}
func verifyNativeV2GatewayPolicy(raw, id, name, volume, image string, imageEnv []string, retiring, lifecycle bool, artifact ...bool) (string, error) {
	return verifyNativeV2GatewayPolicyAt(raw, id, name, volume, image, imageEnv, retiring, lifecycle, nativeEgressDir, artifact...)
}
func verifyNativeV2GatewayPolicyAt(raw, id, name, volume, image string, imageEnv []string, retiring, lifecycle bool, guardSource string, artifact ...bool) (string, error) {
	var rows []struct {
		engine.Container
		Config struct {
			Image, User     string
			Env             []string
			Labels          map[string]string
			Entrypoint, Cmd []string
		}
		HostConfig struct {
			NetworkMode, CgroupnsMode, PidMode, IpcMode, UsernsMode          string
			CgroupParent, UTSMode                                            string
			VolumesFrom, Links, ExtraHosts                                   []string
			PublishAllPorts                                                  bool
			Privileged, ReadonlyRootfs, AutoRemove                           bool
			CapAdd, CapDrop, SecurityOpt, GroupAdd, Binds, DeviceCgroupRules []string
			Devices, DeviceRequests                                          []json.RawMessage
			PortBindings                                                     map[string]any
			Tmpfs                                                            map[string]string
			Memory, NanoCpus, PidsLimit                                      int64
			RestartPolicy                                                    struct{ Name string }
		}
	}
	bad := errors.New("P11_GATEWAY_CANDIDATE_INVALID")
	if json.Unmarshal([]byte(raw), &rows) != nil || len(rows) != 1 {
		return "", bad
	}
	v := rows[0]
	entrypoint := "/usr/local/bin/nelvi-native-gateway"
	expected := []engine.Mount{}
	if len(artifact) > 0 && artifact[0] {
		entrypoint += "-start"
		expected = nativeGatewayReleaseMounts(id)
	}
	h := v.HostConfig
	securityOK := engine.VerifySeccompOptions(h.SecurityOpt, sandbox.GatewaySeccomp())
	if retiring && !v.State.Running && v.State.Status == "created" {
		securityOK = engine.VerifyRetiringSeccompOptions(h.SecurityOpt, sandbox.GatewaySeccomp())
	}
	if !nativeV2FullID.MatchString(v.ID) || v.Name != "/"+name || ((!lifecycle && (v.State.Running || v.State.Status != "created")) || (lifecycle && (!nativeV2WriterState(v.State.Running, v.State.Status) || h.RestartPolicy.Name != "unless-stopped"))) || v.Image != image || v.Config.Image != image || v.Config.User != "0:0" || !slices.Equal(v.Config.Env, imageEnv) || !slices.Equal(v.Config.Entrypoint, []string{entrypoint}) || len(v.Config.Cmd) != 0 {
		return "", bad
	}
	for k, want := range nativeV2VolumeLabels(id, "native-gateway-system") {
		if v.Config.Labels[k] != want {
			return "", bad
		}
	}
	if h.NetworkMode != "none" || h.CgroupnsMode != "private" || h.IpcMode != "private" || (h.PidMode != "" && h.PidMode != "private") || h.UsernsMode != "" || h.Privileged || !h.ReadonlyRootfs || h.AutoRemove || h.PublishAllPorts || h.CgroupParent != "" || h.UTSMode != "" || len(h.VolumesFrom)+len(h.Links)+len(h.ExtraHosts) != 0 || len(h.Binds) != 0 || len(h.Devices) != 0 || len(h.DeviceRequests) != 0 || len(h.DeviceCgroupRules) != 0 || len(h.PortBindings) != 0 || len(h.Tmpfs) != 0 || len(h.CapAdd) != 1 || strings.TrimPrefix(strings.ToUpper(h.CapAdd[0]), "CAP_") != "CHOWN" || len(h.CapDrop) != 1 || !strings.EqualFold(h.CapDrop[0], "ALL") || !securityOK || !slices.Equal(h.GroupAdd, []string{"65532"}) || h.Memory != 128<<20 || h.NanoCpus != 500000000 || h.PidsLimit != 64 || (h.RestartPolicy.Name != "no" && h.RestartPolicy.Name != "unless-stopped") {
		return "", bad
	}
	data, guard := 0, 0
	seen := map[string]bool{}
	for _, m := range v.Mounts {
		switch {
		case m.Type == "volume" && m.Name == volume && m.Destination == "/run/nelvi-native-gateway" && m.RW:
			data++
		case expectedEgressMountAt(m, guardSource):
			guard++
		default:
			if !slices.Contains(expected, m) || seen[m.Destination] {
				return "", bad
			}
			seen[m.Destination] = true
		}
	}
	if data != 1 || guard != 1 || len(seen) != len(expected) {
		return "", bad
	}
	return v.ID, nil
}

// Staging shares the candidate image proof and the P2 runtime constructor.
// A foreign or previously started resource blocks preparation; it is never
// stopped, adopted or replaced. Failed owned objects are retained as evidence.
func PrepareNativeV2Topology(ctx context.Context, reg instances.Registry, cli engine.Client, inst instances.Instance, root, release, arch, expected string, confirm bool, installOperation ...string) (NativeV2Topology, error) {
	var out NativeV2Topology
	if !confirm || hostpath.ValidateID(inst.ID) != nil || cli.InnerContainer != "nelvi-dind-"+inst.ID {
		return out, errors.New("P11_TOPOLOGY_CONFIRMATION_REQUIRED")
	}
	outer, e := getDinDOuter(ctx, cli, cli.InnerContainer)
	if e != nil {
		return out, e
	}
	if e = verifyDinDOuterIdentity(outer, inst.ID); e != nil || !outer.State.Running {
		return out, errors.New("P11_OUTER_IDENTITY_INVALID")
	}
	check := func() error {
		locked, e := reg.Locked(inst.ID)
		if e != nil {
			return e
		}
		if locked {
			return errors.New("P11_INSTANCE_LOCKED")
		}
		current, e := getDinDOuter(ctx, cli, cli.InnerContainer)
		if e != nil {
			return e
		}
		if current.ID != outer.ID || !current.State.Running || verifyDinDOuterIdentity(current, inst.ID) != nil {
			return errors.New("P11_OUTER_IDENTITY_CHANGED")
		}
		fresh, e := reg.Read(inst.ID)
		if e != nil {
			return e
		}
		owner, e := cli.Audit(ctx, reg.Home, fresh, true)
		if e != nil {
			return e
		}
		if owner.DaemonID != expected {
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
	if e = check(); e != nil {
		return out, e
	}
	out.Candidates, e = prepareNativeV2Candidates(ctx, reg, cli, inst, root, release, arch, expected, confirm, false, installOperation...)
	if e != nil {
		return out, e
	}
	out.Disabled = inst.Configuration != nil && inst.Configuration.NativeRuntimeDisabled
	if e = out.validateCandidates(inst.ID, expected, release, arch); e != nil {
		return out, errors.New("P11_CANDIDATES_INVALID")
	}
	// The component names identify writers and volumes even when the optional
	// images were not built. Only enabled topologies use the image proofs.
	runtimeImage := NativeV2Candidate{Component: "native-runtime-system"}
	gatewayImage := NativeV2Candidate{Component: "native-gateway-system"}
	if len(out.Candidates.Images) == 2 {
		runtimeImage, gatewayImage = out.Candidates.Images[0], out.Candidates.Images[1]
	}
	imageEnvs := map[string][]string{}
	for _, p := range out.Candidates.Images {
		raw, e := run("image", "inspect", p.ImageID)
		if e != nil {
			return out, e
		}
		id, e := parseNativeV2Candidate(raw, release, arch, p)
		if e != nil || id != p.ImageID {
			return out, errors.New("P11_IMAGE_PROOF_CHANGED")
		}
		var imageRows []struct{ Config struct{ Env []string } }
		if json.Unmarshal([]byte(raw), &imageRows) != nil || len(imageRows) != 1 {
			return out, errors.New("P11_IMAGE_ENV_INVALID")
		}
		imageEnvs[p.Component] = imageRows[0].Config.Env
	}
	engineRoot, e := run("info", "--format", "{{.DockerRootDir}}")
	if e != nil || engineRoot != "/var/lib/docker" {
		return out, errors.New("P11_ENGINE_STORAGE_ROOT_INVALID")
	}
	out.RuntimeVolume = "nelvi-native-runtime-v2-" + inst.ID
	out.ControlVolume = "nelvi-native-control-v2-" + inst.ID
	out.GatewayVolume = "nelvi-native-gateway-v2-" + inst.ID
	out.GatewayReader = !out.Disabled
	runtimeName, gatewayName := out.RuntimeVolume, out.GatewayVolume
	find := func(component, name string) (string, error) {
		return findNativeV2Writer(run, component, name)
	}
	out.RuntimeContainer, e = find(runtimeImage.Component, runtimeName)
	if e != nil {
		return out, e
	}
	out.GatewayContainer, e = find(gatewayImage.Component, gatewayName)
	if e != nil {
		return out, e
	}
	if out.Disabled && (out.RuntimeContainer != "" || out.GatewayContainer != "") {
		return out, errors.New("P11_DISABLED_WRITER_PRESENT")
	}
	verifyRuntime := func(id string) (string, error) {
		raw, e := run("inspect", id)
		if e != nil {
			return "", e
		}
		if runtimeImage.ArtifactSHA256 != "" {
			return services.VerifyNativeRuntimeArtifact(raw, inst.ID, runtimeName, out.RuntimeVolume, runtimeImage.SourceSHA256, runtimeImage.ImageID, out.ControlVolume, imageEnvs[runtimeImage.Component], false, out.GatewayVolume)
		}
		return services.VerifyNativeRuntimeCandidate(raw, inst.ID, runtimeName, out.RuntimeVolume, runtimeImage.SourceSHA256, runtimeImage.ImageID, out.ControlVolume, imageEnvs[runtimeImage.Component], out.GatewayVolume)
	}
	verifyGateway := func(id string) (string, error) {
		raw, e := run("inspect", id)
		if e != nil {
			return "", e
		}
		return verifyNativeV2Gateway(raw, inst.ID, gatewayName, out.GatewayVolume, gatewayImage.ImageID, imageEnvs[gatewayImage.Component], gatewayImage.ArtifactSHA256 != "")
	}
	for _, c := range []struct {
		id     string
		verify func(string) (string, error)
	}{{out.RuntimeContainer, verifyRuntime}, {out.GatewayContainer, verifyGateway}} {
		if c.id != "" {
			got, e := c.verify(c.id)
			if e != nil || got != c.id {
				return out, errors.New("P11_EXISTING_CANDIDATE_CHANGED")
			}
		}
	}
	snapshot, e := cli.SnapshotProject(ctx, reg.Home, inst)
	if e != nil || snapshot.DaemonID != expected {
		return out, errors.New("P11_CONTROLLER_SNAPSHOT_INVALID")
	}
	controller, e := service(snapshot, "nelvi-service-controller")
	if e != nil {
		return out, e
	}
	plan := nativeV2MountPlan(inst.ID)
	_, mountInventory := containerIdentity(snapshot)
	if e = plan.checkOriginal(mountInventory); e != nil {
		return out, e
	}
	volume := func(name, component, user string, transport bool) error {
		var users []string
		if user != "" {
			users = append(users, user)
		}
		if name == out.GatewayVolume && out.RuntimeContainer != "" {
			users = append(users, out.RuntimeContainer)
		}
		for _, m := range plan.specs() {
			if m.name == name {
				readers, err := m.controllerUsers(controller)
				if err != nil {
					return err
				}
				users = append(users, readers...)
			}
		}
		return ensureNativeV2Volume(run, func(dir string, fresh, empty bool) error {
			// An admitted first installation can have created this empty runtime
			// volume before interruption, without having initialized its directory.
			resumeEmpty := len(installOperation) == 1 && name == out.RuntimeVolume && len(users) == 0
			return nativeV2VolumeDirectory(ctx, cli, check, dir, fresh, empty, resumeEmpty)
		}, inst.ID, name, component, users, transport, true)
	}
	if e = volume(out.RuntimeVolume, runtimeImage.Component, out.RuntimeContainer, false); e != nil {
		return out, e
	}
	if e = volume(out.ControlVolume, "native-runtime-control", out.RuntimeContainer, true); e != nil {
		return out, e
	}
	if e = volume(out.GatewayVolume, "native-gateway-control", out.GatewayContainer, true); e != nil {
		return out, e
	}
	if out.Disabled {
		after, err := cli.SnapshotProject(ctx, reg.Home, inst)
		if err != nil || snapshot.SameIdentities(after) != nil {
			return out, errors.New("P11_CONTROLLER_SNAPSHOT_CHANGED")
		}
		return out, nil
	}
	if out.RuntimeContainer == "" {
		out.RuntimeContainer, e = run(nativeV2WriterCreateArgs(out, 0)...)
		if e != nil {
			return out, e
		}
	}
	if got, e := verifyRuntime(out.RuntimeContainer); e != nil || got != out.RuntimeContainer {
		return out, errors.New("P11_RUNTIME_STAGE_UNVERIFIED")
	}
	if out.GatewayContainer == "" {
		out.GatewayContainer, e = run(nativeV2WriterCreateArgs(out, 1)...)
		if e != nil {
			return out, e
		}
	}
	if got, e := verifyGateway(out.GatewayContainer); e != nil || got != out.GatewayContainer {
		return out, errors.New("P11_GATEWAY_STAGE_UNVERIFIED")
	}
	if e = volume(out.RuntimeVolume, runtimeImage.Component, out.RuntimeContainer, false); e != nil {
		return out, e
	}
	if e = volume(out.ControlVolume, "native-runtime-control", out.RuntimeContainer, true); e != nil {
		return out, e
	}
	if e = volume(out.GatewayVolume, "native-gateway-control", out.GatewayContainer, true); e != nil {
		return out, e
	}
	after, e := cli.SnapshotProject(ctx, reg.Home, inst)
	if e != nil || snapshot.SameIdentities(after) != nil {
		return out, errors.New("P11_CONTROLLER_SNAPSHOT_CHANGED")
	}
	out.Staged = true
	return out, nil
}

func nativeV2WriterState(running bool, status string) bool {
	return (running && (status == "running" || status == "restarting")) || (!running && (status == "created" || status == "exited"))
}
