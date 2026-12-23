package server

import (
	"context"
	"errors"
	"strings"
	"time"

	"nelvi/internal/authz"
	"nelvi/internal/nar"
	"nelvi/internal/networkgateway"
	"nelvi/internal/protocol"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/store"
)

func (s *Server) dispatchRuntimeProviders(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	r := rc.request
	if !strings.HasPrefix(r.Method, "runtime.") {
		return dispatchResult{}, false
	}
	if s.runtime == nil {
		return immediate(runtimeUnavailable(r.ID, "Runtime Provider Registry ist nicht verfügbar.")), true
	}
	authority, err := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
	if err != nil {
		return immediate(stateFailure(r.ID, err)), true
	}
	if !authority.Found {
		return immediate(permissionDenied(r.ID, "nelvi.runtime.use")), true
	}
	user = authority.User
	if rc.client == nil && (s.isConsumerWorkspace(rc.Context) || isAdminWorkspace(rc.Context)) {
		return immediate(consumerWorkspaceDenied(r.ID)), true
	}
	scope, scopeErr := s.requestWorkspaceAccessScope(rc, user)
	if scopeErr != nil {
		return immediate(workspaceFailure(r.ID, scopeErr)), true
	}
	rc.Context = context.WithValue(rc.Context, workspaceAccessScopeKey{}, scope)
	canManage := !s.isConsumerWorkspace(rc.Context) && authz.DecideSnapshot(authority, "nelvi.runtime.manage").Allowed
	canUse := authz.DecideSnapshot(authority, "nelvi.runtime.use").Allowed || canManage
	if !canUse {
		return immediate(permissionDenied(r.ID, "nelvi.runtime.use")), true
	}

	switch r.Method {
	case "runtime.native.admin.diagnostics", "runtime.native.admin.diagnostics.raw":
		return immediate(s.readNativeAdminDiagnostics(rc, user, canManage)), true
	case "runtime.native.quota.get", "runtime.native.quota.set":
		var in runtimeprovider.NativeScopedQuota
		if err := decode(r.Params, &in); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		var orgCondition1 bool
		var orgReadErr1 error
		orgCondition1 = !canManage
		if !orgCondition1 {
			orgCondition1, orgReadErr1 = s.organizationScopeAllowed(rc.Context, user, in.OrganizationID)
			if orgReadErr1 != nil {
				return immediate(stateFailure(r.ID, orgReadErr1)), true
			}
			orgCondition1 = !orgCondition1
		}
		if orgCondition1 {
			return immediate(permissionDenied(r.ID, "nelvi.runtime.manage")), true
		}
		if in.UserID != "" {
			_, ok, readErr := s.store.ContextualUser(rc.Context, in.UserID, in.OrganizationID)
			if readErr != nil {
				return immediate(stateFailure(r.ID, readErr)), true
			}
			var orgCondition2 bool
			var orgReadErr2 error
			orgCondition2 = !ok
			if !orgCondition2 {
				orgCondition2, orgReadErr2 = s.principalScopeAllowed(rc.Context, user, in.UserID)
				if orgReadErr2 != nil {
					return immediate(stateFailure(r.ID, orgReadErr2)), true
				}
				orgCondition2 = !orgCondition2
			}
			if orgCondition2 {
				return immediate(permissionDenied(r.ID, "nelvi.runtime.manage")), true
			}
		}
		if r.Method == "runtime.native.quota.set" {
			if err := s.runtime.SetNativeQuota(rc.Context, in); err != nil {
				return immediate(runtimeFailure(r.ID, "NATIVE_QUOTA_UPDATE_FAILED", err, false)), true
			}
		}
		p, err := s.runtime.NativeQuota(rc.Context, in.OrganizationID, in.UserID)
		if err != nil {
			return immediate(runtimeFailure(r.ID, "NATIVE_QUOTA_READ_FAILED", err, true)), true
		}
		in.Policy = p
		return immediate(protocol.OK(r.ID, in)), true
	case "runtime.providers.list":
		providers, err := s.activeRuntimeProviders(rc.Context)
		if err != nil {
			return immediate(runtimeFailure(r.ID, "RUNTIME_PROVIDER_LIST_FAILED", err, true)), true
		}
		providers = s.workspaceRuntimeProviders(rc.Context, providers)
		org, owner := "", ""
		if s.isConsumerWorkspace(rc.Context) {
			org, owner = user.OrganizationID, user.ID
		}
		sessions, err := s.runtime.ListSessions(rc.Context, org, owner)
		if err != nil {
			return immediate(runtimeFailure(r.ID, "RUNTIME_SESSION_LIST_FAILED", err, true)), true
		}
		sessions, scopeErr := s.runtimeSessionsInScope(rc.Context, user, sessions)
		if scopeErr != nil {
			return immediate(stateFailure(r.ID, scopeErr)), true
		}
		return immediate(protocol.OK(r.ID, map[string]any{"providers": providerViews(providers, sessions, canManage), "timeoutMs": s.cfg.RuntimeProviderTimeout.Milliseconds()})), true
	case "runtime.providers.resolve":
		var in struct {
			Kind         string   `json:"kind"`
			Capabilities []string `json:"capabilities"`
		}
		if err := decode(r.Params, &in); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		p, err := s.resolveRuntimeProvider(rc.Context, in.Kind, in.Capabilities)
		if err != nil {
			return immediate(runtimeUnavailable(r.ID, "Keine passende Runtime ist verfügbar.")), true
		}
		return immediate(protocol.OK(r.ID, runtimeProviderForUser(p, canManage))), true
	case "runtime.sessions.list":
		org, userID := user.OrganizationID, user.ID
		if canManage {
			var in struct {
				OrganizationID string `json:"organizationId"`
				UserID         string `json:"userId"`
				All            bool   `json:"all"`
			}
			_ = decode(r.Params, &in)
			if in.All {
				org, userID = "", ""
			} else {
				if strings.TrimSpace(in.OrganizationID) != "" {
					org = strings.TrimSpace(in.OrganizationID)
					var orgCondition3 bool
					var orgReadErr3 error
					orgCondition3, orgReadErr3 = s.organizationScopeAllowed(rc.Context, user, org)
					if orgReadErr3 != nil {
						return immediate(stateFailure(r.ID, orgReadErr3)), true
					}
					orgCondition3 = !orgCondition3
					if orgCondition3 {
						return immediate(permissionDenied(r.ID, "nelvi.runtime.manage")), true
					}
				}
				userID = strings.TrimSpace(in.UserID)
				var orgCondition4 bool
				var orgReadErr4 error
				orgCondition4 = userID != ""
				if orgCondition4 {
					orgCondition4, orgReadErr4 = s.principalScopeAllowed(rc.Context, user, userID)
					if orgReadErr4 != nil {
						return immediate(stateFailure(r.ID, orgReadErr4)), true
					}
					orgCondition4 = !orgCondition4
				}
				if orgCondition4 {
					return immediate(permissionDenied(r.ID, "nelvi.runtime.manage")), true
				}
			}
		}
		items, err := s.runtime.ListSessions(rc.Context, org, userID)
		if err != nil {
			return immediate(runtimeFailure(r.ID, "RUNTIME_SESSION_LIST_FAILED", err, true)), true
		}
		items, scopeErr := s.runtimeSessionsInScope(rc.Context, user, items)
		if scopeErr != nil {
			return immediate(stateFailure(r.ID, scopeErr)), true
		}
		var authID string
		if rc.client != nil {
			_, _, auth, ok := rc.client.authSnapshot()
			if ok {
				authID = auth.ID
			}
		}
		visible := items[:0]
		for _, item := range items {
			if item.Native == nil || (authID != "" && nativeAuthDigest(authID) == item.Native.AuthSessionSHA256) {
				visible = append(visible, item)
			}
		}
		items = visible
		reserved, byApp := runtimeprovider.NativeReservations(items)
		return immediate(protocol.OK(r.ID, map[string]any{"sessions": items, "nativeReserved": reserved, "nativeReservedByApp": byApp})), true
	case "runtime.sessions.get":
		var in struct {
			SessionID      string `json:"sessionId"`
			IncludeMetrics bool   `json:"includeMetrics"`
			VerifyPhysical bool   `json:"verifyPhysical"`
		}
		if err := decode(r.Params, &in); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		session, resp := s.runtimeSessionForUser(rc.Context, r.ID, in.SessionID, user, canManage)
		if resp != nil {
			return immediate(*resp), true
		}
		if allowed, readErr := s.nativeSessionAuthorized(rc, user, session, false); readErr != nil {
			return immediate(stateFailure(r.ID, readErr)), true
		} else if !allowed {
			return immediate(permissionDenied(r.ID, "nelvi.runtime.use")), true
		}
		if in.VerifyPhysical && session.Native != nil {
			unlock, lockErr := s.runtime.LockNativeLifecycle(rc.Context)
			if lockErr != nil {
				return immediate(runtimeUnavailable(r.ID, "Native lifecycle operation unavailable; retry.")), true
			}
			defer unlock()
			session, resp = s.runtimeSessionForUser(rc.Context, r.ID, in.SessionID, user, canManage)
			if resp != nil {
				return immediate(*resp), true
			}
			if allowed, readErr := s.nativeSessionAuthorized(rc, user, session, false); readErr != nil {
				return immediate(stateFailure(r.ID, readErr)), true
			} else if !allowed {
				return immediate(permissionDenied(r.ID, "nelvi.runtime.use")), true
			}
			provider, e := s.runtime.GetProvider(rc.Context, session.ProviderID)
			if e == nil && provider.State == runtimeprovider.ProviderOnline && !provider.LastSeenAt.Before(time.Now().UTC().Add(-s.cfg.RuntimeProviderTimeout)) && runtimeprovider.HasCapabilities(provider, session.RequiredCapabilities) && session.State != runtimeprovider.SessionStopping && session.State != runtimeprovider.SessionFailed && session.State != runtimeprovider.SessionTerminated && !runtimeprovider.NativeLifecycleCurrent(session, provider) {
				s.reconcileNativeRecovery(rc.Context, provider, session)
				session, resp = s.runtimeSessionForUser(rc.Context, r.ID, in.SessionID, user, canManage)
				if resp != nil {
					return immediate(*resp), true
				}
				if allowed, readErr := s.nativeSessionAuthorized(rc, user, session, false); readErr != nil {
					return immediate(stateFailure(r.ID, readErr)), true
				} else if !allowed {
					return immediate(permissionDenied(r.ID, "nelvi.runtime.use")), true
				}
			}
			if e != nil || !runtimeprovider.NativeLifecycleCurrent(session, provider) || provider.Kind != session.RuntimeKind || provider.State != runtimeprovider.ProviderOnline || provider.LastSeenAt.Before(time.Now().UTC().Add(-s.cfg.RuntimeProviderTimeout)) || provider.Metadata["developmentFixture"] == true || !runtimeprovider.HasCapabilities(provider, session.RequiredCapabilities) || !runtimeprovider.HasCapabilities(provider, []string{runtimeprovider.NativeSessionStatusCapability}) || (session.State != runtimeprovider.SessionRunning && session.State != runtimeprovider.SessionSuspended) {
				return immediate(runtimeUnavailable(r.ID, "Native session cannot be reattached.")), true
			}
			call, cancel := context.WithTimeout(rc.Context, s.cfg.RuntimeRequestTimeout)
			reply, e := s.runtimeClient.Action(call, provider, session.ID, runtimeprovider.NativeSessionStatusAction, nil)
			cancel()
			if e != nil || reply.State != session.State {
				return immediate(runtimeUnavailable(r.ID, "Native session state could not be verified.")), true
			}
		}
		if in.IncludeMetrics && session.Native != nil {
			observation := runtimeprovider.ResourceObservation{ObservedAt: time.Now().UTC()}
			provider, e := s.runtime.GetProvider(rc.Context, session.ProviderID)
			if e == nil && provider.Kind == session.RuntimeKind && !provider.LastSeenAt.Before(time.Now().UTC().Add(-s.cfg.RuntimeProviderTimeout)) && provider.Metadata["developmentFixture"] != true && runtimeprovider.HasCapabilities(provider, session.RequiredCapabilities) && runtimeprovider.HasCapabilities(provider, []string{runtimeprovider.NativeResourceMetricsCapability}) && (session.State == runtimeprovider.SessionRunning || session.State == runtimeprovider.SessionSuspended) {
				call, cancel := context.WithTimeout(rc.Context, s.cfg.RuntimeRequestTimeout)
				reply, e := s.runtimeClient.Action(call, provider, session.ID, runtimeprovider.NativeResourceMetricsAction, nil)
				cancel()
				if e == nil && reply.ResourceObservation != nil && reply.ResourceObservation.Available == (reply.ResourceObservation.Metrics != nil) {
					observation = *reply.ResourceObservation
				}
			}
			return immediate(protocol.OK(r.ID, struct {
				runtimeprovider.Session
				ResourceObservation runtimeprovider.ResourceObservation `json:"resourceObservation"`
			}{session, observation})), true
		}
		return immediate(protocol.OK(r.ID, session)), true
	case "runtime.sessions.create":
		var in struct {
			RuntimeKind  string   `json:"runtimeKind"`
			AppID        string   `json:"appId"`
			Capabilities []string `json:"capabilities"`
		}
		if err := decode(r.Params, &in); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		if strings.TrimSpace(in.RuntimeKind) == "" || len(in.Capabilities) == 0 {
			return immediate(invalidParams(r.ID, errors.New("runtimeKind und mindestens eine Capability sind erforderlich"))), true
		}
		var binding *runtimeprovider.NativeAppBinding
		kind := strings.ToLower(strings.TrimSpace(in.RuntimeKind))
		appID := strings.TrimSpace(in.AppID)
		fixture := kind == nar.AppTypeNativeLinux && appID == "org.nelvi.dev.native-fixture" && s.cfg.NativeFixtureStreamEnabled && !s.isConsumerWorkspace(rc.Context)
		if !s.workspaceAppAllowed(rc.Context, appID) || (s.isConsumerWorkspace(rc.Context) && appID == "org.nelvi.dev.native-fixture") {
			return immediate(consumerWorkspaceDenied(r.ID)), true
		}
		if s.narStore != nil {
			if resolved, err := s.narStore.AppComponent(appID, false); err == nil && resolved.Document != nil && resolved.Document.App != nil && resolved.Document.App.Type == nar.AppTypeNativeLinux {
				var allowed bool
				var readErr error
				binding, allowed, readErr = s.nativeAppBinding(rc, user, resolved)
				if readErr != nil {
					return immediate(stateFailure(r.ID, readErr)), true
				}
				if !allowed || kind != nar.AppTypeNativeLinux {
					return immediate(permissionDenied(r.ID, "nelvi.runtime.use")), true
				}
				in.Capabilities = installedNativeCapabilities()
				if binding.Spec.Network == "public-internet" {
					in.Capabilities = append(in.Capabilities, runtimeprovider.NativePublicInternetCapability)
				}
			}
		}
		if kind == nar.AppTypeNativeLinux && binding == nil && !fixture {
			return immediate(permissionDenied(r.ID, "nelvi.runtime.use")), true
		}
		if binding != nil {
			unlock, e := s.runtime.LockNativeLifecycle(rc.Context)
			if e != nil {
				return immediate(runtimeUnavailable(r.ID, "Native lifecycle operation unavailable; retry.")), true
			}
			defer unlock()
			if nar.IsNativeBuildReference(binding.Spec.Image) {
				app, e := s.narStore.AppComponent(appID, true)
				if e != nil || app.Document == nil || app.Document.App == nil || app.Component.SHA256 != binding.ArtifactSHA256 {
					return immediate(runtimeUnavailable(r.ID, "Native build package changed; reopen the app.")), true
				}
				current, ok := s.resolvedNativeAppSpec(app.Document.App.Native)
				if !ok || current != binding.Spec {
					return immediate(runtimeUnavailable(r.ID, "Native build image changed; reopen the app.")), true
				}
			}
		}
		selectionCapabilities := in.Capabilities
		if binding != nil {
			selectionCapabilities = append(append([]string(nil), in.Capabilities...), runtimeprovider.NativeSessionStatusCapability)
		}
		var provider runtimeprovider.Provider
		var err error
		if binding != nil && binding.RevisionSHA256 != "" {
			app, e := s.narStore.AppComponent(appID, true)
			if e != nil || app.Component.SHA256 != binding.ArtifactSHA256 || app.NativeAPKPublication.RevisionSHA256 != binding.RevisionSHA256 {
				return immediate(runtimeUnavailable(r.ID, "Native APK revision changed; reopen the app.")), true
			}
			provider, err = s.nativeAPKProvider(rc.Context)
			if err == nil && provider.ID != app.NativeAPKPublication.ProviderID {
				err = errors.New("native APK provider changed")
			}
			if err == nil {
				sessions, e := s.runtime.ListSessions(rc.Context, "", "")
				if e != nil {
					err = e
				} else {
					provider, err = runtimeprovider.SelectProvider([]runtimeprovider.Provider{provider}, sessions, in.RuntimeKind, selectionCapabilities)
				}
			}
		} else {
			provider, err = s.resolveRuntimeProvider(rc.Context, in.RuntimeKind, selectionCapabilities)
		}
		if err != nil {
			if binding != nil {
				return immediate(runtimeUnavailable(r.ID, "Installed native app launch is not enabled: no compatible provider.")), true
			}
			return immediate(runtimeUnavailable(r.ID, "Keine passende Runtime ist verfügbar.")), true
		}
		if (binding != nil && ((binding.RevisionSHA256 != "") != (provider.Metadata["nativeRuntimeContract"] == runtimeprovider.NativeRuntimeV2Contract) || provider.Metadata["developmentFixture"] == true)) || (binding == nil && runtimeprovider.HasCapabilities(provider, []string{installedNativeCapability})) || (fixture && provider.Metadata["developmentFixture"] != true) {
			return immediate(runtimeUnavailable(r.ID, "Incompatible native runtime provider.")), true
		}
		if code := s.nativeBuildRefreshGate(binding, provider); code != "" {
			return immediate(protocol.FailWith(r.ID, protocol.Error{Code: code, Message: "Native runtime image refresh required", Category: "application", Retryable: true})), true
		}
		var startup map[string]any
		if binding != nil {
			startup = map[string]any{"startupPhase": "preparing"}
		}
		session, err := s.runtime.CreateSession(rc.Context, runtimeprovider.Session{AccessScope: scope, Attachment: startup, ProviderID: provider.ID, RuntimeKind: strings.ToLower(strings.TrimSpace(in.RuntimeKind)), OrganizationID: user.OrganizationID, UserID: user.ID, AppID: strings.TrimSpace(in.AppID), State: runtimeprovider.SessionPending, RequiredCapabilities: in.Capabilities, Native: binding, NativeLifecycle: runtimeprovider.NativeProviderLifecycle(provider)})
		if err != nil {
			if errors.Is(err, runtimeprovider.ErrCapacity) {
				return immediate(runtimeUnavailable(r.ID, "Native runtime capacity exhausted.")), true
			}
			return immediate(runtimeFailure(r.ID, "RUNTIME_SESSION_CREATE_FAILED", err, false)), true
		}
		if binding != nil {
			s.broadcastRuntimeSessionUpdated(session)
			s.broadcastRuntimeProviderUpdated(rc.Context, provider)
			return immediate(protocol.OK(r.ID, session)), true
		}
		callCtx, cancel := context.WithTimeout(rc.Context, s.cfg.RuntimeRequestTimeout)
		defer cancel()
		reply, err := s.runtimeClient.Create(callCtx, provider, session)
		if err != nil {
			session.State = runtimeprovider.SessionFailed
			session.LastError = err.Error()
			session, _ = s.runtime.UpdateSession(context.Background(), session)
			return immediate(runtimeFailure(r.ID, "RUNTIME_PROVIDER_UNAVAILABLE", err, true)), true
		}
		if runtimeprovider.ValidSessionState(reply.State) {
			session.State = reply.State
		} else {
			session.State = runtimeprovider.SessionStarting
		}
		session.Attachment = reply.Attachment
		session, err = s.runtime.UpdateSession(rc.Context, session)
		if err != nil {
			return immediate(runtimeFailure(r.ID, "RUNTIME_SESSION_UPDATE_FAILED", err, false)), true
		}
		if session.Native != nil && session.State == runtimeprovider.SessionRunning && session.Native.Spec.Network == "public-internet" {
			session, err = s.finishNativeEgressActivation(rc.Context, provider, session)
			if err != nil {
				return immediate(runtimeFailure(r.ID, "NATIVE_EGRESS_ACTIVATION_FAILED", err, true)), true
			}
		}
		s.broadcastRuntimeSessionUpdated(session)
		s.broadcastRuntimeProviderUpdated(rc.Context, provider)
		return immediate(protocol.OK(r.ID, session)), true
	case "runtime.sessions.start", "runtime.sessions.attach", "runtime.sessions.resize", "runtime.sessions.suspend", "runtime.sessions.terminate", "runtime.native.admin.action":
		administrative := r.Method == "runtime.native.admin.action"
		var in struct {
			SessionID string         `json:"sessionId"`
			Payload   map[string]any `json:"payload"`
			Action    string         `json:"action"`
		}
		if err := decode(r.Params, &in); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		session, resp := s.runtimeSessionForUser(rc.Context, r.ID, in.SessionID, user, canManage)
		if resp != nil {
			return immediate(*resp), true
		}
		action := strings.TrimPrefix(r.Method, "runtime.sessions.")
		if administrative {
			if !canManage || session.Native == nil || len(in.Payload) != 0 || (in.Action != "start" && in.Action != "suspend" && in.Action != "terminate") {
				return immediate(permissionDenied(r.ID, "nelvi.runtime.manage")), true
			}
			action = in.Action
		}
		result := func(item runtimeprovider.Session) protocol.Response {
			if administrative {
				return protocol.OK(r.ID, NativeSessionStateView{ID: item.ID, State: item.State})
			}
			return protocol.OK(r.ID, item)
		}
		if session.Native != nil {
			unlock, e := s.runtime.LockNativeLifecycle(rc.Context)
			if e != nil {
				return immediate(runtimeUnavailable(r.ID, "Native lifecycle operation unavailable; retry.")), true
			}
			defer unlock()
			// Re-read after acquiring the lifecycle lock: reconciliation may have terminated it.
			session, resp = s.runtimeSessionForUser(rc.Context, r.ID, in.SessionID, user, canManage)
			if resp != nil {
				return immediate(*resp), true
			}
			if (session.State == runtimeprovider.SessionTerminated || session.State == runtimeprovider.SessionFailed) && action != "terminate" {
				return immediate(runtimeUnavailable(r.ID, "Native session is not active.")), true
			}
		}
		if administrative && ((action == "start" && session.State != runtimeprovider.SessionSuspended) || (action == "suspend" && session.State != runtimeprovider.SessionRunning)) {
			return immediate(runtimeUnavailable(r.ID, "Native session state does not permit this action.")), true
		}
		bindingCurrent := true
		if administrative && action != "terminate" {
			var readErr error
			bindingCurrent, readErr = s.nativeLoginBindingCurrent(rc.Context, session)
			if readErr != nil {
				return immediate(stateFailure(r.ID, readErr)), true
			}
		}
		allowed := true
		if !administrative {
			var readErr error
			allowed, readErr = s.nativeSessionAuthorized(rc, user, session, action == "terminate")
			if readErr != nil {
				return immediate(stateFailure(r.ID, readErr)), true
			}
		}
		if !allowed || !bindingCurrent {
			return immediate(permissionDenied(r.ID, "nelvi.runtime.use")), true
		}
		if session.Native != nil && action != "resize" && len(in.Payload) != 0 {
			return immediate(invalidParams(r.ID, errors.New("native session action does not accept extra payload"))), true
		}
		if session.Native != nil && (action == "attach" || action == "resize") && session.State != runtimeprovider.SessionRunning {
			return immediate(runtimeUnavailable(r.ID, "Native session is not running.")), true
		}
		if session.Native != nil && action == "terminate" && session.State == runtimeprovider.SessionTerminated {
			return immediate(result(session)), true
		}
		if session.Native != nil && action == "terminate" && session.State == runtimeprovider.SessionPending && session.Attachment["startupPhase"] == "preparing" {
			// No physical create was issued: the canonical lock fences the intent.
			session.State = runtimeprovider.SessionTerminated
			session.Attachment = nil
			updated, e := s.runtime.UpdateSession(rc.Context, session)
			if e != nil {
				return immediate(runtimeFailure(r.ID, "RUNTIME_SESSION_UPDATE_FAILED", e, true)), true
			}
			s.broadcastRuntimeSessionUpdated(updated)
			return immediate(result(updated)), true
		}
		if session.Native != nil && action != "terminate" && (session.NativeLifecycle.RecoveryTarget != "" || session.State == runtimeprovider.SessionStarting || session.State == runtimeprovider.SessionStopping || session.State == runtimeprovider.SessionPending) {
			return immediate(runtimeUnavailable(r.ID, "Native session lifecycle is in progress.")), true
		}
		if session.Native != nil && action == "terminate" && (session.State == runtimeprovider.SessionRunning || session.State == runtimeprovider.SessionSuspended || session.State == runtimeprovider.SessionStarting || session.State == runtimeprovider.SessionPending) {
			if session.State == runtimeprovider.SessionPending {
				session.State = runtimeprovider.SessionFailed
			} else {
				session.State = runtimeprovider.SessionStopping
			}
			session.NativeLifecycle.RecoveryTarget = ""
			var err error
			session, err = s.runtime.UpdateSession(rc.Context, session)
			if err != nil {
				return immediate(runtimeFailure(r.ID, "RUNTIME_SESSION_UPDATE_FAILED", err, true)), true
			}
			s.broadcastRuntimeSessionUpdated(session)
		}
		provider, err := s.runtime.GetProvider(rc.Context, session.ProviderID)
		if err != nil {
			if session.Native != nil && action == "terminate" && session.State == runtimeprovider.SessionStopping {
				return immediate(result(session)), true
			}
			return immediate(runtimeUnavailable(r.ID, "Zugeordneter Runtime Provider ist nicht verfügbar.")), true
		}
		if provider.LastSeenAt.Before(time.Now().UTC().Add(-s.cfg.RuntimeProviderTimeout)) {
			if session.Native != nil && action == "terminate" && session.State == runtimeprovider.SessionStopping {
				return immediate(result(session)), true
			}
			return immediate(runtimeUnavailable(r.ID, "Zugeordneter Runtime Provider ist offline.")), true
		}
		if session.Native != nil && action != "terminate" && !runtimeprovider.NativeLifecycleCurrent(session, provider) {
			return immediate(runtimeUnavailable(r.ID, "Native provider recovery is pending.")), true
		}
		if session.Native != nil && (provider.Metadata["developmentFixture"] == true || !runtimeprovider.HasCapabilities(provider, session.RequiredCapabilities)) {

			return immediate(runtimeUnavailable(r.ID, "Incompatible native runtime provider.")), true
		}
		if session.Native == nil && session.RuntimeKind == nar.AppTypeNativeLinux && provider.Metadata["developmentFixture"] != true {
			return immediate(runtimeUnavailable(r.ID, "Incompatible native fixture provider.")), true
		}
		if action == "resize" && session.RuntimeKind == "native-linux" {
			if _, err := runtimeprovider.ParseNativeDisplaySize(in.Payload); err != nil {
				return immediate(invalidParams(r.ID, err)), true
			}
		}
		callCtx, cancel := context.WithTimeout(rc.Context, s.cfg.RuntimeRequestTimeout)
		defer cancel()
		previousState := session.State
		durableIntent := session.Native != nil && session.NativeLifecycle.Known() && (action == "suspend" || action == "start") && ((action == "suspend" && previousState == runtimeprovider.SessionRunning) || (action == "start" && previousState == runtimeprovider.SessionSuspended))
		if durableIntent {
			session.NativeLifecycle.RecoveryTarget = runtimeprovider.SessionRunning
			if action == "suspend" {
				session.NativeLifecycle.RecoveryTarget = runtimeprovider.SessionSuspended
			}
			session, err = s.runtime.UpdateSession(rc.Context, session)
			if err != nil {
				return immediate(runtimeFailure(r.ID, "RUNTIME_SESSION_UPDATE_FAILED", err, true)), true
			}
		}

		reply, err := s.nativeLifecycleAction(callCtx, provider, &session, action, in.Payload)
		if err != nil {
			return immediate(runtimeFailure(r.ID, "RUNTIME_ACTION_FAILED", err, true)), true
		}
		if durableIntent && reply.State != session.NativeLifecycle.RecoveryTarget {
			return immediate(runtimeUnavailable(r.ID, "Native lifecycle result not verified; recovery pending.")), true
		}
		if runtimeprovider.ValidSessionState(reply.State) {
			session.State = reply.State
		} else {
			session.State = defaultStateForRuntimeAction(action, session.State)
		}
		if reply.Attachment != nil {
			session.Attachment = reply.Attachment
		}
		session.LastError = ""
		session, err = s.runtime.UpdateSession(rc.Context, session)
		if err != nil {
			return immediate(runtimeFailure(r.ID, "RUNTIME_SESSION_UPDATE_FAILED", err, false)), true
		}
		if action == "start" && previousState != runtimeprovider.SessionRunning && session.Native != nil && session.Native.Spec.Network == "public-internet" {
			session, err = s.finishNativeEgressActivation(rc.Context, provider, session)
			if err != nil {
				return immediate(runtimeFailure(r.ID, "NATIVE_EGRESS_ACTIVATION_FAILED", err, true)), true
			}
		}
		if durableIntent {
			session.NativeLifecycle.RecoveryTarget = ""
			session, err = s.runtime.UpdateSession(rc.Context, session)
			if err != nil {
				return immediate(runtimeFailure(r.ID, "RUNTIME_SESSION_UPDATE_FAILED", err, true)), true
			}
		}
		s.broadcastRuntimeSessionUpdated(session)
		s.broadcastRuntimeProviderUpdated(rc.Context, provider)
		return immediate(result(session)), true
	default:
		return immediate(notFound(r.ID, "METHOD_NOT_FOUND", "Unbekannte Runtime-Provider-Methode.")), true
	}
}

func (s *Server) activeRuntimeProviders(ctx context.Context) ([]runtimeprovider.Provider, error) {
	providers, err := s.runtime.ListProviders(ctx, time.Now().UTC().Add(-s.cfg.RuntimeProviderTimeout))
	if err != nil {
		return nil, err
	}
	if disabledNativeProviderID() == "" {
		return providers, nil
	}
	visible := make([]runtimeprovider.Provider, 0, len(providers))
	for _, p := range providers {
		if p.Kind == "native-linux" && (p.Metadata["managedNative"] == true || runtimeprovider.HasCapabilities(p, []string{installedNativeCapability})) {
			continue
		}
		visible = append(visible, p)
	}
	return visible, nil
}
func (s *Server) resolveRuntimeProvider(ctx context.Context, kind string, caps []string) (runtimeprovider.Provider, error) {
	providers, err := s.activeRuntimeProviders(ctx)
	if err != nil {
		return runtimeprovider.Provider{}, err
	}
	sessions, err := s.runtime.ListSessions(ctx, "", "")
	if err != nil {
		return runtimeprovider.Provider{}, err
	}
	return runtimeprovider.SelectProvider(s.workspaceRuntimeProviders(ctx, providers), sessions, kind, caps)
}

// Consumer clients may resolve and use ordinary runtimes, not development
// fixtures. Keep the provider registry shared with the administrative ingress.
func (s *Server) workspaceRuntimeProviders(ctx context.Context, providers []runtimeprovider.Provider) []runtimeprovider.Provider {
	if !s.isConsumerWorkspace(ctx) {
		return providers
	}
	visible := make([]runtimeprovider.Provider, 0, len(providers))
	for _, provider := range providers {
		if provider.Metadata["developmentFixture"] != true {
			visible = append(visible, provider)
		}
	}
	return visible
}

func (s *Server) consumerRuntimeSessionAllowed(ctx context.Context, user store.PublicUser, session runtimeprovider.Session) bool {
	if !s.isConsumerWorkspace(ctx) {
		return true
	}
	scope, ok := ctx.Value(workspaceAccessScopeKey{}).(string)
	return ok && scope != "" && scope == session.AccessScope && session.UserID == user.ID && session.OrganizationID == user.OrganizationID && s.workspaceAppAllowed(ctx, session.AppID) && session.AppID != "org.nelvi.dev.native-fixture"
}

func (s *Server) runtimeSessionForUser(ctx context.Context, requestID, sessionID string, user store.PublicUser, canManage bool) (runtimeprovider.Session, *protocol.Response) {
	session, err := s.runtime.GetSession(ctx, sessionID)
	if err != nil {
		r := notFound(requestID, "RUNTIME_SESSION_NOT_FOUND", "Runtime-Sitzung wurde nicht gefunden.")
		return runtimeprovider.Session{}, &r
	}
	if !s.consumerRuntimeSessionAllowed(ctx, user, session) {
		r := consumerWorkspaceDenied(requestID)
		return runtimeprovider.Session{}, &r
	}
	var orgCondition5 bool
	var orgReadErr5 error
	orgCondition5, orgReadErr5 = s.organizationScopeAllowed(ctx, user, session.OrganizationID)
	if orgReadErr5 != nil {
		r := stateFailure(requestID, orgReadErr5)
		return runtimeprovider.Session{}, &r
	}
	orgCondition5 = !orgCondition5
	if orgCondition5 {
		r := permissionDenied(requestID, "nelvi.runtime.manage")
		return runtimeprovider.Session{}, &r
	}
	if !canManage && (session.UserID != user.ID || session.OrganizationID != user.OrganizationID || (isAdminWorkspace(ctx) && session.AccessScope != "admin")) {
		r := permissionDenied(requestID, "nelvi.runtime.manage")
		return runtimeprovider.Session{}, &r
	}
	return session, nil
}

func (s *Server) runtimeSessionsInScope(ctx context.Context, user store.PublicUser, sessions []runtimeprovider.Session) ([]runtimeprovider.Session, error) {
	out := make([]runtimeprovider.Session, 0, len(sessions))
	for _, session := range sessions {
		if !s.consumerRuntimeSessionAllowed(ctx, user, session) {
			continue
		}
		var orgCondition6 bool
		var orgReadErr6 error
		orgCondition6, orgReadErr6 = s.organizationScopeAllowed(ctx, user, session.OrganizationID)
		if orgReadErr6 != nil {
			return nil, orgReadErr6
		}
		if orgCondition6 {
			orgCondition6 = (session.Native == nil || (session.UserID == user.ID && session.OrganizationID == user.OrganizationID))
		}
		if orgCondition6 {
			out = append(out, session)
		}
	}
	return out, nil
}
func runtimeUnavailable(id, message string) protocol.Response {
	return protocol.FailWith(id, protocol.Error{Code: "RUNTIME_UNAVAILABLE", Message: message, Category: "application", Retryable: true})
}
func runtimeFailure(id, code string, err error, retry bool) protocol.Response {
	return failureResponse(id, protocol.Error{Code: code, Message: err.Error(), Category: "application", Retryable: retry}, err)
}
func defaultStateForRuntimeAction(action, current string) string {
	switch action {
	case "start":
		return runtimeprovider.SessionStarting
	case "suspend":
		return runtimeprovider.SessionSuspended
	case "terminate":
		return runtimeprovider.SessionStopping
	case "attach", "resize":
		return current
	}
	return current
}

func (s *Server) broadcastRuntimeProviderUpdated(ctx context.Context, provider runtimeprovider.Provider) {
	sessions, err := s.runtime.ListSessions(ctx, "", "")
	if err != nil {
		s.broadcast("nelvi.runtime.provider.updated", map[string]any{"provider": provider})
		return
	}
	views := providerViews([]runtimeprovider.Provider{provider}, sessions, true)
	if len(views) == 1 {
		s.broadcast("nelvi.runtime.provider.updated", views[0])
	}
}

func providerViews(providers []runtimeprovider.Provider, sessions []runtimeprovider.Session, includeInternal bool) []map[string]any {
	counts := map[string]int{}
	reserved := map[string]int{}
	for _, s := range sessions {
		if runtimeprovider.IsActiveSessionState(s.State) {
			counts[s.ProviderID]++
		}
		if runtimeprovider.ReservesCapacity(s) {
			reserved[s.ProviderID]++
		}
	}
	out := make([]map[string]any, 0, len(providers))
	for _, p := range providers {
		out = append(out, map[string]any{"provider": runtimeProviderForUser(p, includeInternal), "activeSessions": counts[p.ID], "reservedSessions": reserved[p.ID]})
	}
	return out
}

func runtimeProviderForUser(p runtimeprovider.Provider, includeInternal bool) runtimeprovider.Provider {
	if includeInternal {
		return p
	}
	p.NodeID = ""
	p.Endpoint = ""
	p.Metadata = nil
	return p
}

func (s *Server) broadcastRuntimeSessionUpdated(session runtimeprovider.Session) {
	if session.Native == nil {
		_, _ = s.publishEvent("", "nelvi.runtime.session.updated", session.OrganizationID, session)
	} else {
		_, _ = s.publishEvent("", "nelvi.runtime.session.updated", session.OrganizationID, map[string]any{"nativeChanged": true, "ownerId": session.UserID, "accessScope": session.AccessScope})
	}
	// Native window/session bindings are private to the owning shell. The
	// shell reads its session over the authorized request path, not the event bus.
}

func (s *Server) readNativeAdminDiagnostics(rc *requestContext, user store.PublicUser, canManage bool) protocol.Response {
	r := rc.request
	raw := r.Method == "runtime.native.admin.diagnostics.raw"
	permissionAuthority1, permissionAuthorityErr1 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
	if permissionAuthorityErr1 != nil {
		return stateFailure(rc.request.ID, permissionAuthorityErr1)
	}
	if !permissionAuthority1.Found {
		return permissionDenied(rc.request.ID, "authenticated identity")
	}
	user = permissionAuthority1.User
	if !canManage || !authz.DecideSnapshot(permissionAuthority1, "nelvi.runtime.manage").Allowed || (raw && (!platformRootAdmin(user) || !authz.DecideSnapshot(permissionAuthority1, "nelvi.platform.manage").Allowed)) {
		return permissionDenied(r.ID, "nelvi.runtime.manage")
	}
	var in struct {
		SessionID string `json:"sessionId"`
	}
	if e := decode(r.Params, &in); e != nil {
		return invalidParams(r.ID, e)
	}
	ctx, cancel := context.WithTimeout(rc.Context, s.cfg.RuntimeRequestTimeout)
	defer cancel()
	unlock, e := s.runtime.LockNativeLifecycle(ctx)
	if e != nil {
		return runtimeUnavailable(r.ID, "Native diagnostics unavailable.")
	}
	defer unlock()
	item, resp := s.runtimeSessionForUser(ctx, r.ID, in.SessionID, user, true)
	if resp != nil {
		return *resp
	}
	if item.Native == nil || (raw && item.State != runtimeprovider.SessionTerminated && item.State != runtimeprovider.SessionFailed) {
		return runtimeUnavailable(r.ID, "Native diagnostics unavailable.")
	}
	p, e := s.runtime.GetProvider(ctx, item.ProviderID)
	if e != nil || p.State != runtimeprovider.ProviderOnline || p.Metadata["nativeRuntimeContract"] != runtimeprovider.NativeRuntimeV2Contract || !runtimeprovider.NativeProviderLifecycle(p).Known() || !s.installedProviderEnabled(p) {
		return runtimeUnavailable(r.ID, "Native diagnostics unavailable.")
	}
	action := runtimeprovider.NativeDiagnosticsAction
	if raw {
		action = runtimeprovider.NativeRawDiagnosticsAction
	}
	reply, e := s.runtimeClient.NativeAction(ctx, p, item, action, nil)
	if e != nil || reply.NativeDiagnostic == nil || reply.NativeDiagnostic.ID != item.ID {
		return runtimeUnavailable(r.ID, "Native diagnostics unavailable.")
	}
	d := reply.NativeDiagnostic
	if (!raw && (d.RawAvailable || len(d.RawOutput) != 0)) || len(d.RawOutput) > 65536 || d.Revision != item.Native.RevisionSHA256 {
		return runtimeUnavailable(r.ID, "Native diagnostics unavailable.")
	}
	if raw {
		if d.Gateway != nil || d.GatewayStatus != "" {
			return runtimeUnavailable(r.ID, "Native diagnostics unavailable.")
		}
		return protocol.OK(r.ID, map[string]any{"id": d.ID, "rawAvailable": d.RawAvailable, "rawOutput": d.RawOutput, "rawText": string(d.RawOutput)})
	}
	gateway := networkgateway.NativeGatewayDiagnostic{GatewayStatus: d.GatewayStatus, Gateway: d.Gateway}
	if gateway.ValidateFor("session", item.ID) != nil || (item.Native.Spec.Network == "none") != (gateway.GatewayStatus == "not-applicable") {
		return runtimeUnavailable(r.ID, "Native diagnostics unavailable.")
	}
	return protocol.OK(r.ID, map[string]any{"id": d.ID, "revision": d.Revision, "phase": d.Phase, "stage": d.Stage, "component": d.Component, "code": d.Code, "observedAt": d.ObservedAt, "exitCode": d.ExitCode, "signal": d.Signal, "cleanupComplete": d.CleanupComplete, "resources": d.Resources, "cpuStat": d.Resources["cpu.stat"], "memoryEvents": d.Resources["memory.events"], "pidEvents": d.Resources["pids.events"], "ioStat": d.Resources["io.stat"], "gatewayStatus": gateway.GatewayStatus, "gateway": gateway.Gateway})
}
