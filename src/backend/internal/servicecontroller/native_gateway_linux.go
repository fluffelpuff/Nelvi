//go:build linux

package servicecontroller

import (
	"context"
	"errors"
	"log"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"sync/atomic"
	"syscall"
	"time"

	"nelvi/internal/networkgateway"
	"nelvi/internal/runtimeprovider"
)

var nativeV2NetworkNamespace = regexp.MustCompile(`^net:\[[0-9]+\]$`)

func nativeV2GatewayEvidence(s runtimeprovider.Session, obs nativeV2Observation) (nativeV2NetworkEvidence, error) {
	if s.Native == nil || s.State != runtimeprovider.SessionRunning || s.Native.Spec.Network != "public-internet" || !obs.Found || obs.Identity != nativeV2IdentityFor(s) || obs.Network == nil {
		return nativeV2NetworkEvidence{}, errors.New("P6_GATEWAY_RUNTIME_IDENTITY_UNVERIFIED")
	}
	state, err := nativeV2State(s.ID, s.ProviderID, obs)
	if err != nil || state.State != runtimeprovider.SessionRunning {
		return nativeV2NetworkEvidence{}, errors.New("P6_GATEWAY_RUNTIME_NOT_RUNNING")
	}
	n := *obs.Network
	if !containerIDPattern.MatchString(n.Epoch) || !nativeV2NetworkNamespace.MatchString(n.Namespace) || n.MappedUID != n.MappedGID || n.MappedUID < 65536+65532 || n.MappedUID == ^uint32(0) || n.MappedUID%65536 != 65532 {
		return nativeV2NetworkEvidence{}, errors.New("P6_GATEWAY_RUNTIME_MAPPING_UNVERIFIED")
	}
	return n, nil
}

// The manager checks the exact process, epoch, mapping and route state over
// the existing private session control socket. No caller-supplied UID, epoch
// or denied inventory is accepted. The controller's topology and the guard's
// own observed inventory remain independent requirements on every renewal.
func (c *DockerController) nativeV2GatewaySnapshot(ctx context.Context, s runtimeprovider.Session) (nativeV2NetworkEvidence, []netip.Prefix, *nativeV2GatewaySocketEvidence, bool, error) {
	var zero nativeV2NetworkEvidence
	if s.Native == nil || s.State != runtimeprovider.SessionRunning || s.Native.Spec.Network != "public-internet" {
		return zero, nil, nil, false, errors.New("P6_GATEWAY_SESSION_AUTHORITY_REQUIRED")
	}
	if err := c.nativeV2Ready(ctx); err != nil {
		return zero, nil, nil, false, err
	}
	owner := nativeV2IdentityFor(s)
	obs, err := c.cfg.NativeV2.runtime.action(ctx, s.ID, "native-gateway-network", &owner)
	if err != nil {
		return zero, nil, nil, false, err
	}
	n, err := nativeV2GatewayEvidence(s, obs)
	if err != nil {
		return zero, nil, nil, false, err
	}
	_, ingress, _, verify, err := loadManagedEgress(ctx)
	if err != nil || verify == nil {
		return zero, nil, nil, false, errors.New("P6_GATEWAY_GUARD_UNAVAILABLE")
	}
	if err = verify(ctx); err != nil {
		return zero, nil, nil, false, err
	}
	inventory, err := c.nativeEgressInventory(ctx, ingress)
	if err != nil {
		return zero, nil, nil, false, err
	}
	return n, inventory, obs.GatewaySocket, obs.GatewayAttached, c.nativeV2Ready(ctx)
}

// Existing post-commit P6 lease adapter. Success requires attachment of the exact scoped guest socket.
func (c *DockerController) openNativeV2GatewaySession(parent context.Context, s runtimeprovider.Session) (*networkgateway.NativeGatewayLease, error) {
	if c == nil || c.cfg.NativeEgressParent == nil || c.cfg.NativeEgressAuthorize == nil || !c.cfg.ManagedNativeEgress || !runtimeprovider.ValidNativeStreamID(s.ID) || s.State != runtimeprovider.SessionRunning || s.Native == nil || s.Native.Spec.Network != "public-internet" {
		return nil, errors.New("P6_GATEWAY_SESSION_AUTHORITY_REQUIRED")
	}
	s, e := runtimeprovider.NormalizeSession(s)
	if e != nil {
		return nil, e
	}
	native := *s.Native
	s.Native = &native
	s.Attachment = nil
	s.LastError = ""
	s.RequiredCapabilities = slices.Clone(s.RequiredCapabilities)
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	if e = c.cfg.NativeEgressAuthorize(ctx, s); e != nil {
		return nil, e
	}
	initial, inventory, existing, attached, e := c.nativeV2GatewaySnapshot(ctx, s)
	if e != nil {
		return nil, e
	}
	if existing != nil || attached {
		return nil, errors.New("P6_GATEWAY_SOCKET_ALREADY_PRESENT")
	}
	var pinned atomic.Pointer[nativeV2GatewaySocketEvidence]
	var requireAttached atomic.Bool
	verify := func(ctx context.Context) error {
		expected := s
		binding := *s.Native
		expected.Native = &binding
		expected.RequiredCapabilities = slices.Clone(s.RequiredCapabilities)
		if e := c.cfg.NativeEgressAuthorize(ctx, expected); e != nil {
			return errors.New("P6_GATEWAY_CANONICAL_AUTHORITY_LOST")
		}
		n, current, socket, attached, e := c.nativeV2GatewaySnapshot(ctx, expected)
		if e != nil || n != initial || !slices.Equal(inventory, current) {
			return errors.New("P6_GATEWAY_RUNTIME_IDENTITY_LOST")
		}
		if want := pinned.Load(); want != nil && (socket == nil || *socket != *want) {
			return errors.New("P6_GATEWAY_SOCKET_IDENTITY_LOST")
		}
		if requireAttached.Load() && !attached {
			return errors.New("P6_GATEWAY_RELAY_LOST")
		}
		return ctx.Err()
	}
	lease, e := networkgateway.OpenNativeGatewayLease(parent, networkgateway.NativeGatewayScope{Kind: "session", ID: s.ID, MappedUID: initial.MappedUID, MappedGID: initial.MappedGID, Denied: inventory}, verify)
	if e != nil {
		return nil, e
	}
	fail := func(err error) (*networkgateway.NativeGatewayLease, error) { return lease, err }
	attachCtx, attachCancel := context.WithTimeout(parent, 6*time.Second)
	defer attachCancel()
	n, current, socket, _, e := c.nativeV2GatewaySnapshot(attachCtx, s)
	if e != nil || n != initial || !slices.Equal(inventory, current) || lease.Check() != nil || !nativeV2MatchGatewaySocket(lease.SocketPath(), socket, initial.MappedUID) {
		return fail(errors.New("P6_GATEWAY_SOCKET_ATTACHMENT_SOURCE_UNVERIFIED"))
	}
	pinned.Store(socket)
	owner := nativeV2IdentityFor(s)
	attach, e := c.cfg.NativeV2.runtime.action(attachCtx, s.ID, "native-gateway-attach", &owner)
	if e != nil || !attach.Found || attach.Identity != owner || !attach.GatewayAttached || attach.GatewaySocket == nil || *attach.GatewaySocket != *socket || attach.Network == nil || *attach.Network != initial {
		return fail(errors.New("P6_GATEWAY_RELAY_UNVERIFIED"))
	}
	requireAttached.Store(true)
	if e = verify(attachCtx); e != nil {
		return fail(e)
	}
	if e = lease.Check(); e != nil {
		return fail(e)
	}
	return lease, nil
}

// Match independent manager-side evidence with the exact socket held by the
// existing lease. The lease verifies its pinned inode before and after this.
func nativeV2MatchGatewaySocket(path string, proof *nativeV2GatewaySocketEvidence, uid uint32) bool {
	if proof == nil || proof.Inode == 0 {
		return false
	}
	st, e := os.Lstat(path)
	if e != nil || st.Mode()&os.ModeSocket == 0 || st.Mode().Perm() != 0600 {
		return false
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	return ok && sys.Uid == uid && sys.Gid == uid && uint64(sys.Dev) == proof.Device && sys.Ino == proof.Inode
}

func (c *DockerController) nativeV2GatewayReady(ctx context.Context) error {
	if e := c.nativeV2Ready(ctx); e != nil {
		return e
	}
	if e := c.managedEgressReady(ctx); e != nil {
		return e
	}
	return networkgateway.NativeGatewayReady(ctx)
}

// Called by the existing Core post-commit action. Reuse the canonical claim
// and keep it owned until both the lease and the guest relay have drained.
func (c *DockerController) activateNativeV2Gateway(ctx context.Context, id string, req runtimeprovider.ActionRequest) (runtimeprovider.ProviderResponse, error) {
	var out runtimeprovider.ProviderResponse
	if req.NativeSession == nil || req.NativeOrphan != nil || len(req.Payload) != 0 || req.NativeSession.ID != id || req.NativeSession.State != runtimeprovider.SessionRunning || req.NativeSession.Native == nil || req.NativeSession.Native.Spec.Network != "public-internet" {
		return out, errors.New("P6_GATEWAY_SESSION_AUTHORITY_REQUIRED")
	}
	if e := c.authorizeNativeLifecycle(ctx, id, req.Action, req.NativeSession, nil); e != nil {
		return out, e
	}
	if e := c.nativeV2GatewayReady(ctx); e != nil {
		return out, e
	}
	// Recovery/resume may have canceled a previous lease. Its claim remains
	// held until socket removal and the previous relay's lifetime ends.
	c.revokeNativeEgress(id)
	parent, cancel := context.WithCancel(c.cfg.NativeEgressParent)
	defer func() {
		if out.State != runtimeprovider.SessionRunning {
			cancel()
		}
	}()
	wait, stop := context.WithTimeout(ctx, 6*time.Second)
	defer stop()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for !c.claimNativeEgress(id, cancel) {
		select {
		case <-wait.Done():
			return out, wait.Err()
		case <-tick.C:
		}
	}
	s := *req.NativeSession
	owner := nativeV2IdentityFor(s)
	cleanup := func(lease *networkgateway.NativeGatewayLease) {
		cleanupCtx, done := context.WithTimeout(context.Background(), 8*time.Second)
		defer done()
		if lease != nil {
			_ = lease.Revoke(cleanupCtx)
		}
		// The manager owns the child. Even if the activation response was lost,
		// request an exact-identity detach; a revoked lease cannot route traffic.
		detachCtx, detachDone := context.WithTimeout(context.Background(), 4*time.Second)
		defer detachDone()
		_, _ = c.cfg.NativeV2.runtime.action(detachCtx, id, "native-gateway-detach", &owner)
	}
	stopRequest := context.AfterFunc(ctx, cancel)
	defer stopRequest()
	lease, e := c.openNativeV2GatewaySession(parent, s)
	if e != nil || ctx.Err() != nil || parent.Err() != nil || !stopRequest() {
		cancel()
		cleanup(lease)
		c.releaseNativeEgress(id)
		if e == nil {
			e = errors.New("P6_GATEWAY_ACTIVATION_CANCELLED")
		}
		return out, e
	}
	go func() {
		defer c.releaseNativeEgress(id)
		defer cancel()
		// Keep the canonical claim, but never keep a failed transport. Each
		// replacement must prove the same current Core binding, runtime epoch,
		// namespace, guard and socket again. Suspend/terminate cancels parent.
		for {
			select {
			case <-parent.Done():
			case <-lease.Done():
			}
			cleanup(lease)
			if parent.Err() != nil {
				return
			}
			log.Printf("native egress lease lost; reauthorizing session=%s", id)
			for delay := time.Second; ; delay = min(delay*2, 15*time.Second) {
				timer := time.NewTimer(delay)
				select {
				case <-parent.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
				check, stopCheck := context.WithTimeout(parent, 5*time.Second)
				err := c.cfg.NativeEgressAuthorize(check, s)
				if err == nil {
					err = c.nativeV2GatewayReady(check)
				}
				stopCheck()
				if err != nil || parent.Err() != nil {
					continue
				}
				lease, err = c.openNativeV2GatewaySession(parent, s)
				if err == nil && parent.Err() == nil {
					log.Printf("native egress lease recovered session=%s", id)
					break
				}
				cleanup(lease)
			}
		}
	}()
	out.State = runtimeprovider.SessionRunning
	return out, nil
}
