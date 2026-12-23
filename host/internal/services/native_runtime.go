package services

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/instances"
	"nelvi.host/internal/services/native-runtime/sandbox"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

//go:embed native-runtime/Dockerfile native-runtime/entrypoint.sh native-runtime/common/*.go native-runtime/nga/*.go native-runtime/ngs/*.go native-runtime/nms/*.go native-runtime/nwc/*.go native-runtime/bindinggen/*.go native-runtime/nwc-runtime/*.go native-runtime/graphics/build-nwc.sh native-runtime/graphics/build-codecs.sh native-runtime/manager/*.go native-runtime/sandbox/*.go native-runtime/relay/*.go native-runtime/graphics/start.sh native-runtime/graphics/sway.conf native-runtime/graphics/wayvnc.conf
var nativeAssets embed.FS

const nativeComponent = "native-runtime-system"
const nativeContract = "nelvi.native-runtime/v2"
const nativeRoot = "/var/lib/nelvi/native"

var fullNativeID = regexp.MustCompile(`^[a-f0-9]{64}$`)
var fullNativeImage = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

type NativePreparation struct {
	Instance     string `json:"instance"`
	Daemon       string `json:"daemon"`
	Container    string `json:"container"`
	Volume       string `json:"volume"`
	Image        string `json:"image"`
	Source       string `json:"source"`
	StorageReady bool   `json:"storageReady"`
	ManagerReady bool   `json:"managerReady"`
	Active       bool   `json:"active"`
}

// Only these build-time integration probes are executable in the NWC build.
// Other tests are excluded; none of the probe binaries enter the final image.
func nativeBuildProbe(name string) bool {
	switch name {
	case "nwc/gtk_probe_linux_test.go", "nwc/keyboard_xkb_linux_test.go", "ngs/motion_cgo_linux_test.go", "nms/opus_cgo_linux_test.go":
		return true
	}
	return false
}

// NativeBuildFiles is the single source inventory for the embedded Docker
// context and the immutable deployment-source check. Include every production
// Go file in the Dockerfile COPY packages and the four required build probes,
// never arbitrary tests or files. Sorting makes the tar and
// its source proof deterministic independently of filesystem enumeration.
func NativeBuildFiles(source fs.FS) ([]string, error) {
	names := []string{"Dockerfile", "entrypoint.sh", "graphics/start.sh", "graphics/sway.conf", "graphics/wayvnc.conf", "graphics/build-nwc.sh", "graphics/build-codecs.sh"}
	probes := 0
	for _, dir := range []string{"common", "nga", "ngs", "nms", "nwc", "bindinggen", "nwc-runtime", "manager", "sandbox", "relay"} {
		entries, err := fs.ReadDir(source, dir)
		if err != nil {
			return nil, err
		}
		count := 0
		for _, entry := range entries {
			name := entry.Name()
			probe := nativeBuildProbe(dir + "/" + name)
			if !strings.HasSuffix(name, ".go") || (strings.HasSuffix(name, "_test.go") && !probe) {
				continue
			}
			if !entry.Type().IsRegular() {
				return nil, errors.New("NATIVE_V2_CONTEXT_INVALID")
			}
			names = append(names, dir+"/"+name)
			if probe {
				probes++
			} else {
				count++
			}
		}
		if count == 0 {
			return nil, errors.New("NATIVE_V2_CONTEXT_INCOMPLETE")
		}
	}
	if probes != 4 {
		return nil, errors.New("NATIVE_V2_CONTEXT_BUILD_PROBES_INCOMPLETE")
	}
	slices.Sort(names)
	return names, nil
}

func nativeBuildContext() ([]byte, string, error) {
	source, err := fs.Sub(nativeAssets, "native-runtime")
	if err != nil {
		return nil, "", err
	}
	names, err := NativeBuildFiles(source)
	if err != nil {
		return nil, "", err
	}
	return nativeBuildContextFiles(source, names)
}

// The runtime-only image depends on infrastructure and the codec license
// sources, not on manager/relay/compositor Go code. The latter is compiled
// into the immutable release by the existing compiler.
func NativeRuntimeImageContext() ([]byte, string, error) {
	source, err := fs.Sub(nativeAssets, "native-runtime")
	if err != nil {
		return nil, "", err
	}
	names := []string{"Dockerfile", "entrypoint.sh", "graphics/build-codecs.sh", "graphics/start.sh", "graphics/sway.conf", "graphics/wayvnc.conf"}
	return nativeBuildContextFiles(source, names)
}

func nativeBuildContextFiles(source fs.FS, names []string) ([]byte, string, error) {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, name := range names {
		data, err := fs.ReadFile(source, name)
		if err != nil {
			return nil, "", err
		}
		if err = w.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: int64(len(data))}); err != nil {
			return nil, "", err
		}
		if _, err = w.Write(data); err != nil {
			return nil, "", err
		}
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	return b.Bytes(), fmt.Sprintf("%x", sha256.Sum256(b.Bytes())), nil
}
func nativeLabels(id string) map[string]string {
	return map[string]string{"org.nelvi.instance": id, "org.nelvi.managed": "true", "org.nelvi.component": nativeComponent, "org.nelvi.native.runtime-contract": nativeContract}
}
func ownsNative(labels map[string]string, id string) bool {
	for k, v := range nativeLabels(id) {
		if labels[k] != v {
			return false
		}
	}
	return true
}

type nativeVolume struct {
	Name, Driver, Scope string
	Labels, Options     map[string]string
}

func verifyNativeVolume(v nativeVolume, name, id string) error {
	if v.Name != name || v.Driver != "local" || v.Scope != "local" || len(v.Options) != 0 || !ownsNative(v.Labels, id) {
		return errors.New("P2_VOLUME_OWNERSHIP_OR_DRIVER_MISMATCH")
	}
	return nil
}

type nativeInspect struct {
	engine.Container
	Config struct {
		Image, User     string
		Env             []string
		Labels          map[string]string
		Entrypoint, Cmd []string
		Healthcheck     struct{ Test []string }
	}
	HostConfig struct {
		NetworkMode, CgroupnsMode                                     string
		CgroupParent, UTSMode                                         string
		GroupAdd, VolumesFrom, Links, ExtraHosts                      []string
		AutoRemove, PublishAllPorts                                   bool
		PidMode, IpcMode, UsernsMode                                  string
		DeviceCgroupRules                                             []string
		DeviceRequests                                                []json.RawMessage
		Privileged, ReadonlyRootfs                                    bool
		CapAdd, CapDrop, SecurityOpt                                  []string
		Binds                                                         []string
		PortBindings                                                  map[string]any
		Tmpfs                                                         map[string]string
		Memory, NanoCpus, PidsLimit                                   int64
		MemorySwap, MemoryReservation, CPUQuota, CPUPeriod, CPUShares int64
		CpusetCpus, CpusetMems                                        string
		RestartPolicy                                                 struct{ Name string }
		Devices                                                       []json.RawMessage
	}
	State struct {
		Running    bool
		Restarting bool
		OOMKilled  bool
		ExitCode   int
		Status     string
		Health     struct{ Status string }
	}
}

func NativeRuntimeDeviceRules() []string {
	return []string{"c 10:237 rwm", "b 7:* rwm"}
}

func verifyManagerCapabilities(got []string) bool {
	want := sandbox.ManagerCapabilities()
	if len(got) != len(want) {
		return false
	}
	seen := map[string]bool{}
	for _, c := range got {
		c = strings.TrimPrefix(strings.ToUpper(c), "CAP_")
		if seen[c] {
			return false
		}
		seen[c] = true
	}
	for _, c := range want {
		if !seen[c] {
			return false
		}
	}
	return true
}

func verifyNativeContainer(v nativeInspect, id, name, volume, source string, control ...string) error {
	return verifyNativeContainerPolicy(v, id, name, volume, source, false, control...)
}

func verifyNativeContainerPolicy(v nativeInspect, id, name, volume, source string, retiring bool, control ...string) error {
	return verifyNativeContainerArtifactPolicy(v, id, name, volume, source, retiring, nil, control...)
}

func verifyNativeContainerArtifactPolicy(v nativeInspect, id, name, volume, source string, retiring bool, expected []engine.Mount, control ...string) error {
	if len(control) > 2 {
		return errors.New("P2_CONTROL_MOUNT_INVALID")
	}
	if !fullNativeID.MatchString(v.ID) || !fullNativeImage.MatchString(v.Image) || v.Name != "/"+name || !ownsNative(v.Config.Labels, id) || v.Config.Labels["org.nelvi.native.p2-source"] != source {
		return errors.New("P2_CONTAINER_OWNERSHIP_MISMATCH")
	}
	if v.Config.Image != v.Image || (v.Config.User != "" && v.Config.User != "0") || strings.Join(v.Config.Entrypoint, "\x00") != "/bin/bash\x00/usr/local/bin/nelvi-native-system-start" || len(v.Config.Cmd) != 0 || strings.Join(v.Config.Healthcheck.Test, "\x00") != "CMD-SHELL\x00test -f /run/nelvi-native-ready" {
		return errors.New("P2_ENTRYPOINT_MISMATCH")
	}
	data, runMount, controlMount, gatewayMount := 0, 0, 0, 0
	seen := map[string]bool{}
	for _, m := range v.Mounts {
		switch {
		case m.Type == "volume" && m.Name == volume && m.Destination == nativeRoot && m.RW:
			data++
		case len(control) >= 1 && m.Type == "volume" && m.Name == control[0] && m.Destination == "/run/nelvi-native-control" && m.RW:
			controlMount++
		case len(control) == 2 && m.Type == "volume" && m.Name == control[1] && m.Destination == "/run/nelvi-native-gateway" && !m.RW:
			gatewayMount++
		case m.Type == "tmpfs" && m.Destination == "/run" && m.RW:
			runMount++
		default:
			if !slices.Contains(expected, m) || seen[m.Destination] {
				return errors.New("P2_MOUNT_MISMATCH")
			}
			seen[m.Destination] = true
		}
	}
	if len(seen) != len(expected) || data != 1 || runMount > 1 || controlMount+gatewayMount != len(control) || controlMount > 1 || gatewayMount > 1 {
		return errors.New("P2_MOUNT_INVENTORY_MISMATCH")
	}
	h := v.HostConfig
	securityOK := engine.VerifySeccompOptions(h.SecurityOpt, sandbox.ManagerSeccomp())
	if retiring && !v.State.Running && v.State.Status == "created" {
		securityOK = engine.VerifyRetiringSeccompOptions(h.SecurityOpt, sandbox.ManagerSeccomp())
		if normalizePreviousNativeResources(&v) {
			h = v.HostConfig
		}
	}
	var mismatches []string
	for _, field := range []struct {
		name  string
		valid bool
	}{
		{"network", h.NetworkMode == "none" && len(h.PortBindings) == 0},
		{"namespaces", h.CgroupnsMode == "private" && (h.PidMode == "" || h.PidMode == "private") && h.IpcMode == "private" && h.UsernsMode == ""},
		{"privilege", !h.Privileged && verifyManagerCapabilities(h.CapAdd) && len(h.CapDrop) == 1 && strings.EqualFold(h.CapDrop[0], "ALL")},
		{"rootfs", h.ReadonlyRootfs && len(h.Binds) == 0},
		{"devices", len(h.Devices) == 0 && len(h.DeviceRequests) == 0 && slices.Equal(h.DeviceCgroupRules, NativeRuntimeDeviceRules())},
		{"seccomp", securityOK},
		{"parent-resources", runtimeParentResourcesUncapped(v)},
		{"restart", h.RestartPolicy.Name == "no" || h.RestartPolicy.Name == "unless-stopped"},
		{"tmpfs", len(h.Tmpfs) == 1 && h.Tmpfs["/run"] == "rw,nosuid,nodev,noexec,mode=0700"},
	} {
		if !field.valid {
			mismatches = append(mismatches, field.name)
		}
	}
	if len(mismatches) != 0 {
		return fmt.Errorf("P2_CONTAINER_POLICY_MISMATCH (%s)", strings.Join(mismatches, ","))
	}
	return nil
}

// PrepareNative creates the isolated P2 system container only by explicit DEV
// request. No active v1 change or Compose service before P11. Failed objects
// are retained for diagnosis. Existing resources are never deleted or replaced.
func PrepareNative(ctx context.Context, reg instances.Registry, cli engine.Client, inst instances.Instance, expected string, confirm bool) (NativePreparation, error) {
	out := NativePreparation{Instance: inst.ID, Volume: "nelvi-native-runtime-v2-" + inst.ID}
	name := out.Volume
	if !confirm || expected == "" {
		return out, errors.New("P2_REQUIRES_EXPLICIT_DEV_CONFIRMATION_AND_DAEMON")
	}
	check := func() error {
		locked, e := reg.Locked(inst.ID)
		if e != nil {
			return e
		}
		if locked {
			return errors.New("INSTANCE_UPDATE_LOCKED")
		}
		fresh, e := reg.Read(inst.ID)
		if e != nil {
			return e
		}
		own, e := cli.Audit(ctx, reg.Home, fresh, true)
		if e != nil {
			return e
		}
		if own.DaemonID != expected {
			return errors.New("P2_DAEMON_CHANGED")
		}
		return nil
	}
	if err := check(); err != nil {
		return out, err
	}
	out.Daemon = expected
	run := func(args ...string) (string, error) {
		if e := check(); e != nil {
			return "", e
		}
		return cli.Run(ctx, args...)
	}
	archive, source, err := nativeBuildContext()
	if err != nil {
		return out, err
	}
	out.Source = source
	list, err := run("ps", "-a", "--no-trunc", "--filter", "label=org.nelvi.component="+nativeComponent, "--format", "{{.ID}}")
	if err != nil {
		return out, err
	}
	byName, err := run("ps", "-a", "--no-trunc", "--filter", "name=^/"+name+"$", "--format", "{{.ID}}")
	if err != nil {
		return out, err
	}
	ids := strings.Fields(list)
	if len(ids) > 1 || strings.TrimSpace(list) != strings.TrimSpace(byName) {
		return out, errors.New("P2_DUPLICATE_OR_FOREIGN_CONTAINER")
	}
	inspect := func(cid string) (nativeInspect, error) {
		var v []nativeInspect
		s, e := run("inspect", cid)
		if e != nil {
			return nativeInspect{}, e
		}
		if json.Unmarshal([]byte(s), &v) != nil || len(v) != 1 {
			return nativeInspect{}, errors.New("P2_INSPECT_INVALID")
		}
		if e = verifyNativeContainer(v[0], inst.ID, name, out.Volume, source); e != nil {
			return nativeInspect{}, e
		}
		return v[0], nil
	}
	volumes, err := run("volume", "ls", "--filter", "name="+out.Volume, "--format", "{{.Name}}")
	if err != nil {
		return out, err
	}
	exists := false
	for _, v := range strings.Fields(volumes) {
		if v == out.Volume {
			exists = true
		}
	}
	if !exists {
		if len(ids) != 0 {
			return out, errors.New("P2_CONTAINER_WITHOUT_VOLUME")
		}
		got, e := run("volume", "create", "--driver", "local", "--label", "org.nelvi.instance="+inst.ID, "--label", "org.nelvi.managed=true", "--label", "org.nelvi.component="+nativeComponent, "--label", "org.nelvi.native.runtime-contract="+nativeContract, out.Volume)
		if e != nil {
			return out, e
		}
		if got != out.Volume {
			return out, errors.New("P2_VOLUME_CREATE_IDENTITY")
		}
	}
	verifyVolume := func() error {
		s, e := run("volume", "inspect", out.Volume)
		if e != nil {
			return e
		}
		var v []nativeVolume
		if json.Unmarshal([]byte(s), &v) != nil || len(v) != 1 {
			return errors.New("P2_VOLUME_INSPECT_INVALID")
		}
		if e = verifyNativeVolume(v[0], out.Volume, inst.ID); e != nil {
			return e
		}
		users, e := run("ps", "-a", "--no-trunc", "--filter", "volume="+out.Volume, "--format", "{{.ID}}")
		if e != nil {
			return e
		}
		for _, user := range strings.Fields(users) {
			if len(ids) != 1 || user != ids[0] {
				return errors.New("P2_VOLUME_SHARED_WITH_OTHER_CONTAINER")
			}
		}
		return nil
	}
	if err = verifyVolume(); err != nil {
		return out, err
	}
	if len(ids) == 0 {
		var b bytes.Buffer
		if err = check(); err != nil {
			return out, err
		}
		if err = cli.Stream(ctx, 20*time.Minute, bytes.NewReader(archive), &b, 1<<20, "build", "--quiet", "--build-arg", "NELVI_P2_SOURCE="+source, "-"); err != nil {
			return out, fmt.Errorf("P2_IMAGE_BUILD: %w", err)
		}
		out.Image = strings.TrimSpace(b.String())
		if !fullNativeImage.MatchString(out.Image) {
			return out, errors.New("P2_IMAGE_IDENTITY_INVALID")
		}
		if err = verifyVolume(); err != nil {
			return out, err
		}
		args := nativeRuntimeCreateArgs(inst.ID, name, out.Volume, source, out.Image, "")
		out.Container, err = run(args...)
		if err != nil {
			return out, err
		}
		if !fullNativeID.MatchString(out.Container) {
			return out, errors.New("P2_CREATE_IDENTITY_INVALID")
		}
	} else {
		out.Container = ids[0]
	}
	v, err := inspect(out.Container)
	if err != nil {
		return out, err
	}
	if out.Image != "" && v.Image != out.Image {
		return out, errors.New("P2_IMAGE_CHANGED")
	}
	out.Image = v.Image
	out.Container = v.ID
	ids = []string{out.Container}
	if err = verifyVolume(); err != nil {
		return out, err
	}
	imageInfo, err := run("image", "inspect", "--format", "{{json .Config.Labels}}", out.Image)
	if err != nil {
		return out, err
	}
	var imageLabels map[string]string
	if json.Unmarshal([]byte(imageInfo), &imageLabels) != nil || imageLabels["org.nelvi.component"] != nativeComponent || imageLabels["org.nelvi.native.runtime-contract"] != nativeContract || imageLabels["org.nelvi.native.p2-source"] != source {
		return out, errors.New("P2_IMAGE_LABEL_MISMATCH")
	}
	if !v.State.Running {
		if _, err = run("start", out.Container); err != nil {
			return out, err
		}
	}
	deadline := time.Now().Add(40 * time.Second)
	for {
		v, err = inspect(out.Container)
		if err != nil {
			return out, err
		}
		if v.Image != out.Image {
			return out, errors.New("P2_IMAGE_CHANGED")
		}
		if v.State.Running && v.State.Health.Status == "healthy" {
			out.StorageReady = true
			out.ManagerReady = true
			return out, nil
		}
		if !v.State.Running || v.State.Health.Status == "unhealthy" || time.Now().After(deadline) {
			return out, errors.New("P2_STORAGE_PREFLIGHT_FAILED_OR_TIMEOUT; inspect owned container logs")
		}
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// NativeBuildContext supplies the exact manager context to the DEV image
// preparation path. It does not create or activate a runtime container.
func NativeBuildContext() ([]byte, string, error) { return nativeBuildContext() }

// The P2 and P11 runtime candidate share one container policy and verifier.
// This is the existing DEV budget, not the final product runtime budget.
func nativeRuntimeCreateArgs(id, name, volume, source, image, control string, gateway ...string) []string {
	args := []string{"create", "--name", name, "--label", "org.nelvi.instance=" + id, "--label", "org.nelvi.managed=true", "--label", "org.nelvi.component=" + nativeComponent, "--label", "org.nelvi.native.runtime-contract=" + nativeContract, "--label", "org.nelvi.native.p2-source=" + source, "--network", "none", "--cgroupns", "private", "--read-only", "--cap-drop", "ALL", "--ipc", "private"}
	for _, cap := range sandbox.ManagerCapabilities() {
		args = append(args, "--cap-add", cap)
	}
	for _, rule := range NativeRuntimeDeviceRules() {
		args = append(args, "--device-cgroup-rule", rule)
	}
	args = append(args, engine.SeccompCreateArgs(sandbox.ManagerSeccomp())...)
	args = append(args, "--tmpfs", "/run:rw,nosuid,nodev,noexec,mode=0700", "--mount", "type=volume,source="+volume+",target="+nativeRoot+",volume-nocopy", "--pids-limit", "-1", "--restart", "no")
	if control != "" {
		for i := range args {
			if args[i] == "--restart" {
				args[i+1] = "unless-stopped"
			}
		}
		args = append(args, "--mount", "type=volume,source="+control+",target=/run/nelvi-native-control,volume-nocopy")
	}
	if len(gateway) == 1 && gateway[0] != "" {
		args = append(args, "--mount", "type=volume,source="+gateway[0]+",target=/run/nelvi-native-gateway,readonly,volume-nocopy")
	}
	return append(args, image)
}

// Production release mounts are read-only and use the same DinD paths as
// the existing gateway and controller. A pre-cutover probe instead receives
// the exact target bin directory (no active-release pointer or other release).
func nativeRuntimeArtifactMounts(id, probeRelease string) []engine.Mount {
	const base = "/opt/nelvi/host/shared/releases"
	if probeRelease != "" {
		return []engine.Mount{{Type: "bind", Source: base + "/" + probeRelease + "/bin", Destination: "/nelvi/native-artifacts"}}
	}
	return []engine.Mount{
		{Type: "bind", Source: base, Destination: "/nelvi/releases"},
		{Type: "bind", Source: "/opt/nelvi/host/instances/" + id + "/runtime", Destination: "/nelvi/instance/runtime"},
	}
}

func nativeRuntimeAddArtifactArgs(args []string, mounts []engine.Mount) []string {
	image := args[len(args)-1]
	args = args[:len(args)-1]
	for _, m := range mounts {
		args = append(args, "--mount", "type=bind,source="+m.Source+",target="+m.Destination+",readonly")
	}
	return append(args, image)
}

func NativeRuntimeArtifactArgs(id, name, volume, source, image, control string, gateway ...string) []string {
	return nativeRuntimeAddArtifactArgs(nativeRuntimeCreateArgs(id, name, volume, source, image, control, gateway...), nativeRuntimeArtifactMounts(id, ""))
}

func VerifyNativeRuntimeArtifact(raw, id, name, volume, source, image, control string, imageEnv []string, lifecycle bool, gateway ...string) (string, error) {
	return verifyNativeRuntimeCandidateWithMounts(raw, id, name, volume, source, image, control, imageEnv, false, lifecycle, nativeRuntimeArtifactMounts(id, ""), gateway...)
}

// NativeRuntimeCandidateArgs is used only after P11 has independently verified
// the inner engine, exact image and owned persistent/transport volumes.
func NativeRuntimeCandidateArgs(id, name, volume, source, image, control string, gateway ...string) []string {
	return nativeRuntimeCreateArgs(id, name, volume, source, image, control, gateway...)
}

// VerifyNativeRuntimeCandidate does not start or accept a previously started
// workload. The exact image, mount contract and existing P2 policy are pinned.
func VerifyNativeRuntimeCandidate(raw, id, name, volume, source, image, control string, imageEnv []string, gateway ...string) (string, error) {
	return verifyNativeRuntimeCandidate(raw, id, name, volume, source, image, control, imageEnv, false, false, gateway...)
}

// VerifyRetiringNativeRuntimeCandidate is confined to journal-pinned stopped writers.
func VerifyRetiringNativeRuntimeCandidate(raw, id, name, volume, source, image, control string, imageEnv []string, gateway ...string) (string, error) {
	return verifyNativeRuntimeCandidate(raw, id, name, volume, source, image, control, imageEnv, true, false, gateway...)
}

func verifyNativeRuntimeCandidate(raw, id, name, volume, source, image, control string, imageEnv []string, retiring, lifecycle bool, gateway ...string) (string, error) {
	return verifyNativeRuntimeCandidateWithMounts(raw, id, name, volume, source, image, control, imageEnv, retiring, lifecycle, nil, gateway...)
}

func verifyNativeRuntimeCandidateWithMounts(raw, id, name, volume, source, image, control string, imageEnv []string, retiring, lifecycle bool, mounts []engine.Mount, gateway ...string) (string, error) {
	var rows []nativeInspect
	if json.Unmarshal([]byte(raw), &rows) != nil || len(rows) != 1 || control == "" {
		return "", errors.New("P11_RUNTIME_INSPECT_INVALID")
	}
	v := rows[0]
	if err := verifyNativeContainerArtifactPolicy(v, id, name, volume, source, retiring, mounts, append([]string{control}, gateway...)...); err != nil {
		return "", err
	}
	h := v.HostConfig
	if ((!lifecycle && (v.State.Running || v.State.Status != "created")) || (lifecycle && (!validNativeWriterState(v.State.Running, v.State.Status) || h.RestartPolicy.Name != "unless-stopped"))) || v.Image != image || !slices.Equal(v.Config.Env, imageEnv) || h.AutoRemove || h.PublishAllPorts || h.CgroupParent != "" || h.UTSMode != "" || len(h.GroupAdd)+len(h.VolumesFrom)+len(h.Links)+len(h.ExtraHosts) != 0 {
		return "", errors.New("P11_RUNTIME_CANDIDATE_CHANGED")
	}
	return v.ID, nil
}

// VerifyNativeRuntimeWriter accepts only the pinned managed lifecycle topology.
// Staging and legacy retirement retain the stricter never-started verifier.
func VerifyNativeRuntimeWriter(raw, id, name, volume, source, image, control string, imageEnv []string, gateway ...string) (string, error) {
	return verifyNativeRuntimeCandidate(raw, id, name, volume, source, image, control, imageEnv, false, true, gateway...)
}

// Only an independently pinned previous writer may be stopped/retired with
// this verifier. It accepts exactly the prior release policy, then performs
// every current identity, lifecycle and resource check on the same evidence.
func VerifyPreDiskQuotaNativeRuntimeRetirement(raw, id, name, volume, source, image, control string, imageEnv []string, active bool, gateway ...string) (string, error) {
	var rows []nativeInspect
	if json.Unmarshal([]byte(raw), &rows) != nil || len(rows) != 1 || len(rows[0].HostConfig.DeviceCgroupRules) != 0 || !engine.VerifySeccompOptions(rows[0].HostConfig.SecurityOpt, sandbox.ManagerPreDiskQuotaSeccomp()) {
		return "", errors.New("P2_CONTAINER_POLICY_MISMATCH")
	}
	// This normalization is confined to in-memory proof of the exact old
	// policy; it neither changes Docker configuration nor admits execution.
	rows[0].HostConfig.SecurityOpt = []string{"no-new-privileges=true", "seccomp=" + string(sandbox.ManagerSeccomp())}
	rows[0].HostConfig.DeviceCgroupRules = NativeRuntimeDeviceRules()
	if !normalizePreviousNativeResources(&rows[0]) {
		return "", errors.New("P2_CONTAINER_POLICY_MISMATCH")
	}
	b, e := json.Marshal(rows)
	if e != nil {
		return "", e
	}
	return verifyNativeRuntimeCandidate(string(b), id, name, volume, source, image, control, imageEnv, false, active, gateway...)
}

func validNativeWriterState(running bool, status string) bool {
	// Restarting is observable identity evidence, not readiness. Accept it
	// only for the lifecycle verifier so a pinned failed writer can be stopped.
	return (running && (status == "running" || status == "restarting")) || (!running && (status == "created" || status == "exited"))
}

// VerifyPreLoopNativeRuntimeRetirement is only for the pinned 2612016 writer.
// Zero device rules must be proven before normalizing the evidence. Never
// use this verifier for readiness or admission of a new runtime.
func VerifyPreLoopNativeRuntimeRetirement(raw, id, name, volume, source, image, control string, imageEnv []string, active bool, gateway ...string) (string, error) {
	var rows []nativeInspect
	if json.Unmarshal([]byte(raw), &rows) != nil || len(rows) != 1 || len(rows[0].HostConfig.DeviceCgroupRules) != 0 || !engine.VerifySeccompOptions(rows[0].HostConfig.SecurityOpt, sandbox.ManagerSeccomp()) {
		return "", errors.New("P2_CONTAINER_POLICY_MISMATCH")
	}
	rows[0].HostConfig.DeviceCgroupRules = NativeRuntimeDeviceRules()
	if !normalizePreviousNativeResources(&rows[0]) {
		return "", errors.New("P2_CONTAINER_POLICY_MISMATCH")
	}
	b, e := json.Marshal(rows)
	if e != nil {
		return "", e
	}
	return verifyNativeRuntimeCandidate(string(b), id, name, volume, source, image, control, imageEnv, false, active, gateway...)
}

// The runtime is the delegation boundary, not a workload. Docker must not
// install a second aggregate resource ceiling over independently limited leaves.
func runtimeParentResourcesUncapped(v nativeInspect) bool {
	h := v.HostConfig
	return h.Memory == 0 && (h.MemorySwap == 0 || h.MemorySwap == -1) && h.MemoryReservation == 0 && h.NanoCpus == 0 && h.CPUQuota == 0 && h.CPUPeriod == 0 && h.CPUShares == 0 && h.CpusetCpus == "" && h.CpusetMems == "" && (h.PidsLimit == -1 || h.PidsLimit == 0)
}

// Only the exact historical ceiling is accepted for retirement of a pinned
// previous writer. No new runtime or readiness path uses this normalization.
func normalizePreviousNativeResources(v *nativeInspect) bool {
	h := &v.HostConfig
	if h.Memory != 512<<20 || h.NanoCpus != 1000000000 || h.PidsLimit != 128 || h.MemoryReservation != 0 || (h.MemorySwap != 0 && h.MemorySwap != 1024<<20 && h.MemorySwap != -1) || h.CPUQuota != 0 || h.CPUPeriod != 0 || h.CPUShares != 0 || h.CpusetCpus != "" || h.CpusetMems != "" {
		return false
	}
	h.Memory, h.NanoCpus, h.PidsLimit, h.MemorySwap = 0, 0, -1, 0
	return true
}

// VerifyPreResourceNativeRuntimeRetirement is restricted by its callers to
// independently pinned previous release writers being replaced, never started.
func VerifyPreResourceNativeRuntimeRetirement(raw, id, name, volume, source, image, control string, imageEnv []string, active bool, gateway ...string) (string, error) {
	var rows []nativeInspect
	if json.Unmarshal([]byte(raw), &rows) != nil || len(rows) != 1 || !normalizePreviousNativeResources(&rows[0]) {
		return "", errors.New("P2_CONTAINER_POLICY_MISMATCH")
	}
	b, e := json.Marshal(rows)
	if e != nil {
		return "", e
	}
	return verifyNativeRuntimeCandidate(string(b), id, name, volume, source, image, control, imageEnv, false, active, gateway...)
}

func PreResourceNativeRuntimeRelease(release string) bool {
	switch release {
	case "26.12.0.2612017", "26.12.0.2612018", "26.12.0.2612019":
		return true
	default:
		return false
	}
}

// The system container can predate the current source release by many Lab
// rebuilds. Recognize the documented pre-quota era, not just its last build.
// This only selects the exact existing retirement verifier; it never changes
// the policy required for creation, admission or a new candidate.
func PreDiskQuotaNativeRuntimeRelease(release string) bool {
	for _, era := range []struct {
		prefix      string
		first, last int
	}{
		{"26.11.0.261128", 4, 13},
		{"26.11.0.261129", 1, 12},
		{"26.11.0.261130", 1, 6},
		{"26.12.0.261201", 1, 5},
	} {
		if suffix, ok := strings.CutPrefix(release, era.prefix); ok {
			n, err := strconv.Atoi(suffix)
			return err == nil && strconv.Itoa(n) == suffix && n >= era.first && n <= era.last
		}
	}
	return false
}
