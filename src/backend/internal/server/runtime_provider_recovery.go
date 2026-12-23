package server

import (
	"context"
	"time"

	"nelvi/internal/runtimeprovider"
)

// Recovery is deliberately restricted to a previously recorded, verified
// managed provider generation. A missing process in the same boot is an app
// failure, not permission to start it again. The original reservation, login,
// app artifact, window identity and profile are retained.
// Caller owns the canonical registry lifecycle lock.
func (s *Server) reconcileNativeRecovery(ctx context.Context, p runtimeprovider.Provider, item runtimeprovider.Session) bool {
	old, next := item.NativeLifecycle, runtimeprovider.NativeProviderLifecycle(p)
	if item.Native == nil || !next.Known() || !s.installedProviderEnabled(p) || p.State != runtimeprovider.ProviderOnline || !runtimeprovider.HasCapabilities(p, []string{runtimeprovider.NativeInventoryCapability}) {
		return false
	}
	ctx, stop := context.WithTimeout(ctx, max(s.cfg.RuntimeRequestTimeout, 8*time.Second)+4*time.Second)
	defer stop()
	target := old.RecoveryTarget
	unknownGeneration := !old.Known()
	if unknownGeneration {
		old = next
	}
	if target == "" {
		if item.State != runtimeprovider.SessionRunning && item.State != runtimeprovider.SessionSuspended {
			return false
		}
		if !unknownGeneration && old.BootID == next.BootID && old.ControllerID == next.ControllerID {
			return false
		}
		target = item.State
		item.NativeLifecycle = old
		item.NativeLifecycle.RecoveryTarget = target
		item.State = runtimeprovider.SessionStarting
		item.Attachment = nil
		var err error
		item, err = s.runtime.UpdateSession(ctx, item)
		if err != nil {
			return true
		}
	}
	if target != runtimeprovider.SessionRunning && target != runtimeprovider.SessionSuspended {
		return true
	}
	if current, err := s.nativeLoginBindingCurrent(ctx, item); err != nil || !current {
		return true
	}
	// Verify that the currently registered generation is still the one used
	// for this operation. Never use a stale cached provider after a restart.
	current, err := s.runtime.GetProvider(ctx, p.ID)
	if err != nil || runtimeprovider.NativeProviderLifecycle(current) != next || current.State != runtimeprovider.ProviderOnline || current.LastSeenAt.Before(time.Now().UTC().Add(-s.cfg.RuntimeProviderTimeout)) {
		return true
	}
	call, cancel := context.WithTimeout(ctx, max(s.cfg.RuntimeRequestTimeout, 8*time.Second))
	defer cancel()
	var status runtimeprovider.ProviderResponse
	if item.State == runtimeprovider.SessionStarting {
		status, err = s.nativeLifecycleAction(call, p, &item, runtimeprovider.NativeStartupStatusAction, nil)
	} else {
		status, err = s.runtimeClient.Action(call, p, item.ID, runtimeprovider.NativeSessionStatusAction, nil)
	}
	if err != nil {
		return true
	}
	// Match the exact persisted binding before operating on an existing container.
	inventory, err := s.runtimeClient.NativeInventory(call, p)
	if err != nil {
		return true
	}
	present := false
	for _, c := range inventory {
		if c.SessionID != item.ID {
			continue
		}
		if present || !runtimeprovider.NativeInventoryMatches(c, item) {
			return true
		}
		present = true
	}
	switch status.State {
	case runtimeprovider.SessionStarting:
		return true
	case runtimeprovider.SessionRunning, runtimeprovider.SessionSuspended, runtimeprovider.SessionFailed:
		if !present {
			return true
		}
	case runtimeprovider.SessionTerminated:
		if present {
			return true
		}
	default:
		return true
	}
	if status.State == runtimeprovider.SessionFailed || status.State == runtimeprovider.SessionTerminated {
		if old.BootID == next.BootID {
			// A Controller restart alone must never resurrect an exited app.
			item.State = runtimeprovider.SessionFailed
			item.NativeLifecycle.RecoveryTarget = ""
			item.LastError = "native process lost without verified host restart"
			_, _ = s.runtime.UpdateSession(ctx, item)
			return true
		}
		if present {
			removed, err := s.nativeLifecycleAction(call, p, &item, "terminate", nil)
			if err != nil || removed.State != runtimeprovider.SessionTerminated {
				return true
			}
		}
		if current, err := s.nativeLoginBindingCurrent(call, item); err != nil || !current || call.Err() != nil {
			return true
		}
		fresh, err := s.runtime.UpdateSession(ctx, item)
		if err != nil {
			return true
		}
		item = fresh
		launch := runtimeprovider.NativeActionSnapshot(p, item)
		launch.State = runtimeprovider.SessionPending
		reply, err := s.runtimeClient.Create(call, p, launch)
		if err != nil || reply.State != runtimeprovider.SessionRunning {
			return true
		}
		status = reply
	}
	if status.State != target || target == runtimeprovider.SessionSuspended {
		action := "start"
		if target == runtimeprovider.SessionSuspended {
			action = "suspend"
		}
		reply, err := s.nativeLifecycleAction(call, p, &item, action, nil)
		if err != nil || reply.State != target {
			return true
		}
	}
	// Core must commit Running before the private egress authorization. Keep
	// the recovery target durable until activation is verified so response loss
	// is retried rather than reported as a successful recovery.
	item.State = target
	item.LastError = ""
	item, err = s.runtime.UpdateSession(ctx, item)
	if err != nil {
		return true
	}
	if target == runtimeprovider.SessionRunning && item.Native.Spec.Network == "public-internet" {
		activation := item
		activation.NativeLifecycle.BootID = next.BootID
		activation.NativeLifecycle.ControllerID = next.ControllerID
		reply, err := s.runtimeClient.ActivateNativeEgress(call, p, activation)
		if err != nil || reply.State != runtimeprovider.SessionRunning {
			return true
		}
	}
	item.NativeLifecycle = next
	if updated, err := s.runtime.UpdateSession(ctx, item); err == nil {
		s.broadcastRuntimeSessionUpdated(updated)
		s.broadcastRuntimeProviderUpdated(ctx, p)
	}
	return true
}
