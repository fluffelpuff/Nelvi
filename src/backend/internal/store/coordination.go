package store

import (
	"context"
	"errors"
	"nelvi/internal/lockservice"
	"nelvi/internal/statebackend"
	"sync"
	"time"
)

const sharedStateTimeout = 30 * time.Second

type coordinatedMutex struct {
	local        sync.Mutex
	owner        *Store
	guard        statebackend.StateGuard
	writeContext context.Context
}

// AcquireWrite returns only after acquiring local and database authority and
// refreshing state through the guarded session. On failure no lock remains held.
func (m *coordinatedMutex) AcquireWrite(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, sharedStateTimeout)
	defer cancel()
	if err := m.acquireLocal(ctx); err != nil {
		return statebackend.LockUnavailable(err)
	}
	m.writeContext = parent
	if m.owner == nil {
		return nil
	}
	backend, ok := m.owner.backend.(statebackend.CoordinatedBackend)
	if !ok {
		return nil
	}
	guard, err := backend.AcquireState(ctx)
	if err != nil {
		if cause := lockservice.ContextError(ctx); cause != nil {
			err = errors.Join(err, cause)
		}
		m.owner.invalidateSharedStateLocked(statebackend.LockUnavailable(err))
		m.writeContext = nil
		m.local.Unlock()
		return statebackend.LockUnavailable(err)
	}
	m.guard = guard
	m.owner.refreshSharedStateLocked(ctx, backend, true)
	if err = m.owner.syncErr; err != nil {
		m.Unlock()
		return statebackend.Unavailable(err)
	}
	if err := lockservice.ContextError(ctx); err != nil {
		m.Unlock()
		return statebackend.Unavailable(err)
	}
	return nil
}
func (m *coordinatedMutex) Unlock() {
	m.writeContext = nil
	if m.guard != nil {
		m.guard.Release()
		m.guard = nil
	}
	m.local.Unlock()
}

// Reads use a coherent local snapshot without acquiring a distributed write lock.
func (m *coordinatedMutex) acquireLocal(ctx context.Context) error {
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for !m.local.TryLock() {
		select {
		case <-ctx.Done():
			return lockservice.ContextError(ctx)
		case <-ticker.C:
		}
	}
	if err := lockservice.ContextError(ctx); err != nil {
		m.local.Unlock()
		return err
	}
	return nil
}

func (m *coordinatedMutex) AcquireRead(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, sharedStateTimeout)
	defer cancel()
	if err := m.acquireLocal(ctx); err != nil {
		return statebackend.Unavailable(err)
	}
	if m.owner != nil {
		if backend, ok := m.owner.backend.(statebackend.CoordinatedBackend); ok {
			m.owner.refreshSharedStateLocked(ctx, backend, false)
			if err := m.owner.syncErr; err != nil {
				m.local.Unlock()
				return statebackend.Unavailable(err)
			}
		}
	}
	if err := lockservice.ContextError(ctx); err != nil {
		m.local.Unlock()
		return statebackend.Unavailable(err)
	}
	return nil
}

func (m *coordinatedMutex) RUnlock()                   { m.local.Unlock() }
func (s *Store) invalidateSharedStateLocked(err error) { s.syncErr = err; s.data = emptyState() }
func (s *Store) refreshSharedStateLocked(ctx context.Context, backend statebackend.CoordinatedBackend, force bool) {
	if !force && s.syncErr == nil {
		revision, err := backend.Revision(ctx)
		if err != nil {
			s.invalidateSharedStateLocked(err)
			return
		}
		if revision == s.backendRevision {
			return
		}
	}
	var raw []byte
	var found bool
	var revision uint64
	var err error
	if force {
		raw, found, revision, err = s.mu.guard.LoadVersioned(ctx)
	} else {
		raw, found, revision, err = backend.LoadVersioned(ctx)
	}
	if err != nil {
		s.invalidateSharedStateLocked(err)
		return
	}
	if !found {
		s.backendRevision = revision
		s.syncErr = nil
		s.data = emptyState()
		s.normalizeStateFoundationLocked()
		return
	}
	if err = s.decodeState(raw); err != nil {
		s.invalidateSharedStateLocked(err)
		return
	}
	s.backendRevision = revision
	s.syncErr = nil
	// Another process committed this revision.
	s.notifyServiceInputsLocked()
}
