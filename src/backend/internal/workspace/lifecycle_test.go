package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLifecycleExpiresLeaseAt120SecondsAndFencesStaleOwner(t *testing.T) {
	ctx := context.Background()
	store, err := OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	session, err := store.Create(ctx, CreateInput{UserID: "alice", OrganizationID: "team"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	manager, err := NewLeaseManager(store, LeasePolicy{TTL: 120 * time.Second, RenewBefore: 40 * time.Second, RecoveryRetention: 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	manager.now = func() time.Time { return now }
	first, err := manager.Claim(ctx, LeaseClaim{SessionID: session.ID, UserID: "alice", OrganizationID: "team", ClientInstanceID: "desktop-a", ConnectionID: "conn-a"})
	if err != nil {
		t.Fatal(err)
	}
	if !first.ExpiresAt.Equal(now.Add(120 * time.Second)) {
		t.Fatalf("lease expires %s", first.ExpiresAt)
	}
	if _, err := store.Cleanup(ctx, now.Add(119*time.Second), 24*time.Hour); err != nil {
		t.Fatal(err)
	}
	state, err := store.GetSession(ctx, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusActive || !state.HasActiveLeaseAt(now.Add(119*time.Second)) {
		t.Fatal("live session suspended")
	}
	after, err := store.Cleanup(ctx, now.Add(121*time.Second), 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if after.Suspended != 1 || after.Removed != 0 {
		t.Fatalf("cleanup=%+v", after)
	}
	state, err = store.GetSession(ctx, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusSuspended || state.Lease != nil {
		t.Fatalf("not suspended: %+v", state)
	}
	if _, err := store.RenewLease(ctx, RenewLeaseInput{SessionID: session.ID, ClientInstanceID: "desktop-a", ConnectionID: "conn-a", Generation: first.Generation, Now: now.Add(122 * time.Second), TTL: 120 * time.Second}); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("stale owner renewed: %v", err)
	}
	now = now.Add(122 * time.Second)
	second, err := manager.Claim(ctx, LeaseClaim{SessionID: session.ID, UserID: "alice", OrganizationID: "team", ClientInstanceID: "desktop-b", ConnectionID: "conn-b"})
	if err != nil {
		t.Fatal(err)
	}
	if second.Generation <= first.Generation {
		t.Fatal("takeover did not fence previous generation")
	}
	// A resumed active lease must never be discarded just because a cleanup runs.
	if result, err := store.Cleanup(ctx, now.Add(10*time.Second), 24*time.Hour); err != nil || result.Removed != 0 {
		t.Fatalf("new owner deleted: %v %+v", err, result)
	}
}

func TestLifecycleKeepsRecoveryForOneDayThenDeletesProviders(t *testing.T) {
	ctx := context.Background()
	store, err := OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	session, err := store.Create(ctx, CreateInput{UserID: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	lease, err := store.AcquireLease(ctx, AcquireLeaseInput{SessionID: session.ID, UserID: "alice", ClientInstanceID: "a", ConnectionID: "c", Now: now, TTL: 120 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.ApplyRecovery(ctx, ApplyInput{SessionID: session.ID, ClientInstanceID: "a", ConnectionID: "c", LeaseGeneration: lease.Lease.Generation, ExpectedRevision: 0, MutationID: "change-1", Providers: []ProviderMutation{{ProviderID: "editor", ProviderKind: "app", SchemaVersion: 1, Payload: []byte(`{"draft":"keep"}`)}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.ReleaseLease(ctx, ReleaseLeaseInput{SessionID: session.ID, ClientInstanceID: "a", ConnectionID: "c", Generation: lease.Lease.Generation, Now: now}); err != nil {
		t.Fatal(err)
	}
	rec, err := store.loadRecord(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	rec.Session.UpdatedAt = now.Add(-23 * time.Hour)
	if err = store.saveRecord(rec); err != nil {
		t.Fatal(err)
	}
	if result, err := store.Cleanup(ctx, now, 24*time.Hour); err != nil || result.Removed != 0 {
		t.Fatalf("should be recoverable: %v %+v", err, result)
	}
	snapshot, err := store.Get(ctx, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Providers) != 1 {
		t.Fatalf("lost recovery data: %+v", snapshot)
	}
	rec.Session.UpdatedAt = now.Add(-25 * time.Hour)
	if err = store.saveRecord(rec); err != nil {
		t.Fatal(err)
	}
	result, err := store.Cleanup(ctx, now, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if result.Removed != 1 {
		t.Fatalf("expected purge %+v", result)
	}
	if _, err = store.Get(ctx, session.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old recovery still present: %v", err)
	}
	if _, err = os.Stat(filepath.Join(store.root, session.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old provider directory remains: %v", err)
	}
}

func TestLifecycleRejectsExpiredRecoveryEvenBeforeCleanup(t *testing.T) {
	ctx := context.Background()
	store, err := OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	session, err := store.Create(ctx, CreateInput{UserID: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := store.loadRecord(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	rec.Session.UpdatedAt = time.Now().UTC().Add(-25 * time.Hour)
	if err = store.saveRecord(rec); err != nil {
		t.Fatal(err)
	}
	manager, err := NewLeaseManager(store, LeasePolicy{TTL: 120 * time.Second, RenewBefore: 40 * time.Second, RecoveryRetention: 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	_, err = manager.Claim(ctx, LeaseClaim{SessionID: session.ID, UserID: "alice", ClientInstanceID: "client", ConnectionID: "conn"})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired recovery can be reopened: %v", err)
	}
}

func TestHeartbeatRenewsFull120SecondLeaseAndRejectsAfterExpiry(t *testing.T) {
	ctx := context.Background()
	store, err := OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Create(ctx, CreateInput{UserID: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	manager, err := NewLeaseManager(store, LeasePolicy{TTL: 120 * time.Second, RenewBefore: 40 * time.Second, RecoveryRetention: 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	manager.now = func() time.Time { return now }
	grant, err := manager.Claim(ctx, LeaseClaim{SessionID: s.ID, UserID: "alice", ClientInstanceID: "desktop", ConnectionID: "ws"})
	if err != nil {
		t.Fatal(err)
	}
	for _, offset := range []time.Duration{30 * time.Second, 60 * time.Second, 90 * time.Second} {
		now = grant.ExpiresAt.Add(-120 * time.Second).Add(30 * time.Second)
		// Consecutive acknowledged heartbeats keep pushing the deadline out.
		renewed, err := manager.RenewOnHeartbeat(ctx, grant, "ws")
		if err != nil {
			t.Fatal(err)
		}
		if !renewed.ExpiresAt.Equal(now.Add(120 * time.Second)) {
			t.Fatalf("at step %s: deadline %s", offset, renewed.ExpiresAt)
		}
		grant = renewed
	}
	now = grant.ExpiresAt.Add(time.Second)
	if _, err := manager.RenewOnHeartbeat(ctx, grant, "ws"); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("heartbeat after deadline must fail: %v", err)
	}
}
