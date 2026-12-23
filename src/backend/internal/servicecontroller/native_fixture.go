package servicecontroller

// Development-only native session adapter. The canonical session is owned by
// Core's runtimeprovider registry; Docker labels bind the physical process.
import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"nelvi/internal/nar"
	"nelvi/internal/runtimeprovider"
)

const nativeFixtureComponent = "native-session-fixture"
const nativeNetworkLabel = "org.nelvi.native.network"
const nativeFixtureApp = "org.nelvi.dev.native-fixture"

var nativeSessionID = regexp.MustCompile(`^session-[a-f0-9]{24}$`)

func (c *DockerController) nativeReady(ctx context.Context) error {
	if (!validNativeImageID(c.cfg.NativeFixtureImageID) && len(c.cfg.NativeImageApprovals) == 0 && !(c.nativeImageProviderEnabled() && c.cfg.NativeImageApproval != nil)) || c.cfg.ExpectedDaemonID == "" || !c.cfg.RequireExpectedDaemon {
		return errors.New("native fixture disabled or daemon/image identity not pinned")
	}
	_, err := c.RuntimeReadiness(ctx)
	return err
}
func (c *DockerController) nativeName(id string) string {
	h := sha256.Sum256([]byte(c.cfg.CoreInstanceID))
	return fmt.Sprintf("nelvi-native-%x-%s", h[:8], id)
}

type nativeMountInspection struct {
	Type, Destination, Name, Driver string
	RW                              bool
}

type nativeInspection struct {
	ID     string `json:"Id"`
	Image  string
	Name   string
	Config struct {
		Labels               map[string]string
		User                 string
		Entrypoint, Cmd, Env []string
	}
	State struct {
		Running, Paused bool
		OOMKilled       bool
		ExitCode        int
		Status          string
	}
	HostConfig struct {
		NetworkMode                                string
		Privileged, ReadonlyRootfs                 bool
		CapDrop, CapAdd, SecurityOpt               []string
		Memory, NanoCpus, PidsLimit                int64
		MemorySwap, ShmSize                        int64
		PidMode, IpcMode, UTSMode, CgroupnsMode    string
		Devices, DeviceRequests, DeviceCgroupRules []json.RawMessage
		Mounts                                     []json.RawMessage
		Tmpfs                                      map[string]string
		PublishAllPorts                            bool
		PortBindings                               map[string]any
		Binds                                      []string
	}
	Mounts          []nativeMountInspection
	NetworkSettings struct{ Networks map[string]any }
}

func (c *DockerController) nativeInspect(ctx context.Context, id string) (*nativeInspection, error) {
	if !nativeSessionID.MatchString(id) {
		return nil, errors.New("invalid native session ID")
	}
	name := c.nativeName(id)
	raw, err := c.runner.Run(ctx, c.cfg.TempDir, "ps", "-aq", "--no-trunc", "--filter", "name=^/"+name+"$")
	if err != nil {
		return nil, err
	}
	ids := strings.Fields(string(raw))
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) != 1 || !containerIDPattern.MatchString(ids[0]) {
		return nil, errors.New("ambiguous native session identity")
	}
	raw, err = c.runner.Run(ctx, c.cfg.TempDir, "container", "inspect", ids[0])
	if err != nil {
		return nil, err
	}
	var found []nativeInspection
	if json.Unmarshal(raw, &found) != nil || len(found) != 1 {
		return nil, errors.New("invalid native inspection")
	}
	n := found[0]
	l := n.Config.Labels
	if n.ID != ids[0] || n.Name != "/"+name || l[managedLabel] != "true" || l[coreInstanceLabel] != c.cfg.CoreInstanceID || l[instanceIDLabel] != id || !contextIDPattern.MatchString(l[userIDLabel]) || !contextIDPattern.MatchString(l[organizationIDLabel]) {
		return nil, errors.New("native container ownership mismatch")
	}
	profile := ""
	cpu, memory, pids := int64(1000000000), int64(1024*1024*1024), int64(256)
	switch l[componentLabel] {
	case nativeFixtureComponent:
		if !validNativeImageID(c.cfg.NativeFixtureImageID) || n.Image != c.cfg.NativeFixtureImageID || l[serviceIDLabel] != nativeFixtureApp {
			return nil, errors.New("native fixture identity mismatch")
		}
	case nativeInstalledComponent:
		if !nar.ValidIdentifier(l[serviceIDLabel]) || l[serviceIDLabel] == nativeFixtureApp || !containerIDPattern.MatchString(l[nativeArtifactLabel]) || !validNativeImageID(n.Image) || c.nativeImagePin(ctx, l[nativeImageLabel]) != n.Image {
			return nil, errors.New("installed native identity mismatch")
		}
		cpuMilli, e1 := strconv.ParseUint(l[nativeCPUlabel], 10, 64)
		memoryMiB, e2 := strconv.ParseUint(l[nativeMemoryLabel], 10, 64)
		pidCount, e3 := strconv.ParseUint(l[nativePIDsLabel], 10, 64)
		spec := nar.NativeAppSpec{Image: l[nativeImageLabel], CPUMilli: cpuMilli, MemoryMiB: memoryMiB, PIDs: pidCount, Network: "none", Persistence: "none"}
		if e1 != nil || e2 != nil || e3 != nil || spec.Validate() != nil {
			return nil, errors.New("installed native resource identity mismatch")
		}
		cpu, memory, pids = int64(cpuMilli)*1000000, int64(memoryMiB)*1048576, int64(pidCount)
		profile = l[nativeProfileLabel]
		if profile != "" {
			if err := c.inspectNativeProfile(ctx, profile, l[organizationIDLabel], l[userIDLabel], l[serviceIDLabel]); err != nil {
				return nil, err
			}
		}
	default:
		return nil, errors.New("native container component mismatch")
	}
	h := n.HostConfig
	if h.NetworkMode != "none" || h.Privileged || !h.ReadonlyRootfs || n.Config.User != "65532:65532" || len(h.Binds) != 0 || len(h.PortBindings) != 0 || len(h.CapAdd) != 0 || !containsNative(h.CapDrop, "ALL") || !containsNative(h.SecurityOpt, "no-new-privileges:true") || h.Memory != memory || h.NanoCpus != cpu || h.PidsLimit != pids {
		return nil, errors.New("native container security configuration mismatch")
	}
	if l[componentLabel] == nativeInstalledComponent {
		if h.MemorySwap != memory || h.ShmSize != 128<<20 || h.PidMode != "" || h.IpcMode != "private" || h.UTSMode != "" || h.CgroupnsMode != "private" || h.PublishAllPorts || len(h.Devices)+len(h.DeviceRequests)+len(h.DeviceCgroupRules) != 0 || len(h.SecurityOpt) != 1 || len(h.Tmpfs) != 1 || h.Tmpfs["/tmp"] != "rw,nosuid,nodev,size=128m,mode=1777" || len(n.Config.Entrypoint) != 1 || n.Config.Entrypoint[0] != "/usr/local/bin/nelvi-native-start" || len(n.Config.Cmd) != 0 {
			return nil, errors.New("installed native container isolation mismatch")
		}
	}
	if l[componentLabel] == nativeInstalledComponent {
		if profile == "" && len(h.Mounts) != 0 || profile != "" && (len(h.Mounts) != 1 || !nativeProfileMountMatches(h.Mounts[0], profile) || !containsNative(n.Config.Env, "NELVI_NATIVE_PROFILE=1")) {
			return nil, errors.New("native profile mount configuration mismatch")
		}
	}
	for k := range n.NetworkSettings.Networks {
		if k != "none" {
			return nil, errors.New("unexpected native network")
		}
	}
	profileMounts := 0
	for _, m := range n.Mounts {
		if m.Type == "tmpfs" && m.Destination == "/tmp" {
			continue
		}
		if profile != "" && m.Type == "volume" && m.Destination == nativeProfilePath && m.Name == profile && m.Driver == "local" && m.RW {
			profileMounts++
			continue
		}
		return nil, errors.New("unexpected native mount")
	}
	if profile != "" && profileMounts != 1 {
		return nil, errors.New("native profile mount missing or duplicated")
	}
	return &n, nil
}
func containsNative(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}
func (c *DockerController) NativeFixtureCreate(ctx context.Context, s runtimeprovider.Session) (_ runtimeprovider.ProviderResponse, resultErr error) {
	if c.cfg.NativeV2 != nil {
		return c.nativeV2Create(ctx, s)
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if err := c.lockNativeOperation(ctx); err != nil {
		return runtimeprovider.ProviderResponse{}, err
	}
	defer c.mu.Unlock()
	var out runtimeprovider.ProviderResponse
	if !nativeSessionID.MatchString(s.ID) || s.RuntimeKind != "native-linux" || s.State != runtimeprovider.SessionPending || !contextIDPattern.MatchString(s.UserID) || !contextIDPattern.MatchString(s.OrganizationID) {
		return out, errors.New("invalid native fixture session")
	}
	installed := s.Native != nil
	image, component := c.cfg.NativeFixtureImageID, nativeFixtureComponent
	if installed {
		if err := c.authorizeNativeLifecycle(ctx, s.ID, "create", &s, nil); err != nil {
			return out, err
		}
		var err error
		image, err = c.prepareInstalledNative(ctx, s)
		if err != nil {
			return out, err
		}
		component = nativeInstalledComponent
	} else if s.AppID != nativeFixtureApp || !validNativeImageID(image) {
		return out, errors.New("native fixture disabled or invalid")
	}
	if err := c.nativeReady(ctx); err != nil {
		return out, err
	}
	n, err := c.nativeInspect(ctx, s.ID)
	if err != nil {
		return out, err
	}
	if n != nil {
		return out, errors.New("native fixture session already exists")
	}
	raw, err := c.runner.Run(ctx, c.cfg.TempDir, "ps", "-aq", "--no-trunc", "--filter", "label="+managedLabel+"=true", "--filter", "label="+coreInstanceLabel+"="+c.cfg.CoreInstanceID, "--filter", "label="+componentLabel+"="+component)
	if err != nil {
		return out, err
	}
	if len(strings.Fields(string(raw))) >= 4 {
		return out, errors.New("native fixture session limit reached")
	}
	if !installed {
		raw, err = c.runner.Run(ctx, c.cfg.TempDir, "image", "inspect", image)
		if err != nil {
			return out, errors.New("native fixture image not prepared")
		}
		var images []struct {
			ID     string `json:"Id"`
			Config struct{ Labels map[string]string }
		}
		if json.Unmarshal(raw, &images) != nil || len(images) != 1 || images[0].ID != c.cfg.NativeFixtureImageID || images[0].Config.Labels[componentLabel] != "native-runtime-fixture" {
			return out, errors.New("native fixture image identity mismatch")
		}
	}
	args := []string{"create", "--pull=never", "--name", c.nativeName(s.ID), "--network", "none", "--read-only", "--user", "65532:65532", "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true", "--shm-size", "128m", "--tmpfs", "/tmp:rw,nosuid,nodev,size=128m,mode=1777", "--label", managedLabel + "=true", "--label", coreInstanceLabel + "=" + c.cfg.CoreInstanceID, "--label", componentLabel + "=" + component, "--label", instanceIDLabel + "=" + s.ID, "--label", serviceIDLabel + "=" + s.AppID, "--label", userIDLabel + "=" + s.UserID, "--label", organizationIDLabel + "=" + s.OrganizationID}
	if installed {
		spec := s.Native.Spec
		args = append(args, "--label", nativeNetworkLabel+"="+spec.Network)
		if spec.Network == "public-internet" {
			args = append(args, "--env", "NELVI_NATIVE_EGRESS=1")
		} else {
			args = append(args, "--env", "NELVI_NATIVE_EGRESS=0")
		}
		if spec.Persistence == "user-profile" {
			profile, err := c.prepareNativeProfile(ctx, s.OrganizationID, s.UserID, s.AppID)
			if err != nil {
				return out, err
			}
			args = append(args, "--label", nativeProfileLabel+"="+profile, "--mount", "type=volume,source="+profile+",target="+nativeProfilePath, "--env", "NELVI_NATIVE_PROFILE=1")
		}
		args = append(args, installedNativeResourceArgs(spec)...)
		args = append(args, "--ipc", "private", "--cgroupns", "private", "--no-healthcheck", "--entrypoint", "/usr/local/bin/nelvi-native-start", "--label", nativeImageLabel+"="+spec.Image, "--label", nativeArtifactLabel+"="+s.Native.ArtifactSHA256, "--label", nativeCPUlabel+"="+strconv.FormatUint(spec.CPUMilli, 10), "--label", nativeMemoryLabel+"="+strconv.FormatUint(spec.MemoryMiB, 10), "--label", nativePIDsLabel+"="+strconv.FormatUint(spec.PIDs, 10))
	} else {
		args = append(args, "--pids-limit", "256", "--memory", "1g", "--memory-swap", "1g", "--cpus", "1")
	}
	args = append(args, image)
	// Docker can commit a create even if its response is lost. The installed
	// lab reconciles by the deterministic name and exact owner labels, never by
	// deleting an arbitrary ID from a failed response.
	if installed {
		committed := false
		defer func() {
			if !committed {
				clean, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := c.cleanupInstalledNative(clean, s.ID, &s); err != nil {
					resultErr = errors.Join(resultErr, errors.New("installed native cleanup not verified; operator reconciliation required"))
				}
			}
		}()
		return c.createNativeContainer(ctx, s, args, image, component, &committed)
	}
	return c.createNativeContainer(ctx, s, args, image, component, nil)
}

func (c *DockerController) createNativeContainer(ctx context.Context, s runtimeprovider.Session, args []string, image, component string, committed *bool) (runtimeprovider.ProviderResponse, error) {
	var out runtimeprovider.ProviderResponse
	installed := s.Native != nil
	raw, err := c.runner.Run(ctx, c.cfg.TempDir, args...)
	if err != nil {
		return out, err
	}
	id, err := parseCreatedContainerID(raw)
	if err != nil {
		return out, err
	}
	success := false
	defer func() {
		if !success && !installed {
			clean, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = c.runner.Run(clean, c.cfg.TempDir, "rm", "-f", id)
		}
	}()
	n, err := c.nativeInspect(ctx, s.ID)
	if err != nil {
		return out, err
	}
	if n == nil || n.ID != id || n.Config.Labels[userIDLabel] != s.UserID || n.Config.Labels[organizationIDLabel] != s.OrganizationID || n.Config.Labels[serviceIDLabel] != s.AppID || n.Image != image || n.Config.Labels[componentLabel] != component || (installed && (n.Config.Labels[nativeImageLabel] != s.Native.Spec.Image || n.Config.Labels[nativeArtifactLabel] != s.Native.ArtifactSHA256 || n.Config.Labels[nativeCPUlabel] != strconv.FormatUint(s.Native.Spec.CPUMilli, 10) || n.Config.Labels[nativeMemoryLabel] != strconv.FormatUint(s.Native.Spec.MemoryMiB, 10) || n.Config.Labels[nativePIDsLabel] != strconv.FormatUint(s.Native.Spec.PIDs, 10))) {
		return out, errors.New("created native session identity mismatch")
	}
	if installed {
		if n.Config.Labels[nativeNetworkLabel] != s.Native.Spec.Network {
			return out, errors.New("native network binding mismatch")
		}
		want := ""
		if s.Native.Spec.Persistence == "user-profile" {
			want = c.nativeProfileName(s.OrganizationID, s.UserID, s.AppID)
		}
		if n.Config.Labels[nativeProfileLabel] != want {
			return out, errors.New("native profile binding mismatch")
		}
	}
	if installed {
		// Once start has been issued, its outcome may be unknown. The durable
		// Core startup intent reconciles or cleans the exact container.
		*committed = true
	}
	if _, err = c.runner.Run(ctx, c.cfg.TempDir, "start", id); err != nil {
		return out, err
	}
	if installed {
		n, err = c.nativeInspect(ctx, s.ID)
		if err != nil || n == nil || !n.State.Running || n.State.Paused {
			return out, errors.New("native application process failed to start")
		}
		// The canonical Core session remains starting while the runtime initializes.
		// Do not spend the create RPC budget waiting for graphical readiness.
		success = true
		*committed = true
		return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionStarting, Attachment: map[string]any{"startupPhase": "graphics"}}, nil
	}
	// Ready only after the local WayVNC socket exists. No stream is exposed in S2/S3.
	for {
		if _, err = c.runner.Run(ctx, c.cfg.TempDir, "exec", id, "/usr/bin/test", "-S", "/tmp/nelvi-wayland/rfb.sock"); err == nil {
			if !installed || s.Native.Spec.Network != "public-internet" {
				break
			}
			if _, err = c.runner.Run(ctx, c.cfg.TempDir, "exec", id, "/usr/bin/test", "-S", "/tmp/nelvi-wayland/egress.sock"); err == nil {
				break
			}
		}
		select {
		case <-ctx.Done():
			return out, errors.New("native fixture startup timed out")
		case <-time.After(100 * time.Millisecond):
		}
	}
	n, err = c.nativeInspect(ctx, s.ID)
	if err != nil {
		return out, err
	}
	if n == nil || !n.State.Running || n.State.Paused {
		return out, errors.New("native fixture not running")
	}
	success = true
	if committed != nil {
		*committed = true
	}
	return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionRunning}, nil
}
func (c *DockerController) NativeFixtureAction(ctx context.Context, id string, req runtimeprovider.ActionRequest) (runtimeprovider.ProviderResponse, error) {
	if c.cfg.NativeV2 != nil {
		return c.nativeV2Action(ctx, id, req)
	}
	if req.Action == runtimeprovider.NativeEgressActivationAction {
		return c.activateNativeEgress(ctx, id, req)
	}
	if req.Action == runtimeprovider.NativeStartupStatusAction {
		return c.observeNativeStartup(ctx, id, req)
	}
	if (req.NativeSession != nil || req.NativeOrphan != nil) && (req.Action == runtimeprovider.NativeSessionStatusAction || req.Action == runtimeprovider.NativeResourceMetricsAction) {
		return runtimeprovider.ProviderResponse{}, errors.New("unexpected native status binding")
	}
	if (req.Action == runtimeprovider.NativeSessionStatusAction || req.Action == runtimeprovider.NativeResourceMetricsAction) && len(req.Payload) != 0 {
		return runtimeprovider.ProviderResponse{}, errors.New("native status does not accept payload")
	}
	if err := c.lockNativeOperation(ctx); err != nil {
		return runtimeprovider.ProviderResponse{}, err
	}
	defer c.mu.Unlock()
	bound := req.NativeSession != nil || req.NativeOrphan != nil
	mutating := req.Action != runtimeprovider.NativeSessionStatusAction && req.Action != runtimeprovider.NativeResourceMetricsAction
	if mutating && (bound || c.nativeImageProviderEnabled()) {
		if err := c.authorizeNativeLifecycle(ctx, id, req.Action, req.NativeSession, req.NativeOrphan); err != nil {
			return runtimeprovider.ProviderResponse{}, err
		}
	}
	if req.Action == "terminate" || req.Action == "suspend" {
		c.revokeNativeEgress(id)
	}
	var out runtimeprovider.ProviderResponse
	if err := c.nativeReady(ctx); err != nil {
		if req.Action == "terminate" && req.NativeOrphan == nil {
			if cleanErr := c.cleanupInstalledNative(ctx, id, req.NativeSession); cleanErr == nil {
				return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionTerminated}, nil
			}
		}
		return out, err
	}
	n, err := c.nativeInspect(ctx, id)
	if err != nil {
		if req.Action == "terminate" && req.NativeOrphan == nil {
			if cleanErr := c.cleanupInstalledNative(ctx, id, req.NativeSession); cleanErr == nil {
				return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionTerminated}, nil
			}
		}
		return out, err
	}
	if n == nil {
		if req.Action == runtimeprovider.NativeSessionStatusAction {
			return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionTerminated}, nil
		}
		if req.Action == "terminate" {
			out.State = runtimeprovider.SessionTerminated
			return out, nil
		}
		return out, errors.New("native fixture session not found")
	}
	if bound && !nativeInspectionMatchesBinding(n, id, req) {
		return out, errors.New("native action container binding mismatch")
	}
	switch req.Action {
	case runtimeprovider.NativeResourceMetricsAction:
		if n.Config.Labels[componentLabel] != nativeInstalledComponent {
			return out, errors.New("native metrics require installed session")
		}
		observation := runtimeprovider.ResourceObservation{ObservedAt: time.Now().UTC()}
		if n.State.Running {
			observation = c.observeContainerResources(ctx, n.ID)
		}
		out.ResourceObservation = &observation
	case runtimeprovider.NativeSessionStatusAction:
		out.State = runtimeprovider.SessionFailed
		if n.State.Running {
			out.State = runtimeprovider.SessionRunning
			if n.State.Paused {
				out.State = runtimeprovider.SessionSuspended
			}
		} else {
			c.logNativeRuntimeExit(ctx, n)
		}
	case "terminate":
		c.logNativeRuntimeExit(ctx, n)
		if _, err = c.runner.Run(ctx, c.cfg.TempDir, "rm", "-f", n.ID); err != nil {
			return out, err
		}
		n, err = c.nativeInspect(ctx, id)
		if err != nil || n != nil {
			return out, errors.New("native fixture removal not verified")
		}
		out.State = runtimeprovider.SessionTerminated
	case "resize":
		size, e := runtimeprovider.ParseNativeDisplaySize(req.Payload)
		if e != nil {
			return out, e
		}
		if !n.State.Running || n.State.Paused {
			return out, errors.New("native fixture is not running")
		}
		raw, e := c.runner.Run(ctx, c.cfg.TempDir, "exec", n.ID, "/usr/local/bin/nelvi-native-display", strconv.Itoa(size.Width), strconv.Itoa(size.Height))
		if e != nil {
			return out, e
		}
		if strings.TrimSpace(string(raw)) != fmt.Sprintf("%dx%d", size.Width, size.Height) {
			return out, errors.New("native resize not verified")
		}
		out.State = runtimeprovider.SessionRunning
	case "attach":
		if !n.State.Running || n.State.Paused {
			c.logNativeRuntimeExit(ctx, n)
			return out, errors.New("native fixture is not running")
		}
		out.State = runtimeprovider.SessionRunning
		out.Attachment = map[string]any{"transport": "rfb-websocket"}
		if n.Config.Labels[componentLabel] == nativeFixtureComponent {
			out.Attachment["developmentFixture"] = true
		}
	case "start", "suspend":
		if !n.State.Running {
			return out, errors.New("native fixture process exited")
		}
		wantPaused := req.Action == "suspend"
		if n.State.Paused != wantPaused {
			verb := "unpause"
			if wantPaused {
				verb = "pause"
			}
			if _, err = c.runner.Run(ctx, c.cfg.TempDir, verb, n.ID); err != nil {
				return out, err
			}
		}
		n, err = c.nativeInspect(ctx, id)
		if err != nil || n == nil || !n.State.Running || n.State.Paused != wantPaused {
			return out, errors.New("native fixture state not verified")
		}
		out.State = runtimeprovider.SessionRunning
		if wantPaused {
			out.State = runtimeprovider.SessionSuspended
		}
	default:
		return out, errors.New("native action unavailable (graphics transport not implemented)")
	}
	return out, nil
}
