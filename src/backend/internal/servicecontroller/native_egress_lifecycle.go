package servicecontroller

import (
	"context"
	"errors"
	"time"

	"nelvi/internal/networkgateway"
	"nelvi/internal/runtimeprovider"
)

// Only the Core's post-commit private action can start a transport. The
// controller process owns the lease lifetime, not the RPC request.
func (c *DockerController) managedEgressReady(ctx context.Context) error {
	if !c.cfg.ManagedNativeEgress || c.cfg.NativeEgressParent == nil || c.cfg.NativeEgressParent.Err() != nil || c.cfg.NativeEgressAuthorize == nil {
		return errors.New("native public internet is not enabled")
	}
	dns, denied, socket, verify, err := loadManagedEgress(ctx)
	if err != nil {
		return err
	}
	policy, err := networkgateway.NewHostBoundNativePublicEgress(dns, denied, socket, verify)
	if err != nil {
		return err
	}
	if err := policy.VerifyHostSocket(); err != nil {
		return err
	}
	return verify(ctx)
}

// Registration is a readiness hint, not a grant. Every native start and
// activation still independently checks the guard, identity and Core lease.
func (c *DockerController) NativePublicInternetReady(ctx context.Context) bool {
	if c.cfg.NativeV2 != nil {
		return c.nativeV2GatewayReady(ctx) == nil
	}
	return c.managedEgressReady(ctx) == nil
}

func (c *DockerController) activateNativeEgress(ctx context.Context, id string, req runtimeprovider.ActionRequest) (runtimeprovider.ProviderResponse, error) {
	var out runtimeprovider.ProviderResponse
	if req.NativeSession == nil || len(req.Payload) != 0 || req.NativeSession.ID != id || req.NativeSession.State != runtimeprovider.SessionRunning || req.NativeSession.Native == nil || req.NativeSession.Native.Spec.Network != "public-internet" {
		return out, errors.New("native egress activation requires running Core session")
	}
	if err := c.managedEgressReady(ctx); err != nil {
		return out, err
	}
	if c.cfg.NativeLifecycleAuthorize != nil {
		if err := c.authorizeNativeLifecycle(ctx, id, req.Action, req.NativeSession, nil); err != nil {
			return out, err
		}
	}
	if req.NativeSession.NativeLifecycle.RecoveryTarget != "" {
		c.revokeNativeEgress(id)
	}
	// A suspend cancels immediately, but the prior lease owns its claim until
	// all exec workers drain. Never overlap leases on resume.
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		c.nativeEgressMu.Lock()
		_, busy := c.nativeEgressClaims[id]
		c.nativeEgressMu.Unlock()
		if !busy {
			break
		}
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-deadline.C:
			return out, errors.New("previous native egress lease still owned")
		case <-tick.C:
		}
	}
	dns, denied, socket, verify, err := loadManagedEgress(ctx)
	if err != nil {
		return out, err
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	tr, err := c.newNativeEgressTransportWithHost(c.cfg.NativeEgressParent, *req.NativeSession, dns, denied, c.cfg.NativeEgressAuthorize, socket, verify)
	if err != nil {
		return out, err
	}
	if err := ctx.Err(); err != nil {
		tr.close()
		return out, err
	}
	return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionRunning}, nil
}
