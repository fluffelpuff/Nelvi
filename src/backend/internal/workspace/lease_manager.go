package workspace

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// LeasePolicy defines how long one client owns a workspace after its last
// successful lease renewal and how early the existing WebSocket liveness path
// should renew it. RC7.2 deliberately does not create a background ticker.
type LeasePolicy struct {
	TTL         time.Duration
	RenewBefore time.Duration
	// RecoveryRetention bounds how long an unowned workspace can be resumed.
	RecoveryRetention time.Duration
}

func (p LeasePolicy) Validate() error {
	if p.TTL <= 0 {
		return errors.New("workspace lease policy: TTL must be greater than zero")
	}
	if p.RenewBefore <= 0 || p.RenewBefore >= p.TTL {
		return errors.New("workspace lease policy: renew-before must be greater than zero and less than TTL")
	}
	return nil
}

// LeaseClaim describes one client attempting to attach to a workspace.
// Generation=0 is a fresh acquisition. A non-zero generation proves possession
// of an existing lease and is used for reconnect/reattach.
type LeaseClaim struct {
	AccessScope      string
	SessionID        string
	UserID           string
	OrganizationID   string
	ClientInstanceID string
	ConnectionID     string
	Generation       uint64
}

// LeaseGrant is the small client-side ownership token RC7.3 will carry across
// reconnects. Generation is the fencing token and must accompany all workspace
// writes.
type LeaseGrant struct {
	AccessScope      string `json:"-"`
	SessionID        string `json:"sessionId"`
	ClientInstanceID string `json:"clientInstanceId"`
	// User/organization are server-side authorization context captured when the
	// lease is issued. They avoid an extra Workspace Store read on every Recovery
	// write/checkpoint while remaining invisible to browser clients.
	UserID         string `json:"-"`
	OrganizationID string `json:"-"`
	// ConnectionID is server-local ownership identity and is intentionally not
	// serialized to browser clients. Reattach atomically rotates it.
	ConnectionID string    `json:"-"`
	Generation   uint64    `json:"generation"`
	ExpiresAt    time.Time `json:"expiresAt"`
	RenewAt      time.Time `json:"renewAt"`
}

func (g LeaseGrant) ValidAt(now time.Time) bool {
	return g.SessionID != "" && g.ClientInstanceID != "" && g.Generation > 0 && g.ExpiresAt.After(now.UTC())
}

func (g LeaseGrant) RenewalDueAt(now time.Time) bool {
	return !g.RenewAt.After(now.UTC())
}

// LeaseManager owns lease orchestration, while Store remains the only ownership
// authority. The manager intentionally keeps no local owner cache, making two
// Core nodes safe when they share the PostgreSQL workspace store.
type LeaseManager struct {
	store  Store
	policy LeasePolicy
	now    func() time.Time
}

func NewLeaseManager(store Store, policy LeasePolicy) (*LeaseManager, error) {
	if store == nil {
		return nil, errors.New("workspace lease manager: store is required")
	}
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	return &LeaseManager{store: store, policy: policy, now: func() time.Time { return time.Now().UTC() }}, nil
}

func (m *LeaseManager) Policy() LeasePolicy {
	return m.policy
}

// Claim first attempts a generation-protected reattach when the caller has a
// previous grant. If that grant has expired and no other client acquired the
// workspace, the same client may acquire a new generation. If another client
// won the race, AcquireLease returns ErrLeaseHeld and takeover is refused.
func (m *LeaseManager) Claim(ctx context.Context, claim LeaseClaim) (LeaseGrant, error) {
	if err := validateLeaseClaim(claim); err != nil {
		return LeaseGrant{}, err
	}
	now := m.now().UTC()
	current, err := m.store.GetSession(ctx, claim.SessionID)
	if err != nil {
		return LeaseGrant{}, err
	}
	if current.UserID != strings.TrimSpace(claim.UserID) || current.OrganizationID != strings.TrimSpace(claim.OrganizationID) || current.AccessScope != claim.AccessScope {
		// Do not disclose whether a workspace exists outside the authenticated
		// user's current organization boundary.
		return LeaseGrant{}, ErrNotFound
	}
	if m.policy.RecoveryRetention > 0 && !current.HasActiveLeaseAt(now) && !current.UpdatedAt.After(now.Add(-m.policy.RecoveryRetention)) {
		return LeaseGrant{}, ErrNotFound
	}
	if claim.Generation > 0 {
		session, err := m.store.ReattachLease(ctx, ReattachLeaseInput{
			AccessScope:      claim.AccessScope,
			SessionID:        claim.SessionID,
			ClientInstanceID: claim.ClientInstanceID,
			ConnectionID:     claim.ConnectionID,
			Generation:       claim.Generation,
			Now:              now,
			TTL:              m.policy.TTL,
		})
		if err == nil {
			return m.grant(session), nil
		}
		if !errors.Is(err, ErrLeaseLost) {
			return LeaseGrant{}, err
		}
	}

	session, err := m.store.AcquireLease(ctx, AcquireLeaseInput{
		AccessScope:      claim.AccessScope,
		SessionID:        claim.SessionID,
		UserID:           claim.UserID,
		ClientInstanceID: claim.ClientInstanceID,
		ConnectionID:     claim.ConnectionID,
		Now:              now,
		TTL:              m.policy.TTL,
	})
	if err != nil {
		return LeaseGrant{}, err
	}
	return m.grant(session), nil
}

// Takeover is an explicit user-confirmed operation. It never accepts an old
// generation as proof of ownership; authority is the authenticated principal.
func (m *LeaseManager) Takeover(ctx context.Context, claim LeaseClaim) (LeaseGrant, error) {
	if err := validateLeaseClaim(claim); err != nil {
		return LeaseGrant{}, err
	}
	if claim.Generation != 0 {
		return LeaseGrant{}, ErrLeaseLost
	}
	session, err := m.store.TakeoverLease(ctx, TakeoverLeaseInput{AccessScope: claim.AccessScope, SessionID: claim.SessionID, UserID: claim.UserID, OrganizationID: claim.OrganizationID, ClientInstanceID: claim.ClientInstanceID, ConnectionID: claim.ConnectionID, Now: m.now().UTC(), TTL: m.policy.TTL, RecoveryRetention: m.policy.RecoveryRetention})
	if err != nil {
		return LeaseGrant{}, err
	}
	return m.grant(session), nil
}

// RenewIfDue is designed to be called from an already existing liveness event
// (RC7.3 uses the WebSocket heartbeat ACK). It performs no write while the
// current lease still has more than RenewBefore remaining.
func (m *LeaseManager) RenewIfDue(ctx context.Context, grant LeaseGrant, connectionID string) (LeaseGrant, bool, error) {
	connectionID = strings.TrimSpace(connectionID)
	if strings.TrimSpace(grant.SessionID) == "" || strings.TrimSpace(grant.ClientInstanceID) == "" || strings.TrimSpace(grant.ConnectionID) == "" || connectionID == "" || grant.Generation == 0 {
		return LeaseGrant{}, false, errors.New("workspace lease renew: invalid grant")
	}
	if grant.ConnectionID != connectionID {
		return LeaseGrant{}, false, ErrLeaseLost
	}
	now := m.now().UTC()
	if !grant.RenewalDueAt(now) {
		return grant, false, nil
	}
	session, err := m.store.RenewLease(ctx, RenewLeaseInput{
		AccessScope:      grant.AccessScope,
		SessionID:        grant.SessionID,
		ClientInstanceID: grant.ClientInstanceID,
		ConnectionID:     connectionID,
		Generation:       grant.Generation,
		Now:              now,
		TTL:              m.policy.TTL,
	})
	if err != nil {
		return LeaseGrant{}, false, err
	}
	return m.grant(session), true, nil
}

// RenewOnHeartbeat advances the lease expiry on every acknowledged WebSocket
// heartbeat. This makes the full TTL count from the *last* heartbeat, rather
// than from an earlier throttled database renewal. Writes are one per active
// workspace per heartbeat interval; this is intentional for precise fencing.
func (m *LeaseManager) RenewOnHeartbeat(ctx context.Context, grant LeaseGrant, connectionID string) (LeaseGrant, error) {
	connectionID = strings.TrimSpace(connectionID)
	if grant.SessionID == "" || grant.ClientInstanceID == "" || grant.ConnectionID == "" || grant.Generation == 0 || connectionID == "" {
		return LeaseGrant{}, errors.New("workspace heartbeat renewal: invalid grant")
	}
	if grant.ConnectionID != connectionID {
		return LeaseGrant{}, ErrLeaseLost
	}
	session, err := m.store.RenewLease(ctx, RenewLeaseInput{
		AccessScope:      grant.AccessScope,
		SessionID:        grant.SessionID,
		ClientInstanceID: grant.ClientInstanceID,
		ConnectionID:     connectionID,
		Generation:       grant.Generation,
		Now:              m.now().UTC(),
		TTL:              m.policy.TTL,
	})
	if err != nil {
		return LeaseGrant{}, err
	}
	return m.grant(session), nil
}

// Release is only for an explicit detach. A transient socket disconnect must
// not call this method; leaving the lease in place is the grace period.
func (m *LeaseManager) Release(ctx context.Context, grant LeaseGrant) error {
	if strings.TrimSpace(grant.SessionID) == "" || strings.TrimSpace(grant.ClientInstanceID) == "" || strings.TrimSpace(grant.ConnectionID) == "" || grant.Generation == 0 {
		return errors.New("workspace lease release: invalid grant")
	}
	_, err := m.store.ReleaseLease(ctx, ReleaseLeaseInput{
		SessionID:        grant.SessionID,
		ClientInstanceID: grant.ClientInstanceID,
		ConnectionID:     grant.ConnectionID,
		Generation:       grant.Generation,
		Now:              m.now().UTC(),
	})
	return err
}

func (m *LeaseManager) grant(session Session) LeaseGrant {
	if session.Lease == nil {
		return LeaseGrant{}
	}
	return LeaseGrant{
		SessionID:        session.ID,
		AccessScope:      session.AccessScope,
		ClientInstanceID: session.Lease.ClientInstanceID,
		UserID:           session.UserID,
		OrganizationID:   session.OrganizationID,
		ConnectionID:     session.Lease.ConnectionID,
		Generation:       session.Lease.Generation,
		ExpiresAt:        session.Lease.ExpiresAt,
		RenewAt:          session.Lease.ExpiresAt.Add(-m.policy.RenewBefore),
	}
}

func validateLeaseClaim(claim LeaseClaim) error {
	if strings.TrimSpace(claim.SessionID) == "" || strings.TrimSpace(claim.UserID) == "" || strings.TrimSpace(claim.ClientInstanceID) == "" || strings.TrimSpace(claim.ConnectionID) == "" {
		return fmt.Errorf("workspace lease claim: sessionId, userId, clientInstanceId and connectionId are required")
	}
	return nil
}
