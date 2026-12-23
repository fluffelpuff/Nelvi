package store

import (
	"context"
	"errors"
	"nelvi/internal/statebackend"
	"testing"
)

type s103CommitFault struct {
	*coordinatedMemoryBackend
	fail    bool
	applied bool
}
type s103FaultGuard struct {
	statebackend.StateGuard
	backend *s103CommitFault
}

func (b *s103CommitFault) AcquireState(ctx context.Context) (statebackend.StateGuard, error) {
	guard, err := b.coordinatedMemoryBackend.AcquireState(ctx)
	if err != nil {
		return nil, err
	}
	return &s103FaultGuard{guard, b}, nil
}
func (g *s103FaultGuard) SaveVersioned(ctx context.Context, raw []byte) (uint64, error) {
	if !g.backend.fail {
		return g.StateGuard.SaveVersioned(ctx, raw)
	}
	if g.backend.applied {
		if _, err := g.StateGuard.SaveVersioned(ctx, raw); err != nil {
			return 0, err
		}
	}
	return 0, statebackend.ErrCommitUnknown
}
func TestS103StoreClassifiesAcquisitionReloadAndCommit(t *testing.T) {
	b := &s103CommitFault{coordinatedMemoryBackend: &coordinatedMemoryBackend{}}
	s, _, err := OpenWithBackend(b, "", "admin", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	b.failLock = true
	if _, err = s.CreateUser(context.Background(), "lockfailed", "Lock Failed", "user", "0123456789abcdef"); !errors.Is(err, statebackend.ErrUnavailable) || !errors.Is(err, statebackend.ErrLockUnavailable) {
		t.Fatalf("lock category %v", err)
	}
	b.failLock = false
	b.failRead = true
	if _, err = s.CreateUser(context.Background(), "readfailed", "Read Failed", "user", "0123456789abcdef"); !errors.Is(err, statebackend.ErrUnavailable) || errors.Is(err, statebackend.ErrLockUnavailable) {
		t.Fatalf("reload category %v", err)
	}
	b.failRead = false
	for _, applied := range []bool{false, true} {
		name := "notapplied"
		if applied {
			name = "applied"
		}
		b.fail = true
		b.applied = applied
		if _, err = s.CreateUser(context.Background(), name, name, "user", "0123456789abcdef"); !errors.Is(err, statebackend.ErrCommitUnknown) || errors.Is(err, statebackend.ErrUnavailable) {
			t.Fatalf("commit category %v", err)
		}
		b.fail = false
		_, found, err := s.UserByUsername(context.Background(), name)
		if err != nil || found != applied {
			t.Fatalf("reconciliation applied=%v, found=%v err=%v", applied, found, err)
		}
	}
	if _, err = s.CreateUser(context.Background(), "recovered", "Recovered", "user", "0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
}
