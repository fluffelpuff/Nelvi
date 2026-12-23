package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"nelvi/internal/runtimeprovider"
)

// Check the revision while the controller owns its physical lifecycle mutex.
// A late RPC cannot mutate a newer session after loss of a Core advisory lock.
func (s *Server) nativeLifecycleAuthorized(ctx context.Context, proof runtimeprovider.NativeLifecycleAuthorization) bool {
	if s.runtime == nil || !runtimeprovider.ValidNativeStreamID(proof.SessionID) || !proof.Generation.Known() || proof.Generation.RecoveryTarget != "" {
		return false
	}
	p, err := s.runtime.GetProvider(ctx, proof.ProviderID)
	if err != nil || p.State != runtimeprovider.ProviderOnline || p.LastSeenAt.Before(time.Now().UTC().Add(-s.cfg.RuntimeProviderTimeout)) || p.Kind != "native-linux" || runtimeprovider.NativeProviderLifecycle(p) != proof.Generation || !s.installedProviderEnabled(p) {
		return false
	}
	item, err := s.runtime.GetSession(ctx, proof.SessionID)
	if proof.Orphan != nil {
		if proof.Expected != nil || proof.Action != "terminate" || proof.Orphan.SessionID != proof.SessionID {
			return false
		}
		return errors.Is(err, runtimeprovider.ErrNotFound) || (err == nil && item.ProviderID == p.ID && item.State == runtimeprovider.SessionTerminated && runtimeprovider.NativeInventoryMatches(*proof.Orphan, item))
	}
	expected := proof.Expected
	if err != nil || expected == nil || expected.ID != item.ID || item.ProviderID != p.ID || item.Native == nil || !runtimeprovider.SameNativeSessionIdentity(item, *expected) || !item.UpdatedAt.Equal(expected.UpdatedAt) || !runtimeprovider.HasCapabilities(p, item.RequiredCapabilities) {
		return false
	}
	target := item.NativeLifecycle.RecoveryTarget
	if expected.NativeLifecycle.BootID != proof.Generation.BootID || expected.NativeLifecycle.ControllerID != proof.Generation.ControllerID || expected.NativeLifecycle.RecoveryTarget != target {
		return false
	}
	recoverable := target == runtimeprovider.SessionRunning || target == runtimeprovider.SessionSuspended
	recoveryState := item.State == runtimeprovider.SessionStarting || item.State == runtimeprovider.SessionRunning || item.State == runtimeprovider.SessionSuspended
	hostChanged := item.NativeLifecycle.Known() && item.NativeLifecycle.BootID != proof.Generation.BootID
	if proof.Action == "terminate" {
		return item.State == runtimeprovider.SessionFailed || item.State == runtimeprovider.SessionStopping || (recoverable && recoveryState && hostChanged)
	}
	if proof.Action == runtimeprovider.NativeDiagnosticsAction || proof.Action == runtimeprovider.NativeRawDiagnosticsAction {
		return p.Metadata["nativeRuntimeContract"] == runtimeprovider.NativeRuntimeV2Contract
	}
	if current, err := s.nativeLoginBindingCurrent(ctx, item); err != nil || !current {
		return false
	}
	switch proof.Action {
	case "create":
		return (item.State == runtimeprovider.SessionPending && item.Attachment["startupPhase"] == "creating" && runtimeprovider.NativeLifecycleCurrent(item, p)) || (recoverable && recoveryState && hostChanged)
	case runtimeprovider.NativeStartupStatusAction:
		return (item.State == runtimeprovider.SessionStarting && (runtimeprovider.NativeLifecycleCurrent(item, p) || recoverable)) || (item.State == runtimeprovider.SessionPending && item.Attachment["startupPhase"] == "creating" && runtimeprovider.NativeLifecycleCurrent(item, p))
	case "start":
		return (recoverable && recoveryState && target == runtimeprovider.SessionRunning) || (item.State == runtimeprovider.SessionRunning && runtimeprovider.NativeLifecycleCurrent(item, p))
	case "suspend":
		return (recoverable && recoveryState && target == runtimeprovider.SessionSuspended) || (item.State == runtimeprovider.SessionSuspended && runtimeprovider.NativeLifecycleCurrent(item, p))
	case "attach", "resize":
		return item.State == runtimeprovider.SessionRunning && runtimeprovider.NativeLifecycleCurrent(item, p)
	case runtimeprovider.NativeEgressActivationAction:
		return item.State == runtimeprovider.SessionRunning && (target == runtimeprovider.SessionRunning || runtimeprovider.NativeLifecycleCurrent(item, p)) && item.Native.Spec.Network == "public-internet"
	}
	return false
}

func (s *Server) handleNativeLifecycleAuthorization(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", 405)
		return
	}
	if !s.requireServiceAuth(w, r) {
		return
	}
	var proof runtimeprovider.NativeLifecycleAuthorization
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	d.DisallowUnknownFields()
	if d.Decode(&proof) != nil || d.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid native lifecycle proof", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if !s.nativeLifecycleAuthorized(ctx, proof) || ctx.Err() != nil {
		http.Error(w, "native lifecycle authorization denied", 403)
		return
	}
	writeRuntimeJSON(w, 200, map[string]bool{"authorized": true})
}

// Persist a fresh revision before every managed physical action. The existing
// registry CAS rejects an attempt to fence using an outdated row.
func (s *Server) nativeLifecycleAction(ctx context.Context, p runtimeprovider.Provider, item *runtimeprovider.Session, action string, payload map[string]any) (runtimeprovider.ProviderResponse, error) {
	if item.Native != nil && runtimeprovider.NativeProviderLifecycle(p).Known() {
		fresh, err := s.runtime.UpdateSession(ctx, *item)
		if err != nil {
			return runtimeprovider.ProviderResponse{}, err
		}
		*item = fresh
		return s.runtimeClient.NativeAction(ctx, p, *item, action, payload)
	}
	return s.runtimeClient.Action(ctx, p, item.ID, action, payload)
}
