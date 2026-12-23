// Package lockservice defines the coordination lock port used inside Nelvi.
package lockservice

import (
	"context"
	"errors"
	"nelvi/internal/statebackend"
	"sync"
	"time"
)

const AcquireTimeout = 30 * time.Second

type Service interface {
	Acquire(context.Context, string) (Guard, error)
}

// Context is canceled on loss of authority or caller cancellation. Release
// must be called even after cancellation. External side effects require their
// own fencing; cancellation alone cannot roll back an already issued request.
type Guard interface {
	Context() context.Context
	Release()
}

type lease struct {
	parent   context.Context
	probe    func(context.Context) error
	interval time.Duration
	ctx      context.Context
	cancel   context.CancelCauseFunc
	stop     chan struct{}
	done     chan struct{}
	once     sync.Once
	release  func()
}

// NewGuard shares the lifetime handling of local and distributed locks.
// A failed probe invalidates the guard; it never silently reacquires authority.
func NewGuard(ctx context.Context, release func(), interval time.Duration, probe func(context.Context) error) Guard {
	ctx, cancel := context.WithCancelCause(ctx)
	g := &lease{parent: ctx, probe: probe, interval: interval, cancel: cancel, stop: make(chan struct{}), done: make(chan struct{}), release: release}
	g.ctx = context.WithValue(ctx, guardContextKey{}, g)
	if probe == nil {
		close(g.done)
		return g
	}
	go func() {
		defer close(g.done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-g.stop:
				return
			case <-g.ctx.Done():
				return
			case <-ticker.C:
				check, cancel := context.WithTimeout(g.ctx, interval)
				err := probe(check)
				cancel()
				if err != nil {
					g.cancel(statebackend.LockLost(err))
					return
				}
			}
		}
	}()
	return g
}

type guardContextKey struct{}

// Validate checks each existing guard synchronously at a mutation boundary.
// It never acquires new authority. Backend-specific external fencing is still required
// for requests that may already have reached an independent system.
func Validate(ctx context.Context) error {
	if err := ContextError(ctx); err != nil {
		return err
	}
	for current := ctx; current != nil; {
		g, _ := current.Value(guardContextKey{}).(*lease)
		if g == nil {
			break
		}
		if err := ContextError(g.ctx); err != nil {
			return err
		}
		if g.probe != nil {
			check, cancel := context.WithTimeout(ctx, g.interval)
			err := g.probe(check)
			cancel()
			if err != nil {
				g.cancel(statebackend.LockLost(err))
				return ContextError(g.ctx)
			}
		}
		current = g.parent
	}
	return ContextError(ctx)
}

func (g *lease) Context() context.Context { return g.ctx }
func (g *lease) Release() {
	g.once.Do(func() { g.cancel(statebackend.ErrLockLost); close(g.stop); <-g.done; g.release() })
}

type Local struct{ locks sync.Map }

func NewLocal() *Local { return &Local{} }
func (l *Local) Acquire(parent context.Context, key string) (Guard, error) {
	ctx, cancel := context.WithTimeout(parent, AcquireTimeout)
	defer cancel()
	value, _ := l.locks.LoadOrStore(key, make(chan struct{}, 1))
	slot := value.(chan struct{})
	select {
	case slot <- struct{}{}:
	case <-ctx.Done():
		return nil, statebackend.LockUnavailable(ContextError(ctx))
	}
	if err := ContextError(ctx); err != nil {
		<-slot
		return nil, statebackend.LockUnavailable(err)
	}
	return NewGuard(parent, func() { <-slot }, 0, nil), nil
}

// ContextError retains the cause of an invalidated guard instead of reducing
// it to context.Canceled. An ordinary request cancellation stays unchanged.
func ContextError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		cause := context.Cause(ctx)
		if cause != nil && cause != err {
			return errors.Join(cause, err)
		}
		return err
	}
	return nil
}
