package workspace

import (
	"context"
	"errors"
	"time"
)

var (
	ErrNotFound                 = errors.New("workspace session not found")
	ErrEnded                    = errors.New("workspace session has ended")
	ErrLeaseHeld                = errors.New("workspace session lease is held by another client")
	ErrLeaseLost                = errors.New("workspace session lease is no longer owned by this client")
	ErrRevisionConflict         = errors.New("workspace session revision conflict")
	ErrInvalidMutation          = errors.New("invalid workspace recovery mutation")
	ErrMutationConflict         = errors.New("workspace recovery mutation id was reused with different content")
	ErrRevisionExhausted        = errors.New("workspace session revision exhausted")
	ErrLeaseGenerationExhausted = errors.New("workspace session lease generation exhausted")
)

type CreateInput struct {
	AccessScope    string
	UserID         string
	OrganizationID string
}

type AcquireLeaseInput struct {
	AccessScope      string
	SessionID        string
	UserID           string
	ClientInstanceID string
	ConnectionID     string
	Now              time.Time
	TTL              time.Duration
}

// TakeoverLeaseInput is an explicit, authenticated handover. Unlike Claim,
// it may replace a live owner; storage must advance the generation atomically.
type TakeoverLeaseInput struct {
	AccessScope                                                       string
	SessionID, UserID, OrganizationID, ClientInstanceID, ConnectionID string
	Now                                                               time.Time
	TTL                                                               time.Duration
	RecoveryRetention                                                 time.Duration
}

type EndOwnedInput struct {
	AccessScope            string
	UserID, OrganizationID string
	Now                    time.Time
}

type ReattachLeaseInput struct {
	AccessScope      string
	SessionID        string
	ClientInstanceID string
	ConnectionID     string
	Generation       uint64
	Now              time.Time
	TTL              time.Duration
}

type RenewLeaseInput struct {
	AccessScope      string
	SessionID        string
	ClientInstanceID string
	ConnectionID     string
	Generation       uint64
	Now              time.Time
	TTL              time.Duration
}

type ReleaseLeaseInput struct {
	SessionID        string
	ClientInstanceID string
	ConnectionID     string
	Generation       uint64
	Now              time.Time
}

type CheckpointInput struct {
	SessionID        string
	ClientInstanceID string
	ConnectionID     string
	LeaseGeneration  uint64
	ExpectedRevision uint64
	Now              time.Time
}

// Store is the dedicated persistence port for RC7 workspaces. It must not be
// implemented by routing every recovery write through Nelvi's monolithic state
// snapshot. PostgreSQL/local implementations arrive behind this port in RC7.1.
// CleanupResult describes server-side lifecycle maintenance. Removing a session
// also removes all recovery providers and mutation history belonging to it.
type CleanupResult struct {
	Suspended int `json:"suspended"`
	Removed   int `json:"removed"`
}

type Store interface {
	Create(context.Context, CreateInput) (Session, error)
	GetSession(context.Context, string) (Session, error)
	Get(context.Context, string) (Snapshot, error)
	ListRecoverable(context.Context, string, string) ([]Session, error)
	ListExecutionSessions(context.Context) ([]Session, error)
	UpdateExecution(context.Context, ExecutionInput) error
	Cleanup(context.Context, time.Time, time.Duration) (CleanupResult, error)
	AcquireLease(context.Context, AcquireLeaseInput) (Session, error)
	TakeoverLease(context.Context, TakeoverLeaseInput) (Session, error)
	EndOwnedSessions(context.Context, EndOwnedInput) (int, error)
	ReattachLease(context.Context, ReattachLeaseInput) (Session, error)
	RenewLease(context.Context, RenewLeaseInput) (Session, error)
	ReleaseLease(context.Context, ReleaseLeaseInput) (Session, error)
	ApplyRecovery(context.Context, ApplyInput) (ApplyResult, error)
	Checkpoint(context.Context, CheckpointInput) (Checkpoint, error)
	End(context.Context, string, string, string, uint64, time.Time) (Session, error)
	Health(context.Context) error
}
