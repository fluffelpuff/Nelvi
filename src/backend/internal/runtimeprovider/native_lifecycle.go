package runtimeprovider

import (
	"context"
	"errors"
	"regexp"
)

// NativeLifecycle records the provider generation and an interrupted recovery
// intent in the canonical session row. It is not part of the immutable NAPP binding.
type NativeLifecycle struct {
	BootID         string `json:"bootId,omitempty"`
	ControllerID   string `json:"controllerId,omitempty"`
	RecoveryTarget string `json:"recoveryTarget,omitempty"`
}

var ErrLifecycleBusy = errors.New("native lifecycle operation already in progress")
var bootIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var controllerIDPattern = regexp.MustCompile(`^controller-[0-9a-f]{24}$`)

func NativeProviderLifecycle(p Provider) NativeLifecycle {
	boot, _ := p.Metadata["nativeBootId"].(string)
	controller, _ := p.Metadata["nativeControllerId"].(string)
	if p.Metadata["managedNative"] != true || !bootIDPattern.MatchString(boot) || !controllerIDPattern.MatchString(controller) {
		return NativeLifecycle{}
	}
	return NativeLifecycle{BootID: boot, ControllerID: controller}
}

func (l NativeLifecycle) Known() bool {
	return bootIDPattern.MatchString(l.BootID) && controllerIDPattern.MatchString(l.ControllerID)
}

func validLifecycleTransition(old, next Session) bool {
	if next.State == SessionStarting && (old.State == SessionRunning || old.State == SessionSuspended) {
		return old.Native != nil && next.NativeLifecycle.RecoveryTarget == old.State && next.NativeLifecycle.Known()
	}
	if next.State == SessionSuspended && old.State == SessionStarting {
		return old.Native != nil && old.NativeLifecycle.RecoveryTarget == SessionSuspended
	}
	return CanTransition(old.State, next.State)
}

func (r *Local) LockNativeLifecycle(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !r.lifecycle.TryLock() {
		return nil, ErrLifecycleBusy
	}
	return r.lifecycle.Unlock, nil
}

// A recorded provider incarnation must be reconciled before normal access.
// Legacy in-flight DEV rows may be stamped only after physical verification.
func NativeLifecycleCurrent(s Session, p Provider) bool {
	if s.Native == nil {
		return true
	}
	if s.NativeLifecycle.RecoveryTarget != "" {
		return false
	}
	generation := NativeProviderLifecycle(p)
	if !s.NativeLifecycle.Known() {
		return !generation.Known()
	}
	return s.NativeLifecycle == generation
}
