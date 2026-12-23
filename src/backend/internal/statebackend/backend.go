package statebackend

import (
	"context"
	"errors"
)

// ErrUnavailable identifies failure to obtain or use authoritative persistent state.
var ErrUnavailable = errors.New("persistent state unavailable")

// Backend stores the complete Nelvi persistence snapshot. Store keeps domain
// invariants and the public persistence ports.
type Backend interface {
	Load(context.Context) (raw []byte, found bool, err error)
	Save(context.Context, []byte) error
	Health(context.Context) error
	Close() error
	Name() string
}

// StateGuard owns the database session that serializes snapshot mutations.
// A guarded load and commit must use that very session, never another pool
// connection. Release is idempotent and invalidates the guard.
type StateGuard interface {
	LoadVersioned(context.Context) (raw []byte, found bool, revision uint64, err error)
	SaveVersioned(context.Context, []byte) (revision uint64, err error)
	Release()
}

// CoordinatedBackend exposes unguarded reads and a single authority for writes.
type CoordinatedBackend interface {
	Backend
	LoadVersioned(context.Context) (raw []byte, found bool, revision uint64, err error)
	Revision(context.Context) (uint64, error)
	AcquireState(context.Context) (StateGuard, error)
}
