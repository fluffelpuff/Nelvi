package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"slices"
	"time"

	"nelvi/internal/authz"
	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/store"
	"nelvi/internal/workspace"
)

// Only a provider implementing the installed NAPP contract may receive this
// binding. The existing development fixture must never advertise this capability.
const installedNativeCapability = "app.native.installed"

func installedNativeCapabilities() []string {
	return runtimeprovider.InstalledNativeCapabilities()
}

var nativeWindowIdentity = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,255}$`)

func nativeAuthDigest(id string) string {
	digest := sha256.Sum256([]byte(id))
	return hex.EncodeToString(digest[:])
}

// Current execution evidence belongs to the exact Workspace lease. A report
// from a replaced connection is not authority for an attach, even when the
// new owner has already acquired the same Workspace session.
func nativeWorkspaceExecutionCurrent(ws workspace.Session, instanceID, appID string, now time.Time) bool {
	if !ws.HasActiveLeaseAt(now) || ws.Execution == nil || ws.Execution.Generation != ws.Lease.Generation || ws.Execution.ConnectionID != ws.Lease.ConnectionID {
		return false
	}
	for _, instance := range ws.Execution.Apps {
		if instance.ID == instanceID && instance.AppID == appID && instance.Lifecycle != "closing" && instance.Lifecycle != "crashed" {
			return true
		}
	}
	return false
}

func (s *Server) installedNativeAuthorized(ctx context.Context, user store.PublicUser, app narstore.ResolvedComponent) (bool, error) {
	d := app.Document
	if app.Managed || d == nil || d.App == nil || d.App.Type != nar.AppTypeNativeLinux || d.App.Native == nil || !app.Enabled || !user.Enabled || user.Kind == store.PrincipalComposeVisitor {
		return false, nil
	}
	if d.App.NativeInstall == nil {
		if d.App.Native.Validate() != nil {
			return false, nil
		}
	} else if _, _, ok := s.resolvedNativeBindingSpec(app); !ok {
		return false, nil
	}
	authority, err := s.store.AuthorizationSnapshot(ctx, user.ID, user.OrganizationID, app.BundleID)
	if err != nil {
		return false, err
	}
	return authority.Found && authority.BundleVisible && authz.DecideSnapshot(authority, d.App.LaunchPermission).Allowed && authz.DecideSnapshot(authority, "nelvi.runtime.use").Allowed && slices.Contains(d.Permissions, "nelvi.runtime.use"), nil
}

// The shell supplies its existing app/window context, never image references,
// resource limits, or identities. All runtime requirements come from NAR.
func (s *Server) nativeAppBinding(rc *requestContext, user store.PublicUser, app narstore.ResolvedComponent) (*runtimeprovider.NativeAppBinding, bool, error) {
	c := rc.request.Context
	allowed, readErr := s.installedNativeAuthorized(rc.Context, user, app)
	if readErr != nil {
		return nil, false, readErr
	}
	if !allowed || c == nil || rc.client == nil || c.ComposeGrant != "" || c.AppID != app.Document.ID || c.BundleID != app.BundleID || !nativeWindowIdentity.MatchString(c.AppInstanceID) || !nativeWindowIdentity.MatchString(c.WindowID) {
		return nil, false, nil
	}
	owner, _, auth, ok := rc.client.authSnapshot()
	if !ok || auth.ID == "" || owner.ID != user.ID || owner.OrganizationID != user.OrganizationID || auth.UserID != user.ID || auth.OrganizationID != user.OrganizationID {
		return nil, false, nil
	}
	// A native session belongs to an admitted app instance in the same live
	// Workspace lease, not merely a caller-supplied instance identifier.
	scope, err := s.requestWorkspaceAccessScope(rc, user)
	if err != nil {
		return nil, false, err
	}
	grant, ok := rc.client.workspaceSnapshot()
	if !ok || grant.UserID != user.ID || grant.OrganizationID != user.OrganizationID || grant.AccessScope != scope {
		return nil, false, nil
	}
	ws, err := s.workspace.GetSession(rc.Context, grant.SessionID)
	now := time.Now().UTC()
	if err != nil || ws.UserID != user.ID || ws.OrganizationID != user.OrganizationID || !workspaceGrantOwnsSession(grant, ws, now) || !nativeWorkspaceExecutionCurrent(ws, c.AppInstanceID, c.AppID, now) {
		return nil, false, nil
	}
	spec, revision, ok := s.resolvedNativeBindingSpec(app)
	if !ok {
		return nil, false, nil
	}
	for _, win := range app.Document.App.Windows {
		if win.Initial && win.ID == c.WindowType {
			return &runtimeprovider.NativeAppBinding{BundleID: app.BundleID, ArtifactSHA256: app.Component.SHA256, RevisionSHA256: revision, AppInstanceID: c.AppInstanceID, WorkspaceSessionID: grant.SessionID, WorkspaceGeneration: grant.Generation, WindowID: c.WindowID, WindowType: win.ID, AuthSessionSHA256: nativeAuthDigest(auth.ID), Spec: spec}, true, nil
		}
	}
	return nil, false, nil
}

func (s *Server) nativeSessionAuthorized(rc *requestContext, user store.PublicUser, session runtimeprovider.Session, terminate bool) (bool, error) {
	if session.Native == nil {
		if session.RuntimeKind != nar.AppTypeNativeLinux {
			return true, nil
		}
		return s.cfg.NativeFixtureStreamEnabled && session.AppID == "org.nelvi.dev.native-fixture" && session.UserID == user.ID && session.OrganizationID == user.OrganizationID && user.Enabled, nil
	}
	n := session.Native
	c := rc.request.Context
	if rc.client == nil || c == nil || !user.Enabled || user.Kind == store.PrincipalComposeVisitor || c.ComposeGrant != "" || session.UserID != user.ID || session.OrganizationID != user.OrganizationID || c.AppID != session.AppID || c.AppInstanceID != n.AppInstanceID || c.WindowID != n.WindowID || c.WindowType != n.WindowType || c.BundleID != n.BundleID {
		return false, nil
	}
	owner, _, auth, ok := rc.client.authSnapshot()
	if !ok || auth.ID == "" || owner.ID != user.ID || owner.OrganizationID != user.OrganizationID || auth.UserID != user.ID || auth.OrganizationID != user.OrganizationID || nativeAuthDigest(auth.ID) != n.AuthSessionSHA256 {
		return false, nil
	}
	// The original ingress is part of both durable runtime and workspace identity.
	scope, err := s.requestWorkspaceAccessScope(rc, user)
	if err != nil {
		return false, err
	}
	if session.AccessScope != scope {
		return false, nil
	}
	if n.HasWorkspaceAdmission() {
		ws, err := s.workspace.GetSession(rc.Context, n.WorkspaceSessionID)
		if errors.Is(err, workspace.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if ws.AccessScope != scope || ws.UserID != user.ID || ws.OrganizationID != user.OrganizationID {
			return false, nil
		}
		// Original owner may terminate without a fresh execution report, but never
		// from a different ingress. Other actions require the live fenced lease.
		if terminate {
			return true, nil
		}
		grant, ok := rc.client.workspaceSnapshot()
		if !ok || grant.SessionID != n.WorkspaceSessionID || grant.Generation < n.WorkspaceGeneration || !workspaceGrantOwnsSession(grant, ws, time.Now().UTC()) {
			return false, nil
		}
		switch rc.request.Method {
		case "runtime.sessions.attach", "runtime.sessions.start", "runtime.sessions.resize":
			if !nativeWorkspaceExecutionCurrent(ws, n.AppInstanceID, session.AppID, time.Now().UTC()) {
				return false, nil
			}
		}
	} else if scope != "" {
		return false, nil
	}
	if terminate {
		return true, nil
	}
	return s.nativeBindingCurrent(rc.Context, user, session, auth.ID)
}

func (s *Server) nativeBindingCurrent(ctx context.Context, user store.PublicUser, session runtimeprovider.Session, authID string) (bool, error) {
	n := session.Native
	if n == nil || s.narStore == nil || authID == "" || nativeAuthDigest(authID) != n.AuthSessionSHA256 || session.UserID != user.ID || session.OrganizationID != user.OrganizationID {
		return false, nil
	}
	app, err := s.narStore.AppComponent(session.AppID, true)
	if err != nil {
		return false, nil
	}
	allowed, readErr := s.installedNativeAuthorized(ctx, user, app)
	if readErr != nil {
		return false, readErr
	}
	if !allowed || app.BundleID != n.BundleID || app.Component.SHA256 != n.ArtifactSHA256 {
		return false, nil
	}
	spec, revision, ok := s.resolvedNativeBindingSpec(app)
	if !ok || spec != n.Spec || revision != n.RevisionSHA256 || (revision != "" && app.NativeAPKPublication.ProviderID != session.ProviderID) {
		return false, nil
	}
	for _, win := range app.Document.App.Windows {
		if win.Initial && win.ID == n.WindowType {
			return true, nil
		}
	}
	return false, nil
}

// The shell must be able to close a revoked app without reviving its grant.
// This exception is limited to terminating an existing exact owner binding.
func (s *Server) isBoundNativeTermination(rc *requestContext, user store.PublicUser) bool {
	if s.runtime == nil || rc.request.Method != "runtime.sessions.terminate" {
		return false
	}
	var in struct {
		SessionID string         `json:"sessionId"`
		Payload   map[string]any `json:"payload"`
	}
	if decode(rc.request.Params, &in) != nil || len(in.Payload) != 0 {
		return false
	}
	item, err := s.runtime.GetSession(rc.Context, in.SessionID)
	if err != nil || item.Native == nil {
		return false
	}
	allowed, err := s.nativeSessionAuthorized(rc, user, item, true)
	return err == nil && allowed
}

// nativeEgressAuthorized is the Core-side decision for the future private
// egress transport. The expected binding must come from the trusted provider,
// never a browser request. This decision does not enable the provider.
func (s *Server) nativeEgressAuthorized(ctx context.Context, expected runtimeprovider.Session) error {
	denied := errors.New("native egress authorization denied")
	if ctx.Err() != nil || s.runtime == nil || expected.Native == nil || expected.Native.Spec.Network != "public-internet" || expected.State != runtimeprovider.SessionRunning {
		return denied
	}
	current, err := s.runtime.GetSession(ctx, expected.ID)
	if err != nil || current.State != runtimeprovider.SessionRunning || current.RuntimeKind != "native-linux" || !runtimeprovider.SameNativeSessionIdentity(current, expected) {
		return denied
	}
	provider, err := s.runtime.GetProvider(ctx, current.ProviderID)
	if err != nil || provider.Kind != current.RuntimeKind || provider.State != runtimeprovider.ProviderOnline || provider.LastSeenAt.Before(time.Now().UTC().Add(-s.cfg.RuntimeProviderTimeout)) || provider.Metadata["developmentFixture"] == true || !runtimeprovider.HasCapabilities(provider, installedNativeCapabilities()) || !runtimeprovider.HasCapabilities(provider, current.RequiredCapabilities) || ctx.Err() != nil {
		return denied
	}
	bindingCurrent, readErr := s.nativeLoginBindingCurrent(ctx, current)
	if readErr != nil {
		return readErr
	}
	if !bindingCurrent {
		return denied
	}
	if current.NativeLifecycle.RecoveryTarget == runtimeprovider.SessionSuspended {
		return denied
	}
	generation := runtimeprovider.NativeProviderLifecycle(provider)
	if current.NativeLifecycle.Known() || generation.Known() {
		if expected.NativeLifecycle.BootID != generation.BootID || expected.NativeLifecycle.ControllerID != generation.ControllerID || !generation.Known() {
			return denied
		}
		if current.NativeLifecycle.RecoveryTarget == "" && !runtimeprovider.NativeLifecycleCurrent(current, provider) {
			return denied
		}
	}
	return nil
}

// Called only after the canonical registry has committed the provider's Running
// response. Failed activation leaves a failed session for the existing cleanup
// reconciler; never report an offline substitute for requested internet.
func (s *Server) finishNativeEgressActivation(ctx context.Context, provider runtimeprovider.Provider, item runtimeprovider.Session) (runtimeprovider.Session, error) {
	var err error
	if item.State != runtimeprovider.SessionRunning || !runtimeprovider.HasCapabilities(provider, []string{runtimeprovider.NativePublicInternetCapability}) {
		err = errors.New("native provider did not establish a running egress session")
	} else {
		call, stop := context.WithTimeout(ctx, s.cfg.RuntimeRequestTimeout)
		reply, e := s.runtimeClient.ActivateNativeEgress(call, provider, item)
		stop()
		if e != nil || reply.State != runtimeprovider.SessionRunning {
			err = errors.New("native egress activation not verified")
		}
	}
	if err == nil {
		return item, nil
	}
	item.State = runtimeprovider.SessionFailed
	item.NativeLifecycle.RecoveryTarget = ""
	item.LastError = err.Error()
	item.Attachment = nil
	persist, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	updated, writeErr := s.runtime.UpdateSession(persist, item)
	// A response loss may mean activation happened. Request termination even if persistence failed.
	terminate, stopTerminate := context.WithTimeout(context.Background(), s.cfg.RuntimeRequestTimeout)
	if writeErr == nil {
		_, _ = s.nativeLifecycleAction(terminate, provider, &updated, "terminate", nil)
	}
	stopTerminate()
	if writeErr != nil {
		return item, errors.Join(err, writeErr)
	}
	s.broadcastRuntimeSessionUpdated(updated)
	s.broadcastRuntimeProviderUpdated(persist, provider)
	return updated, err
}

// The canonical NAR store carries the exact controller publication alongside
// the installed component. A v2 request never resolves a Docker image.
func (s *Server) resolvedNativeBindingSpec(app narstore.ResolvedComponent) (nar.NativeAppSpec, string, bool) {
	if app.Document == nil || app.Document.App == nil || app.Document.App.Native == nil {
		return nar.NativeAppSpec{}, "", false
	}
	if app.Document.App.NativeInstall == nil {
		spec, ok := s.resolvedNativeAppSpec(app.Document.App.Native)
		return spec, "", ok
	}
	spec := *app.Document.App.Native
	r := app.NativeAPKPublication
	if spec.ValidateInstall(*app.Document.App.NativeInstall) != nil || r.AppID != app.Document.ID || r.ArtifactSHA256 != app.Component.SHA256 || r.RevisionSHA256 == "" || r.ProviderID == "" {
		return spec, "", false
	}
	return spec, r.RevisionSHA256, true
}

func (s *Server) resolvedNativeAppSpec(declared *nar.NativeAppSpec) (nar.NativeAppSpec, bool) {
	if declared == nil {
		return nar.NativeAppSpec{}, false
	}
	spec := *declared
	if !nar.IsNativeBuildReference(spec.Image) {
		return spec, spec.Validate() == nil
	}
	if s.narStore == nil {
		return spec, false
	}
	r, ok, err := s.narStore.NativeImageApproval(spec.Image)
	if err != nil || !ok || r.Status != "ready" {
		return spec, false
	}
	spec.ImageID = r.ImageID
	return spec, spec.Validate() == nil
}
