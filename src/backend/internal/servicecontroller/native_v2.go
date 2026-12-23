package servicecontroller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"nelvi/internal/nar"
	"nelvi/internal/networkgateway"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/ws"
	"net/http"
	"strconv"
	"time"
)

// NativeV2Resolution comes from the trusted signed APK resolution, not from
// the browser, provider attachment data, an image name or an app argument.
// P9 supplies the canonical resolver; the local manager rechecks its digest.
type NativeV2Resolution struct {
	Revision          string
	Plan              json.RawMessage
	Args              []string
	ReadBPS, WriteBPS int64
}
type nativeV2Identity struct {
	ProviderID string `json:"providerId"`
	runtimeprovider.NativeContainerIdentity
}
type nativeV2Limits struct{ Memory, CPUQuota, CPUPeriod, Tasks, ReadBPS, WriteBPS int64 }
type nativeV2Execution struct {
	Identity          nativeV2Identity `json:"identity"`
	Revision          string           `json:"revision"`
	Plan              json.RawMessage  `json:"plan"`
	Args              []string         `json:"args"`
	Limits            nativeV2Limits   `json:"limits"`
	PersistentProfile bool             `json:"persistentProfile,omitempty"`
	PublicInternet    bool             `json:"publicInternet,omitempty"`
}
type nativeV2NetworkEvidence struct {
	Epoch     string `json:"epoch"`
	Namespace string `json:"namespace"`
	MappedUID uint32 `json:"mappedUid"`
	MappedGID uint32 `json:"mappedGid"`
}
type nativeV2GatewaySocketEvidence struct {
	Device uint64 `json:"device"`
	Inode  uint64 `json:"inode"`
}
type nativeV2Observation struct {
	GatewaySocket   *nativeV2GatewaySocketEvidence     `json:"gatewaySocket,omitempty"`
	GatewayAttached bool                               `json:"gatewayAttached,omitempty"`
	Network         *nativeV2NetworkEvidence           `json:"network,omitempty"`
	RawOutput       []byte                             `json:"rawOutput,omitempty"`
	RawAvailable    bool                               `json:"rawAvailable,omitempty"`
	Display         *runtimeprovider.NativeDisplaySize `json:"display,omitempty"`
	Found           bool                               `json:"found"`
	Identity        nativeV2Identity                   `json:"identity"`
	Status          struct {
		Binding                                struct{ Session, App, Revision string }
		Phase                                  string
		ProcessStarted, GraphicsReady          bool
		Exit                                   *struct{ Code, Signal int }
		Reason                                 string
		CleanupComplete, RecoveredAfterRestart bool
		Resources                              map[string]string
		Diagnostic                             *struct {
			ID, Stage, Component, Code string
			ObservedAt                 time.Time
		} `json:",omitempty"`
	} `json:"status"`
	Sample *struct {
		ObservedAt                                                            time.Time
		CPUUsageDeltaUsec, IntervalUsec, MemoryBytes, MemoryLimitBytes, Tasks uint64
	} `json:"sample,omitempty"`
}

// NativeUpdateStatus is the manager's compatibility result for the currently
// installed Native-Runtime-Containers, independent of Docker deployment.
type NativeUpdateStatus struct {
	Status               string `json:"status"`
	SessionRecordVersion int    `json:"sessionRecordVersion"`
}

type nativeV2Runtime interface {
	checkUpdate(context.Context) (NativeUpdateStatus, error)
	create(context.Context, nativeV2Execution) (nativeV2Observation, error)
	action(context.Context, string, string, *nativeV2Identity) (nativeV2Observation, error)
	resize(context.Context, string, nativeV2Identity, runtimeprovider.NativeDisplaySize) (nativeV2Observation, error)
	inventory(context.Context) ([]nativeV2Identity, error)
	graphics(context.Context, string) (io.ReadWriteCloser, error)
}

// This is an adapter to the existing native provider, not a second provider,
// registry, admission policy, or deployable mode. P11 supplies the verified
// transport mount and topology check. No configured adapter falls back to v1.
type NativeV2Adapter struct {
	verifyPolicy    func(context.Context) error
	migrateAPK      func(context.Context, string, nar.NativeAPKPublication) (nar.NativeAPKPublication, error)
	apkPolicy       func(context.Context, runtimeprovider.NativeAPKInstallProof, nar.NativeInstallDeclaration) (nativeAPKPreparationPolicy, error)
	runtime         nativeV2Runtime
	resolve         func(context.Context, runtimeprovider.Session) (NativeV2Resolution, error)
	verifyTopology  func(context.Context) error
	gatewayEvidence func(string, string) (*networkgateway.NativeGatewayEvidence, error)
}

// NativeV2RegistrationReady gates the existing provider registration, not
// individual operation authorization. A trusted policy, a responding manager
// and its canonical inventory must all be present before advertising v2.
func (c *DockerController) NativeV2RegistrationReady(ctx context.Context) bool {
	a := c.cfg.NativeV2
	if a == nil || a.verifyPolicy == nil || c.cfg.NativeAPKAuthorize == nil || a.verifyPolicy(ctx) != nil {
		return false
	}
	_, err := c.nativeV2Inventory(ctx)
	return err == nil && c.nativeV2Ready(ctx) == nil && ctx.Err() == nil
}

// CheckNativeUpdate delegates to the manager through the existing verified
// native transport. It never mutates the Docker system graph.
func (c *DockerController) CheckNativeUpdate(ctx context.Context) (NativeUpdateStatus, error) {
	var out NativeUpdateStatus
	if err := c.lockNativeOperation(ctx); err != nil {
		return out, err
	}
	defer c.mu.Unlock()
	if err := c.nativeV2Ready(ctx); err != nil {
		return out, err
	}
	out, err := c.cfg.NativeV2.runtime.checkUpdate(ctx)
	if err != nil {
		return NativeUpdateStatus{}, err
	}
	if out.Status != "current" || out.SessionRecordVersion < 1 {
		return NativeUpdateStatus{}, errors.New("NATIVE_UPDATE_RESULT_UNVERIFIED")
	}
	return out, nil
}

func nativeV2IdentityFor(s runtimeprovider.Session) nativeV2Identity {
	return nativeV2Identity{ProviderID: s.ProviderID, NativeContainerIdentity: runtimeprovider.NativeContainerIdentity{SessionID: s.ID, OrganizationID: s.OrganizationID, UserID: s.UserID, AppID: s.AppID, ArtifactSHA256: s.Native.ArtifactSHA256, Image: s.Native.Spec.Image, RevisionSHA256: s.Native.RevisionSHA256}}
}
func (c *DockerController) nativeV2Ready(ctx context.Context) error {
	a := c.cfg.NativeV2
	if a == nil || a.runtime == nil || a.verifyTopology == nil || c.cfg.NativeLifecycleAuthorize == nil || !c.cfg.NativeGeneration.Known() || c.cfg.NativeProviderID == "" || !c.cfg.RequireExpectedDaemon || c.cfg.ExpectedDaemonID == "" {
		return errors.New("P8_RUNTIME_AUTHORITY_UNAVAILABLE")
	}
	return a.verifyTopology(ctx)
}
func (c *DockerController) nativeV2Create(ctx context.Context, s runtimeprovider.Session) (runtimeprovider.ProviderResponse, error) {
	var out runtimeprovider.ProviderResponse
	if err := c.lockNativeOperation(ctx); err != nil {
		return out, err
	}
	defer c.mu.Unlock()
	if s.Native == nil || s.ProviderID != c.cfg.NativeProviderID || s.State != runtimeprovider.SessionPending || !runtimeprovider.ValidNativeStreamID(s.ID) || s.RuntimeKind != "native-linux" || !contextIDPattern.MatchString(s.OrganizationID) || !contextIDPattern.MatchString(s.UserID) {
		return out, errors.New("P8_INVALID_CANONICAL_SESSION")
	}
	if _, err := runtimeprovider.NormalizeSession(s); err != nil {
		return out, err
	}
	if !containerIDPattern.MatchString(s.Native.RevisionSHA256) || s.Native.Spec.Image != "" || s.Native.Spec.ImageID != "" {
		return out, errors.New("P8_CANONICAL_APK_REVISION_REQUIRED")
	}
	if err := c.nativeV2Ready(ctx); err != nil {
		return out, err
	}
	if err := c.authorizeNativeLifecycle(ctx, s.ID, "create", &s, nil); err != nil {
		return out, err
	}
	// Enforce the supported scoped profile and gateway contracts. Never
	// silently downgrade a requested user profile or Internet session.
	if (s.Native.Spec.Network != "none" && s.Native.Spec.Network != "public-internet") || (s.Native.Spec.Persistence != "none" && s.Native.Spec.Persistence != "user-profile") {
		return out, errors.New("P8_RUNTIME_CAPABILITY_UNAVAILABLE")
	}
	if s.Native.Spec.Network == "public-internet" && !c.NativePublicInternetReady(ctx) {
		return out, errors.New("P6_GATEWAY_UNAVAILABLE")
	}
	a := c.cfg.NativeV2
	if a.resolve == nil {
		return out, errors.New("P8_SIGNED_APK_RESOLVER_UNAVAILABLE")
	}
	resolved, err := a.resolve(ctx, s)
	if err != nil {
		return out, err
	}
	if resolved.Revision != s.Native.RevisionSHA256 || !json.Valid(resolved.Plan) || len(resolved.Args) == 0 || resolved.ReadBPS <= 0 || resolved.WriteBPS <= 0 {
		return out, errors.New("P8_INVALID_APK_EXECUTION_RESOLUTION")
	}
	n := s.Native.Spec
	// Native App Containers have no CPU or RAM budget. Keep task and
	// trusted I/O policy; do not infer CPU or RAM defaults.
	e := nativeV2Execution{Identity: nativeV2IdentityFor(s), Revision: resolved.Revision, Plan: resolved.Plan, Args: resolved.Args, PersistentProfile: n.Persistence == "user-profile", PublicInternet: n.Network == "public-internet", Limits: nativeV2Limits{Tasks: int64(n.PIDs), ReadBPS: resolved.ReadBPS, WriteBPS: resolved.WriteBPS}}
	// Recheck the same committed row after resolving and immediately before mutation.
	if err = c.authorizeNativeLifecycle(ctx, s.ID, "create", &s, nil); err != nil {
		return out, err
	}
	obs, err := a.runtime.create(ctx, e)
	if err != nil {
		return out, err
	}
	if !obs.Found || obs.Identity != e.Identity || obs.Status.Binding.Revision != e.Revision || obs.Status.Binding.App != s.AppID || obs.Status.Binding.Session != s.ID || !obs.Status.ProcessStarted || obs.Status.CleanupComplete || obs.Status.Phase != "starting" || obs.Status.Exit != nil {
		return out, errors.New("P8_RUNTIME_START_UNVERIFIED")
	}
	// Create acceptance is never a first-frame or Core Running result.
	return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionStarting, Attachment: map[string]any{"startupPhase": "graphics"}}, nil
}
func nativeV2State(id, provider string, obs nativeV2Observation) (runtimeprovider.ProviderResponse, error) {
	var out runtimeprovider.ProviderResponse
	if !obs.Found {
		return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionTerminated}, nil
	}
	if obs.Identity.SessionID != id || obs.Identity.ProviderID != provider || obs.Status.Binding.Session != id || obs.Status.Binding.App != obs.Identity.AppID || !containerIDPattern.MatchString(obs.Status.Binding.Revision) || obs.Identity.RevisionSHA256 != obs.Status.Binding.Revision || obs.Identity.Image != "" {
		return out, errors.New("P8_RUNTIME_OBSERVATION_BINDING")
	}
	s := obs.Status
	switch s.Phase {
	case "constructing", "starting":
		if s.CleanupComplete || s.GraphicsReady || s.Exit != nil {
			return out, errors.New("P8_RUNTIME_OBSERVATION_CONFLICT")
		}
		return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionStarting, Attachment: map[string]any{"startupPhase": "graphics"}}, nil
	case "graphics-ready":
		if !s.ProcessStarted || !s.GraphicsReady || s.CleanupComplete || s.Exit != nil {
			return out, errors.New("P8_GRAPHICS_READINESS_UNVERIFIED")
		}
		return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionRunning}, nil
	case "suspended":
		if !s.ProcessStarted || s.GraphicsReady || s.CleanupComplete || s.Exit != nil {
			return out, errors.New("P5_RUNTIME_PAUSE_UNVERIFIED")
		}
		return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionSuspended}, nil
	case "stopping":
		if s.Exit == nil || !s.ProcessStarted || s.CleanupComplete || s.GraphicsReady || s.Reason != "process-exited" || !((s.Exit.Signal == 0 && s.Exit.Code >= 0 && s.Exit.Code <= 255) || (s.Exit.Signal > 0 && s.Exit.Signal <= 64 && s.Exit.Code == -1)) {
			return out, errors.New("P8_RUNTIME_RECOVERY_REQUIRED")
		}
		return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionStopping, Error: "NATIVE_START_PROCESS_EXITED"}, nil
	case "suspending", "resuming", "recovery-required":
		return out, errors.New("P8_RUNTIME_RECOVERY_REQUIRED")
	case "terminated", "failed":
		if !s.CleanupComplete {
			return out, errors.New("P8_RUNTIME_CLEANUP_UNVERIFIED")
		}
		if s.Phase == "failed" {
			code := "NATIVE_START_PROCESS_EXITED"
			if d := s.Diagnostic; d != nil && d.ID == id && runtimeprovider.ValidNativeDiagnosticCode(d.Code) {
				code = d.Code
			}
			return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionFailed, Error: code}, nil
		}
		return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionTerminated}, nil
	default:
		return out, errors.New("P8_UNKNOWN_RUNTIME_STATE")
	}
}
func (c *DockerController) nativeV2Action(ctx context.Context, id string, req runtimeprovider.ActionRequest) (runtimeprovider.ProviderResponse, error) {
	var out runtimeprovider.ProviderResponse
	if !runtimeprovider.ValidNativeStreamID(id) {
		return out, errors.New("P8_INVALID_SESSION")
	}
	if err := c.lockNativeOperation(ctx); err != nil {
		return out, err
	}
	defer c.mu.Unlock()
	if err := c.nativeV2Ready(ctx); err != nil {
		return out, err
	}
	a := c.cfg.NativeV2
	if req.Action != "resize" && len(req.Payload) != 0 {
		return out, errors.New("P8_UNSUPPORTED_ACTION_PAYLOAD")
	}
	if req.Action == runtimeprovider.NativeEgressActivationAction {
		return c.activateNativeV2Gateway(ctx, id, req)
	}
	if req.Action == runtimeprovider.NativeSessionStatusAction {
		if req.NativeSession != nil || req.NativeOrphan != nil {
			return out, errors.New("P8_UNEXPECTED_BINDING")
		}
		obs, err := a.runtime.action(ctx, id, req.Action, nil)
		if err != nil {
			return out, err
		}
		return nativeV2State(id, c.cfg.NativeProviderID, obs)
	}
	if req.Action == runtimeprovider.NativeResourceMetricsAction {
		if req.NativeSession != nil || req.NativeOrphan != nil {
			return out, errors.New("P8_UNEXPECTED_BINDING")
		}
		obs, err := a.runtime.action(ctx, id, runtimeprovider.NativeResourceMetricsAction, nil)
		if err != nil {
			return out, err
		}
		if _, err = nativeV2State(id, c.cfg.NativeProviderID, obs); err != nil {
			return out, err
		}
		return runtimeprovider.ProviderResponse{ResourceObservation: nativeV2ResourceObservation(obs, time.Now().UTC())}, nil
	}
	if req.Action != runtimeprovider.NativeStartupStatusAction && req.Action != "terminate" && req.Action != "attach" && req.Action != "start" && req.Action != "suspend" && req.Action != "resize" && req.Action != runtimeprovider.NativeDiagnosticsAction && req.Action != runtimeprovider.NativeRawDiagnosticsAction {
		return out, errors.New("P8_RUNTIME_ACTION_UNSUPPORTED")
	}
	if err := c.authorizeNativeLifecycle(ctx, id, req.Action, req.NativeSession, req.NativeOrphan); err != nil {
		return out, err
	}
	if req.Action == "terminate" || req.Action == "suspend" {
		c.revokeNativeEgress(id)
	}
	var owner nativeV2Identity
	if req.NativeSession != nil {
		owner = nativeV2IdentityFor(*req.NativeSession)
	} else if req.NativeOrphan != nil {
		owner = nativeV2Identity{ProviderID: c.cfg.NativeProviderID, NativeContainerIdentity: *req.NativeOrphan}
	} else {
		return out, errors.New("P8_CANONICAL_BINDING_REQUIRED")
	}
	action := req.Action
	if action == "attach" {
		action = runtimeprovider.NativeStartupStatusAction
	}
	var obs nativeV2Observation
	var err error
	if action == "resize" {
		size, e := runtimeprovider.ParseNativeDisplaySize(req.Payload)
		if e != nil {
			return out, e
		}
		obs, err = a.runtime.resize(ctx, id, owner, size)
		if err == nil && (obs.Display == nil || *obs.Display != size) {
			return out, errors.New("P7_DISPLAY_SIZE_UNVERIFIED")
		}
	} else {
		obs, err = a.runtime.action(ctx, id, action, &owner)
	}
	if err != nil {
		return out, err
	}
	if obs.Found && obs.Identity != owner {
		return out, errors.New("P8_RUNTIME_OWNER_MISMATCH")
	}
	if req.Action == runtimeprovider.NativeDiagnosticsAction || req.Action == runtimeprovider.NativeRawDiagnosticsAction {
		raw := req.Action == runtimeprovider.NativeRawDiagnosticsAction
		out, err := nativeV2Diagnostics(id, owner, obs, raw)
		if err != nil || raw {
			return out, err
		}
		if req.NativeSession == nil || req.NativeSession.Native == nil {
			return runtimeprovider.ProviderResponse{}, errors.New("P10_DIAGNOSTIC_BINDING_INVALID")
		}
		out.NativeDiagnostic.GatewayStatus = "not-applicable"
		if req.NativeSession.Native.Spec.Network == "public-internet" {
			out.NativeDiagnostic.GatewayStatus, out.NativeDiagnostic.Gateway = a.readGatewayEvidence(ctx, "session", id)
		}
		// Recheck the canonical owner after reading the protected evidence.
		if err = c.authorizeNativeLifecycle(ctx, id, req.Action, req.NativeSession, req.NativeOrphan); err != nil {
			return runtimeprovider.ProviderResponse{}, err
		}
		return out, nil
	}
	if req.Action == "terminate" {
		if _, e := nativeV2State(id, c.cfg.NativeProviderID, obs); e != nil {
			return out, e
		}
		if obs.Found && (!obs.Status.CleanupComplete || (obs.Status.Phase != "terminated" && obs.Status.Phase != "failed")) {
			return out, errors.New("P8_RUNTIME_CLEANUP_UNVERIFIED")
		}
		return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionTerminated}, nil
	}
	out, err = nativeV2State(id, c.cfg.NativeProviderID, obs)
	if err != nil {
		return out, err
	}
	if req.Action == "suspend" && out.State != runtimeprovider.SessionSuspended || (req.Action == "start" || req.Action == "resize") && out.State != runtimeprovider.SessionRunning {
		return runtimeprovider.ProviderResponse{}, errors.New("P5_RUNTIME_PAUSE_UNVERIFIED")
	}
	if req.Action == "attach" {
		if out.State != runtimeprovider.SessionRunning {
			return runtimeprovider.ProviderResponse{}, errors.New("P8_GRAPHICS_NOT_READY")
		}
		out.Attachment = map[string]any{"transport": "rfb-websocket"}
	}
	return out, nil
}

// The evidence is diagnostic only, never a gateway lease or readiness proof.
// The existing verified topology covers both private control volumes.
func (a *NativeV2Adapter) readGatewayEvidence(ctx context.Context, kind, id string) (string, *networkgateway.NativeGatewayEvidence) {
	if a == nil || a.gatewayEvidence == nil || a.verifyTopology == nil || a.verifyTopology(ctx) != nil {
		return "unavailable", nil
	}
	e, err := a.gatewayEvidence(kind, id)
	if err != nil || a.verifyTopology(ctx) != nil || ctx.Err() != nil {
		return "unavailable", nil
	}
	if e == nil {
		return "not-recorded", nil
	}
	if e.ValidateFor(kind, id) != nil {
		return "unavailable", nil
	}
	return "available", e
}
func (c *DockerController) nativeV2Inventory(ctx context.Context) ([]runtimeprovider.NativeContainerIdentity, error) {
	if err := c.lockNativeOperation(ctx); err != nil {
		return nil, err
	}
	defer c.mu.Unlock()
	if err := c.nativeV2Ready(ctx); err != nil {
		return nil, err
	}
	rows, err := c.cfg.NativeV2.runtime.inventory(ctx)
	if err != nil {
		return nil, err
	}
	if rows == nil || len(rows) > 64 {
		return nil, errors.New("P8_RUNTIME_INVENTORY_BOUND")
	}
	out := make([]runtimeprovider.NativeContainerIdentity, 0, len(rows))
	seen := map[string]bool{}
	for _, r := range rows {
		if r.ProviderID != c.cfg.NativeProviderID || !runtimeprovider.ValidNativeStreamID(r.SessionID) || seen[r.SessionID] || !contextIDPattern.MatchString(r.OrganizationID) || !contextIDPattern.MatchString(r.UserID) || r.AppID == "" || !containerIDPattern.MatchString(r.ArtifactSHA256) || !containerIDPattern.MatchString(r.RevisionSHA256) || r.Image != "" {
			return nil, errors.New("P8_RUNTIME_INVENTORY_IDENTITY")
		}
		seen[r.SessionID] = true
		out = append(out, r.NativeContainerIdentity)
	}
	return out, nil
}
func (c *DockerController) nativeV2Stream(w http.ResponseWriter, r *http.Request, id string) {
	if !runtimeprovider.ValidNativeStreamID(id) || !runtimeprovider.NativeStreamUpgrade(r) {
		http.Error(w, "invalid native stream", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Hour)
	defer cancel()
	check, stop := context.WithTimeout(ctx, 8*time.Second)
	if err := c.lockNativeOperation(check); err != nil {
		stop()
		http.Error(w, "native stream unavailable", 503)
		return
	}
	err := c.nativeV2Ready(check)
	var stream io.ReadWriteCloser
	if err == nil {
		var obs nativeV2Observation
		obs, err = c.cfg.NativeV2.runtime.action(check, id, runtimeprovider.NativeSessionStatusAction, nil)
		if err == nil {
			state, e := nativeV2State(id, c.cfg.NativeProviderID, obs)
			if e != nil || state.State != runtimeprovider.SessionRunning {
				err = errors.New("P8_GRAPHICS_NOT_READY")
			} else {
				stream, err = c.cfg.NativeV2.runtime.graphics(ctx, id)
			}
		}
	}
	c.mu.Unlock()
	stop()
	if err != nil || stream == nil {
		if stream != nil {
			stream.Close()
		}
		http.Error(w, "native stream unavailable", 503)
		return
	}
	defer stream.Close()
	conn, err := ws.UpgradeBinary(w, r, ws.OriginPolicy{AllowMissingOrigin: true})
	if err != nil {
		http.Error(w, "invalid native stream upgrade", 400)
		return
	}
	defer conn.Close()
	// Reuse the existing authenticated Core/provider WebSocket bridge. The
	// manager closes the local stream on stop/exit; Core revocation cancels ctx.
	_ = bridgeNativeStream(ctx, conn, stream, stream)
}

// Convert verified current kernel counters into the existing Docker-style
// resource display. CPU is percentage of one logical CPU, not of a reservation.
func nativeV2ResourceObservation(obs nativeV2Observation, now time.Time) *runtimeprovider.ResourceObservation {
	out := &runtimeprovider.ResourceObservation{ObservedAt: now}
	s := obs.Sample
	if !obs.Found || !obs.Status.GraphicsReady || obs.Status.Phase != "graphics-ready" || obs.Status.CleanupComplete || s == nil || s.ObservedAt.IsZero() || now.Sub(s.ObservedAt) > 5*time.Second || s.ObservedAt.After(now) || s.IntervalUsec < 50000 || s.IntervalUsec > 2000000 || s.Tasks == 0 {
		return out
	}
	out.ObservedAt = s.ObservedAt
	out.Available = true
	out.Metrics = &runtimeprovider.ResourceMetrics{CPUPercent: fmt.Sprintf("%.2f%%", 100*float64(s.CPUUsageDeltaUsec)/float64(s.IntervalUsec)), MemoryUsage: fmt.Sprintf("%.2f MiB", float64(s.MemoryBytes)/1048576), PIDs: strconv.FormatUint(s.Tasks, 10)}
	if s.MemoryLimitBytes > 0 {
		out.Metrics.MemoryUsage = fmt.Sprintf("%.2f MiB / %.2f MiB", float64(s.MemoryBytes)/1048576, float64(s.MemoryLimitBytes)/1048576)
		out.Metrics.MemoryPercent = fmt.Sprintf("%.2f%%", 100*float64(s.MemoryBytes)/float64(s.MemoryLimitBytes))
	}
	return out
}

func nativeV2Diagnostics(id string, owner nativeV2Identity, obs nativeV2Observation, raw bool) (runtimeprovider.ProviderResponse, error) {
	var out runtimeprovider.ProviderResponse
	s := obs.Status
	if !obs.Found || obs.Identity != owner || s.Binding.Session != id || s.Binding.App != owner.AppID || !containerIDPattern.MatchString(s.Binding.Revision) || s.Binding.Revision != owner.RevisionSHA256 || owner.Image != "" {
		return out, errors.New("P10_DIAGNOSTIC_BINDING_INVALID")
	}
	switch s.Phase {
	case "constructing", "starting", "graphics-ready", "suspending", "suspended", "resuming", "stopping", "recovery-required", "terminated", "failed":
	default:
		return out, errors.New("P10_DIAGNOSTIC_PHASE_INVALID")
	}
	d := &runtimeprovider.NativeDiagnosticEvidence{ID: id, Revision: s.Binding.Revision, Phase: s.Phase, CleanupComplete: s.CleanupComplete, Resources: map[string]string{}}
	if (s.Phase == "failed" || s.Phase == "terminated") != s.CleanupComplete {
		return out, errors.New("P10_DIAGNOSTIC_CLEANUP_INVALID")
	}
	if x := s.Diagnostic; x != nil {
		if x.ID != id || !runtimeprovider.ValidNativeDiagnosticCode(x.Code) || x.ObservedAt.IsZero() {
			return out, errors.New("P10_DIAGNOSTIC_CODE_INVALID")
		}
		switch x.Stage {
		case "constructing", "starting", "graphics-ready", "suspending", "suspended", "resuming", "stopping", "recovery-required":
		default:
			return out, errors.New("P10_DIAGNOSTIC_STAGE_INVALID")
		}
		switch x.Component {
		case "runtime", "process", "revision", "storage", "isolation", "resources", "graphics", "oci":
		default:
			return out, errors.New("P10_DIAGNOSTIC_COMPONENT_INVALID")
		}
		d.Stage, d.Component, d.Code, d.ObservedAt = x.Stage, x.Component, x.Code, x.ObservedAt
	}
	if x := s.Exit; x != nil {
		if !((x.Signal == 0 && x.Code >= 0 && x.Code <= 255) || (x.Signal > 0 && x.Signal <= 64 && x.Code == -1)) {
			return out, errors.New("P10_DIAGNOSTIC_EXIT_INVALID")
		}
		d.ExitCode, d.Signal = &x.Code, &x.Signal
	}
	for k, v := range s.Resources {
		switch k {
		case "pids.events", "memory.events", "cpu.stat", "io.stat", "pids.current", "memory.current", "memory.peak", "memory.max", "memory.high", "cpu.max", "cpu.weight":
		default:
			return out, errors.New("P10_DIAGNOSTIC_COUNTER_INVALID")
		}
		if len(v) > 8192 {
			return out, errors.New("P10_DIAGNOSTIC_COUNTER_BOUND")
		}
		d.Resources[k] = v
	}
	if obs.RawAvailable || len(obs.RawOutput) != 0 {
		if !raw || !s.CleanupComplete || !obs.RawAvailable || len(obs.RawOutput) > 65536 {
			return out, errors.New("P10_RAW_DIAGNOSTIC_INVALID")
		}
		d.RawAvailable = true
		d.RawOutput = obs.RawOutput
	}
	out.NativeDiagnostic = d
	return out, nil
}
