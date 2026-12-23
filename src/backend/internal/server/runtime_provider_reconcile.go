package server

import (
	"context"
	"errors"
	"sort"
	"time"

	"nelvi/internal/runtimeprovider"
	"nelvi/internal/workspace"
)

const runtimeProviderUnavailableError = "runtime provider unavailable"

// reconcileRuntimeProviders converts stale provider heartbeats into a stable
// control-plane state. Provider rows are intentionally retained for diagnosis;
// they are simply excluded from discovery by the heartbeat cutoff. Sessions
// assigned to a provider that disappeared cannot remain indefinitely active.
func (s *Server) reconcileRuntimeProviders(ctx context.Context) {
	if s.runtime == nil {
		return
	}
	providers, err := s.runtime.ListProviders(ctx, time.Time{})
	if err != nil {
		return
	}
	defer s.reconcileInstalledNativeSessions(ctx)
	defer s.reconcileNativeInventory(ctx, providers)
	cutoff := time.Now().UTC().Add(-s.cfg.RuntimeProviderTimeout)
	for _, provider := range providers {
		if provider.LastSeenAt.Before(cutoff) {
			if provider.NodeID != "" && s.cluster != nil {
				_ = s.cluster.Remove(ctx, provider.NodeID)
			}
			s.failRuntimeSessionsForProvider(ctx, provider.ID, runtimeProviderUnavailableError)
		}
	}
}

func (s *Server) failRuntimeSessionsForProvider(ctx context.Context, providerID, reason string) {
	if s.runtime == nil || providerID == "" {
		return
	}
	sessions, err := s.runtime.ListSessions(ctx, "", "")
	if err != nil {
		return
	}
	changed := false
	for _, session := range sessions {
		if session.ProviderID != providerID || session.Native != nil || !runtimeprovider.IsActiveSessionState(session.State) {
			continue
		}
		session.State = runtimeprovider.SessionFailed
		session.LastError = reason
		if updated, err := s.runtime.UpdateSession(ctx, session); err == nil {
			changed = true
			s.broadcastRuntimeSessionUpdated(updated)
		}
	}
	if changed {
		if provider, err := s.runtime.GetProvider(ctx, providerID); err == nil {
			s.broadcastRuntimeProviderUpdated(ctx, provider)
		}
	}
}

// Reuse the canonical login store and runtime registry. Failed sessions are
// retried as well: a failed create response or stale heartbeat does not prove
// that the corresponding container was removed. Never claim termination on
// an absent provider, transport error or ambiguous response.
func (s *Server) reconcileInstalledNativeSessions(ctx context.Context) {
	// The existing reconciliation loop must not wait behind an app launch.
	unlock, lockErr := s.runtime.LockNativeLifecycle(ctx)
	if lockErr != nil {
		return
	}
	defer unlock()
	// Bound work on the existing Core maintenance loop; later ticks retry.
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	sessions, err := s.runtime.ListSessions(ctx, "", "")
	if err != nil {
		return
	}
	// Resume after the last attempted session even when a provider exhausts
	// the tick budget. A stable ID order prevents older failures starving others.
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].ID < sessions[j].ID })
	start := sort.Search(len(sessions), func(i int) bool { return sessions[i].ID > s.nativeReconcileCursor })
	for i := 0; i < len(sessions); i++ {
		if ctx.Err() != nil {
			return
		}
		item := sessions[(start+i)%len(sessions)]
		if item.Native == nil || item.State == runtimeprovider.SessionTerminated {
			continue
		}
		s.nativeReconcileCursor = item.ID
		bindingCurrent, readErr := s.nativeLoginBindingCurrent(ctx, item)
		if readErr != nil {
			continue
		}
		var failure string
		if item.State == runtimeprovider.SessionPending && (item.Attachment["startupPhase"] == "preparing" || item.Attachment["startupPhase"] == "creating") && bindingCurrent {
			provider, e := s.runtime.GetProvider(ctx, item.ProviderID)
			if e != nil || provider.State != runtimeprovider.ProviderOnline || provider.LastSeenAt.Before(time.Now().UTC().Add(-s.cfg.RuntimeProviderTimeout)) || provider.Metadata["developmentFixture"] == true || provider.Kind != item.RuntimeKind || !runtimeprovider.HasCapabilities(provider, item.RequiredCapabilities) || !runtimeprovider.HasCapabilities(provider, []string{runtimeprovider.NativeSessionStatusCapability}) {
				continue
			}
			s.reconcileNativeStartup(parent, provider, item)
			return
		}
		if item.State != runtimeprovider.SessionFailed && item.State != runtimeprovider.SessionPending && item.State != runtimeprovider.SessionStopping && bindingCurrent {
			provider, e := s.runtime.GetProvider(ctx, item.ProviderID)
			if e != nil || provider.State != runtimeprovider.ProviderOnline || provider.LastSeenAt.Before(time.Now().UTC().Add(-s.cfg.RuntimeProviderTimeout)) || provider.Metadata["developmentFixture"] == true || provider.Kind != item.RuntimeKind || !runtimeprovider.HasCapabilities(provider, item.RequiredCapabilities) || !runtimeprovider.HasCapabilities(provider, []string{runtimeprovider.NativeSessionStatusCapability}) {
				continue
			}
			if s.reconcileNativeRecovery(parent, provider, item) {
				return
			}
			if item.State == runtimeprovider.SessionStarting {
				s.reconcileNativeStartup(parent, provider, item)
				return
			}
			reply, e := s.runtimeClient.Action(ctx, provider, item.ID, runtimeprovider.NativeSessionStatusAction, nil)
			if e != nil || !runtimeprovider.ValidSessionState(reply.State) {
				continue
			}
			if reply.State == item.State {
				continue
			}
			// Never restore a logical Running state from a physical process alone.
			failure = "native container state differs from the recorded session"
		}
		// Close the logical stream/action authorization even if the physical
		// cleanup fails, then retain the session for retry.
		if item.State != runtimeprovider.SessionFailed {
			previous := item.State
			item.State = runtimeprovider.SessionFailed
			item.NativeLifecycle.RecoveryTarget = ""
			// Pending without an in-flight local create is an interrupted launch.
			if failure != "" {
				item.LastError = failure
			} else if previous == runtimeprovider.SessionStopping {
				item.LastError = "native termination interrupted"
			} else if !bindingCurrent {
				item.LastError = "native login or app authorization revoked"
			} else {
				item.LastError = "native launch interrupted"
			}
			item.Attachment = nil
			item, err = s.runtime.UpdateSession(ctx, item)
			if err != nil {
				continue
			}
			s.broadcastRuntimeSessionUpdated(item)
		}
		provider, err := s.runtime.GetProvider(ctx, item.ProviderID)
		if err != nil || provider.LastSeenAt.Before(time.Now().UTC().Add(-s.cfg.RuntimeProviderTimeout)) || provider.Metadata["developmentFixture"] == true || provider.Kind != item.RuntimeKind || !runtimeprovider.HasCapabilities(provider, item.RequiredCapabilities) {
			continue
		}
		reply, err := s.nativeLifecycleAction(ctx, provider, &item, "terminate", nil)
		if err != nil || reply.State != runtimeprovider.SessionTerminated {
			continue
		}
		item.State = runtimeprovider.SessionTerminated
		item.Attachment = nil
		// Retain a failed launch diagnosis after physical cleanup.
		if updated, err := s.runtime.UpdateSession(ctx, item); err == nil {
			s.broadcastRuntimeSessionUpdated(updated)
			s.broadcastRuntimeProviderUpdated(ctx, provider)
		}
	}
}

func (s *Server) nativeLoginBindingCurrent(ctx context.Context, item runtimeprovider.Session) (bool, error) {
	sessions, err := s.store.ListSessions(ctx, item.UserID)
	if err != nil {
		return false, err
	}
	user, ok, err := s.store.ContextualUser(ctx, item.UserID, item.OrganizationID)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, nil
	}
	if item.Native == nil {
		return false, nil
	}
	if item.Native.HasWorkspaceAdmission() {
		ws, err := s.workspace.GetSession(ctx, item.Native.WorkspaceSessionID)
		if errors.Is(err, workspace.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if ws.UserID != user.ID || ws.OrganizationID != user.OrganizationID || ws.Status == workspace.StatusEnded || ws.AccessScope != item.AccessScope {
			return false, nil
		}
		allowed, err := s.persistedWorkspaceAccessAllowed(ctx, user, ws.AccessScope)
		if err != nil || !allowed {
			return false, err
		}
	} else {
		allowed, err := s.persistedWorkspaceAccessAllowed(ctx, user, item.AccessScope)
		if err != nil || !allowed {
			return false, err
		}
	}
	for _, auth := range sessions {
		if auth.OrganizationID == item.OrganizationID && nativeAuthDigest(auth.ID) == item.Native.AuthSessionSHA256 {
			return s.nativeBindingCurrent(ctx, user, item, auth.ID)
		}
	}
	return false, nil
}

// Reconcile only the explicitly managed native provider. Re-read the canonical
// Registry for every physical candidate; transport/database errors are not
// evidence of absence. Never remove a reserved or foreign-owned session.
func (s *Server) reconcileNativeInventory(ctx context.Context, providers []runtimeprovider.Provider) {
	unlock, lockErr := s.runtime.LockNativeLifecycle(ctx)
	if lockErr != nil {
		return
	}
	defer unlock()
	eligible := make([]runtimeprovider.Provider, 0, len(providers))
	for _, p := range providers {
		if p.Kind == "native-linux" && p.State == runtimeprovider.ProviderOnline && p.Metadata["managedNative"] == true && p.Metadata["developmentFixture"] != true && p.LastSeenAt.After(time.Now().UTC().Add(-s.cfg.RuntimeProviderTimeout)) && runtimeprovider.HasCapabilities(p, []string{runtimeprovider.NativeInventoryCapability}) && s.installedProviderEnabled(p) {
			eligible = append(eligible, p)
		}
	}
	if len(eligible) == 0 {
		return
	}
	sort.Slice(eligible, func(i, j int) bool { return eligible[i].ID < eligible[j].ID })
	next := sort.Search(len(eligible), func(i int) bool { return eligible[i].ID > s.nativeInventoryCursor })
	p := eligible[next%len(eligible)]
	s.nativeInventoryCursor = p.ID
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	items, err := s.runtimeClient.NativeInventory(ctx, p)
	if err != nil || len(items) > 64 {
		return
	}
	for _, item := range items {
		if ctx.Err() != nil {
			return
		}
		if !runtimeprovider.ValidNativeStreamID(item.SessionID) {
			continue
		}
		session, e := s.runtime.GetSession(ctx, item.SessionID)
		if e != nil && !errors.Is(e, runtimeprovider.ErrNotFound) {
			continue
		}
		if e == nil && (session.State != runtimeprovider.SessionTerminated || session.ProviderID != p.ID || !runtimeprovider.NativeInventoryMatches(item, session)) {
			continue
		}
		// The Controller's existing terminate action re-verifies ownership and
		// container removal. It never removes persistent profile volumes.
		_, _ = s.runtimeClient.NativeOrphanAction(ctx, p, item)
	}
}

// Caller holds the canonical lifecycle lock. Each observation is bounded;
// the persistent starting state has no wall-clock deadline while the process
// is alive. Authorization, termination and provider generation are unchanged.
func (s *Server) reconcileNativeStartup(parent context.Context, provider runtimeprovider.Provider, item runtimeprovider.Session) {
	if !runtimeprovider.NativeLifecycleCurrent(item, provider) {
		item.State = runtimeprovider.SessionFailed
		item.LastError = "NATIVE_START_PROVIDER_CHANGED"
		item.Attachment = nil
		if updated, err := s.runtime.UpdateSession(parent, item); err == nil {
			s.broadcastRuntimeSessionUpdated(updated)
		}
		return
	}
	ctx, cancel := context.WithTimeout(parent, s.cfg.RuntimeRequestTimeout)
	defer cancel()
	if item.State == runtimeprovider.SessionPending && item.Attachment["startupPhase"] == "preparing" {
		// Write the attempt before sending Create. A lost response is observed,
		// not blindly repeated; only the exact physical session may be adopted.
		item.Attachment = map[string]any{"startupPhase": "creating"}
		var err error
		item, err = s.runtime.UpdateSession(ctx, item)
		if err != nil {
			return
		}
		_, err = s.runtimeClient.Create(ctx, provider, item)
		if err != nil {
			s.broadcastRuntimeSessionUpdated(item)
			return
		}
		// The provider accepted the request; an independent startup observation
		// on a later tick determines readiness.
		item.State = runtimeprovider.SessionStarting
		item.Attachment = map[string]any{"startupPhase": "graphics"}
		if updated, e := s.runtime.UpdateSession(parent, item); e == nil {
			s.broadcastRuntimeSessionUpdated(updated)
		}
		return
	}
	reply, err := s.nativeLifecycleAction(ctx, provider, &item, runtimeprovider.NativeStartupStatusAction, nil)
	if err != nil {
		return
	} // no physical evidence: keep the durable intent
	switch reply.State {
	case runtimeprovider.SessionStarting:
		phase, _ := reply.Attachment["startupPhase"].(string)
		if phase != "preparing" && phase != "graphics" && phase != "egress" && phase != "application" {
			return
		}
		if item.State == runtimeprovider.SessionStarting && item.Attachment["startupPhase"] == phase {
			return
		}
		item.State = runtimeprovider.SessionStarting
		item.Attachment = map[string]any{"startupPhase": phase}
	case runtimeprovider.SessionRunning:
		item.State = runtimeprovider.SessionRunning
		item.Attachment = nil
		item.LastError = ""
		// Use the existing durable recovery fence until Egress is authorized.
		// No attach/resize is permitted while the recovery target is present.
		if item.Native.Spec.Network == "public-internet" && item.NativeLifecycle.Known() {
			item.NativeLifecycle.RecoveryTarget = runtimeprovider.SessionRunning
		}
	case runtimeprovider.SessionStopping:
		if reply.Error != "NATIVE_START_PROCESS_EXITED" {
			return
		}
		item.State = runtimeprovider.SessionFailed
		item.LastError = reply.Error
		item.Attachment = nil
	case runtimeprovider.SessionFailed, runtimeprovider.SessionTerminated, runtimeprovider.SessionSuspended:
		if item.State == runtimeprovider.SessionPending && reply.State != runtimeprovider.SessionFailed {
			item.LastError = "NATIVE_START_PREPARATION_FAILED"
		} else {
			item.LastError = "NATIVE_START_PROCESS_EXITED"
			if runtimeprovider.ValidNativeDiagnosticCode(reply.Error) {
				item.LastError = reply.Error
			}
		}
		item.State = runtimeprovider.SessionFailed
		item.Attachment = nil
	default:
		return
	}
	item, err = s.runtime.UpdateSession(ctx, item)
	if err != nil {
		return
	}
	if item.State == runtimeprovider.SessionRunning && item.Native.Spec.Network == "public-internet" {
		if item.NativeLifecycle.RecoveryTarget != "" {
			s.reconcileNativeRecovery(parent, provider, item)
			return
		}
		item, err = s.finishNativeEgressActivation(parent, provider, item)
		if err != nil {
			return
		}
	}
	s.broadcastRuntimeSessionUpdated(item)
	s.broadcastRuntimeProviderUpdated(parent, provider)
}
