package sandbox

import (
	"context"
	"errors"
	"io"
	"os"
	"time"
)

// Ephemeral execution resource on the existing session ledger. No additional
// admission or durable session registry. Closing lifetime revokes the relay;
// the canonical session cgroup remains the final cleanup boundary.
type guestGatewayRelay struct {
	proof    ProviderGatewaySocketEvidence
	ready    bool
	lifetime *os.File
	done     chan struct{}
}

func (r *guestGatewayRelay) live() bool {
	if r == nil || !r.ready {
		return false
	}
	select {
	case <-r.done:
		return false
	default:
		return true
	}
}
func (l *sessionLedger) closeGatewayRelay(id string) {
	if r := l.gatewayRelays[id]; r != nil {
		r.ready = false
		_ = r.lifetime.Close()
	}
}
func (l *sessionLedger) stopGatewayRelay(ctx context.Context, id string) error {
	r := l.gatewayRelays[id]
	if r == nil {
		return nil
	}
	r.ready = false
	_ = r.lifetime.Close()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.done:
		delete(l.gatewayRelays, id)
		return nil
	}
}
func openGuestGatewaySocket(id string, uid uint32, expected ProviderGatewaySocketEvidence) (*os.File, error) {
	current, e := providerGatewaySocket(id, uid)
	if e != nil || current == nil || *current != expected {
		return nil, errors.New("P6_GATEWAY_SOCKET_CHANGED")
	}
	f, proof, e := openProviderGatewaySocket(providerGatewayDir, id, uid)
	if e != nil {
		return nil, e
	}
	if f == nil {
		return nil, errors.New("P6_GATEWAY_SOCKET_CHANGED")
	}
	current, e = providerGatewaySocket(id, uid)
	if e != nil || current == nil || *current != expected || proof == nil || *proof != expected {
		f.Close()
		return nil, errors.New("P6_GATEWAY_SOCKET_CHANGED")
	}
	return f, nil
}

// Attach only after Core's existing post-commit action has created the lease.
// The protected mapped supervisor inherits the guest's existing namespaces, UID mapping, seccomp and
// cgroup. No host directory or gateway control socket is exposed to the guest.
func (m *Manager) ProviderGatewayAttach(ctx context.Context, p ProviderIdentity) (ProviderObservation, error) {
	obs, e := m.ProviderNetwork(ctx, p)
	if e != nil || obs.GatewaySocket == nil || obs.Network == nil {
		return ProviderObservation{}, errors.New("P6_GATEWAY_SOCKET_UNAVAILABLE")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.lifecycle
	r, ok := l.records[p.SessionID]
	if !ok || r.Provider == nil || *r.Provider != p || !r.PublicInternet || l.blocked || m.closing {
		return ProviderObservation{}, errors.New("P6_GATEWAY_BINDING_INVALID")
	}
	n, e := networkEvidenceFor(r, l.epoch)
	if e != nil || n != *obs.Network {
		return ProviderObservation{}, errors.New("P6_GATEWAY_RUNTIME_IDENTITY_LOST")
	}
	state, e := l.ownedState(ctx, r)
	if e != nil || state.Status != "running" {
		return ProviderObservation{}, errors.New("P6_GATEWAY_RUNTIME_NOT_RUNNING")
	}
	if prior := l.gatewayRelays[p.SessionID]; prior != nil {
		if prior.live() && prior.proof == *obs.GatewaySocket {
			obs.GatewayAttached = true
			return obs, nil
		}
		if e = l.stopGatewayRelay(ctx, p.SessionID); e != nil {
			return ProviderObservation{}, e
		}
	}
	socket, e := openGuestGatewaySocket(p.SessionID, n.MappedUID, *obs.GatewaySocket)
	if e != nil {
		return ProviderObservation{}, e
	}
	defer socket.Close()
	readyRead, readyWrite, e := os.Pipe()
	if e != nil {
		return ProviderObservation{}, e
	}
	defer readyRead.Close()
	defer readyWrite.Close()
	lifeRead, lifeWrite, e := os.Pipe()
	if e != nil {
		return ProviderObservation{}, e
	}
	defer lifeRead.Close()
	relay := &guestGatewayRelay{proof: *obs.GatewaySocket, lifetime: lifeWrite, done: make(chan struct{})}
	doneRead, doneWrite, e := os.Pipe()
	if e != nil {
		lifeWrite.Close()
		return ProviderObservation{}, e
	}
	defer doneWrite.Close()
	proc, e := l.ownedProcess(r)
	if e != nil {
		doneRead.Close()
		lifeWrite.Close()
		return ProviderObservation{}, e
	}
	if e = proc.attachRelay(ctx, socket, readyWrite, lifeRead, doneWrite); e != nil {
		doneRead.Close()
		lifeWrite.Close()
		return ProviderObservation{}, e
	}
	_ = readyWrite.Close()
	_ = lifeRead.Close()
	_ = socket.Close()
	_ = doneWrite.Close()
	go func() {
		_, _ = io.Copy(io.Discard, doneRead)
		_ = doneRead.Close()
		_ = lifeWrite.Close()
		close(relay.done)
	}()
	if l.gatewayRelays == nil {
		l.gatewayRelays = map[string]*guestGatewayRelay{}
	}
	l.gatewayRelays[p.SessionID] = relay
	fail := func() (ProviderObservation, error) {
		_ = lifeWrite.Close()
		return ProviderObservation{}, errors.New("P6_GATEWAY_RELAY_UNVERIFIED")
	}
	readyCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	stop := context.AfterFunc(readyCtx, func() { _ = readyRead.Close() })
	defer stop()
	var b [1]byte
	if _, e = io.ReadFull(readyRead, b[:]); e != nil || b[0] != 'R' || readyCtx.Err() != nil {
		return fail()
	}
	current, e := providerGatewaySocket(p.SessionID, n.MappedUID)
	if e != nil || current == nil || *current != relay.proof {
		return fail()
	}
	state, e = l.ownedState(ctx, r)
	if e != nil || state.Status != "running" {
		return fail()
	}
	select {
	case <-relay.done:
		return fail()
	default:
	}
	relay.ready = true
	obs.GatewayAttached = true
	return obs, nil
}
func (m *Manager) ProviderGatewayDetach(ctx context.Context, p ProviderIdentity) (ProviderObservation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.lifecycle
	if l == nil || !p.valid() {
		return ProviderObservation{}, errors.New("P6_GATEWAY_BINDING_INVALID")
	}
	r, ok := l.records[p.SessionID]
	if !ok || r.Provider == nil || *r.Provider != p {
		return ProviderObservation{}, errors.New("P6_GATEWAY_BINDING_INVALID")
	}
	if r.Status.Phase == "suspended" { // pause already drained the relay before freezing
		if l.gatewayRelays[p.SessionID] != nil {
			return ProviderObservation{}, errors.New("P6_GATEWAY_RELAY_UNVERIFIED")
		}
	} else if e := l.stopGatewayRelay(ctx, p.SessionID); e != nil {
		return ProviderObservation{}, e
	}
	return ProviderObservation{Found: true, Identity: p, Status: r.copyStatus()}, nil
}

// Independently drain a relay when its lease socket disappears, including
// controller failure. No successful detach RPC is required for revocation.
func (l *sessionLedger) reconcileGatewayRelay(ctx context.Context, r sessionRecord) error {
	id := r.Status.Binding.Session
	relay := l.gatewayRelays[id]
	if relay == nil {
		return nil
	}
	if r.Status.Phase == "graphics-ready" && relay.live() {
		socket, e := providerGatewaySocket(id, r.Mapping.Base+65532)
		if e == nil && socket != nil && *socket == relay.proof {
			return nil
		}
	}
	drain, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return l.stopGatewayRelay(drain, id)
}
