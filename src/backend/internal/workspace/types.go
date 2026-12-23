package workspace

import (
	"encoding/json"
	"time"
)

// Status describes the durable lifecycle of a Nelvi workspace session.
//
// ACTIVE means a lease is currently held. SUSPENDED means the workspace is
// recoverable but has no active owner. ENDED is terminal and cannot be resumed.
type Status string

const (
	StatusActive    Status = "ACTIVE"
	StatusSuspended Status = "SUSPENDED"
	StatusEnded     Status = "ENDED"

	// MaxLeaseGeneration matches PostgreSQL BIGINT, the shared multi-Core
	// authority. Fencing tokens fail closed instead of wrapping.
	MaxLeaseGeneration uint64 = 1<<63 - 1
	MaxRevision        uint64 = 1<<63 - 1
)

// Session is the durable user workspace. It is intentionally independent from
// the authentication session: auth credentials may rotate without changing
// the workspace identity or its recovery history.
type Session struct {
	Execution          *Execution `json:"execution,omitempty"`
	ID                 string     `json:"id"`
	UserID             string     `json:"userId"`
	OrganizationID     string     `json:"organizationId,omitempty"`
	AccessScope        string     `json:"accessScope,omitempty"` // Immutable server-assigned ingress/domain authority.
	Status             Status     `json:"status"`
	Revision           uint64     `json:"revision"`
	CheckpointRevision uint64     `json:"checkpointRevision"`
	// LastLeaseGeneration is the persisted fencing generation even after a
	// lease is released or expires. Internal proof only; not a new wire field.
	LastLeaseGeneration uint64     `json:"-"`
	Lease               *Lease     `json:"lease,omitempty"`
	CreatedAt           time.Time  `json:"createdAt"`
	UpdatedAt           time.Time  `json:"updatedAt"`
	EndedAt             *time.Time `json:"endedAt,omitempty"`
}

// Lease gives exactly one concrete client instance ownership of a workspace.
// Generation is a fencing token: every new owner increments it and all writes
// must carry the generation they were issued under.
type Lease struct {
	ClientInstanceID string    `json:"clientInstanceId"`
	ConnectionID     string    `json:"connectionId,omitempty"`
	Generation       uint64    `json:"generation"`
	ExpiresAt        time.Time `json:"expiresAt"`
}

func (l Lease) ValidAt(now time.Time) bool {
	return l.ClientInstanceID != "" && l.ConnectionID != "" && l.Generation > 0 && l.ExpiresAt.After(now)
}

// HasActiveLeaseAt is the read-only ownership view. Lease
// expiry does not require a background write: a durably ACTIVE session with
// an expired lease is effectively SUSPENDED and recoverable.
func (s Session) HasActiveLeaseAt(now time.Time) bool {
	return s.Status != StatusEnded && s.Lease != nil && s.Lease.ValidAt(now.UTC())
}

func (s Session) EffectiveStatusAt(now time.Time) Status {
	if s.Status == StatusEnded {
		return StatusEnded
	}
	if s.HasActiveLeaseAt(now) {
		return StatusActive
	}
	return StatusSuspended
}

func (s Session) RecoverableAt(now time.Time) bool {
	return s.EffectiveStatusAt(now) == StatusSuspended
}

// RecoveryProviderState is one independently versioned recoverable state
// provider (window layout, app instance, editor draft, ...). Dirty/unsaved
// domain state is deliberately not represented here.
type RecoveryProviderState struct {
	ProviderID    string          `json:"providerId"`
	ProviderKind  string          `json:"providerKind"`
	SchemaVersion uint32          `json:"schemaVersion"`
	Revision      uint64          `json:"revision"`
	Payload       json.RawMessage `json:"payload"`
	UpdatedAt     time.Time       `json:"updatedAt"`
}

// Snapshot is the durable recovery view used to reconstruct a workspace.
type Snapshot struct {
	Session   Session                 `json:"session"`
	Providers []RecoveryProviderState `json:"providers"`
}

// ProviderMutation replaces the durable state of one provider. RC7 keeps the
// transport mutation generic so providers can evolve independently; patch/diff
// compression is a transport optimization above this contract.
type ProviderMutation struct {
	ProviderID    string          `json:"providerId"`
	ProviderKind  string          `json:"providerKind"`
	SchemaVersion uint32          `json:"schemaVersion"`
	Payload       json.RawMessage `json:"payload"`
}

// ApplyInput uses optimistic workspace revision checks plus the lease fencing
// token. MutationID enables idempotent retry after a lost acknowledgement.
type ApplyInput struct {
	SessionID        string             `json:"sessionId"`
	ClientInstanceID string             `json:"clientInstanceId"`
	ConnectionID     string             `json:"connectionId"`
	LeaseGeneration  uint64             `json:"leaseGeneration"`
	ExpectedRevision uint64             `json:"expectedRevision"`
	MutationID       string             `json:"mutationId"`
	Providers        []ProviderMutation `json:"providers"`
}

// ApplyResult is the server acknowledgement for one committed recovery batch.
type ApplyResult struct {
	Revision uint64 `json:"revision"`
	Replayed bool   `json:"replayed,omitempty"`
}

// Checkpoint is a durable barrier. CheckpointRevision can only advance to a
// revision that is already durably committed.
type Checkpoint struct {
	SessionID          string    `json:"sessionId"`
	Revision           uint64    `json:"revision"`
	CheckpointRevision uint64    `json:"checkpointRevision"`
	CreatedAt          time.Time `json:"createdAt"`
}
