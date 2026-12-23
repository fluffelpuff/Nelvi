package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestLeaseManagerTwoCoreNodesShareSingleOwner(t *testing.T) {
	store, err := OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	policy := LeasePolicy{TTL: 60 * time.Second, RenewBefore: 20 * time.Second}
	coreA, err := NewLeaseManager(store, policy)
	if err != nil {
		t.Fatal(err)
	}
	coreB, err := NewLeaseManager(store, policy)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 3, 18, 0, 0, 0, time.UTC)
	coreA.now = func() time.Time { return now }
	coreB.now = func() time.Time { return now }

	ctx := context.Background()
	session, err := store.Create(ctx, CreateInput{UserID: "user-a"})
	if err != nil {
		t.Fatal(err)
	}
	grantA, err := coreA.Claim(ctx, LeaseClaim{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-a", ConnectionID: "core-a/conn-1"})
	if err != nil {
		t.Fatal(err)
	}
	if grantA.Generation != 1 {
		t.Fatalf("first generation=%d, want 1", grantA.Generation)
	}
	if _, err := coreB.Claim(ctx, LeaseClaim{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-b", ConnectionID: "core-b/conn-1"}); !errors.Is(err, ErrLeaseHeld) {
		t.Fatalf("second core must see held lease, got %v", err)
	}
}

func TestLeaseManagerReconnectKeepsGenerationDuringGrace(t *testing.T) {
	store, _ := OpenLocal(t.TempDir())
	manager, _ := NewLeaseManager(store, LeasePolicy{TTL: 60 * time.Second, RenewBefore: 20 * time.Second})
	now := time.Date(2026, 10, 3, 18, 0, 0, 0, time.UTC)
	manager.now = func() time.Time { return now }
	ctx := context.Background()
	session, _ := store.Create(ctx, CreateInput{UserID: "user-a"})
	first, err := manager.Claim(ctx, LeaseClaim{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-a", ConnectionID: "conn-1"})
	if err != nil {
		t.Fatal(err)
	}

	// A fresh claim with only the copied clientInstanceId is insufficient while
	// the lease is live; the fencing generation is required for reattach.
	if _, err := manager.Claim(ctx, LeaseClaim{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-a", ConnectionID: "conn-copy"}); !errors.Is(err, ErrLeaseHeld) {
		t.Fatalf("same client id without generation must not reattach: %v", err)
	}

	now = now.Add(10 * time.Second)
	reconnected, err := manager.Claim(ctx, LeaseClaim{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-a", ConnectionID: "conn-2", Generation: first.Generation})
	if err != nil {
		t.Fatal(err)
	}
	if reconnected.Generation != first.Generation {
		t.Fatalf("generation changed inside grace: %d -> %d", first.Generation, reconnected.Generation)
	}
	if !reconnected.ExpiresAt.Equal(now.Add(60 * time.Second)) {
		t.Fatalf("reattach did not renew expiry: %s", reconnected.ExpiresAt)
	}
}

func TestLeaseManagerExpiredLeaseCanMoveAndFencesOldClient(t *testing.T) {
	store, _ := OpenLocal(t.TempDir())
	policy := LeasePolicy{TTL: time.Minute, RenewBefore: 20 * time.Second}
	coreA, _ := NewLeaseManager(store, policy)
	coreB, _ := NewLeaseManager(store, policy)
	now := time.Date(2026, 10, 3, 18, 0, 0, 0, time.UTC)
	coreA.now = func() time.Time { return now }
	coreB.now = func() time.Time { return now }
	ctx := context.Background()
	session, _ := store.Create(ctx, CreateInput{UserID: "user-a"})
	first, _ := coreA.Claim(ctx, LeaseClaim{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-a", ConnectionID: "core-a/conn"})

	now = now.Add(61 * time.Second)
	second, err := coreB.Claim(ctx, LeaseClaim{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-b", ConnectionID: "core-b/conn"})
	if err != nil {
		t.Fatal(err)
	}
	if second.Generation <= first.Generation {
		t.Fatalf("fencing generation did not advance: %d -> %d", first.Generation, second.Generation)
	}

	_, err = store.ApplyRecovery(ctx, ApplyInput{
		SessionID: session.ID, ClientInstanceID: "client-a", ConnectionID: first.ConnectionID, LeaseGeneration: first.Generation,
		ExpectedRevision: 0, MutationID: "old-client-write",
		Providers: []ProviderMutation{{ProviderID: "app:a", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{"draft":"old"}`)}},
	})
	if !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("old client was not fenced after ownership moved: %v", err)
	}

	if _, err := coreA.Claim(ctx, LeaseClaim{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-a", ConnectionID: "core-a/late", Generation: first.Generation}); !errors.Is(err, ErrLeaseHeld) {
		t.Fatalf("old client must not reclaim while new lease is live: %v", err)
	}
}

func TestLeaseManagerRenewsOnlyWhenDue(t *testing.T) {
	store, _ := OpenLocal(t.TempDir())
	manager, _ := NewLeaseManager(store, LeasePolicy{TTL: 90 * time.Second, RenewBefore: 30 * time.Second})
	now := time.Date(2026, 10, 3, 18, 0, 0, 0, time.UTC)
	manager.now = func() time.Time { return now }
	ctx := context.Background()
	session, _ := store.Create(ctx, CreateInput{UserID: "user-a"})
	grant, _ := manager.Claim(ctx, LeaseClaim{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-a", ConnectionID: "conn-1"})

	now = now.Add(30 * time.Second)
	unchanged, renewed, err := manager.RenewIfDue(ctx, grant, "conn-1")
	if err != nil || renewed {
		t.Fatalf("early heartbeat caused lease write: renewed=%v err=%v", renewed, err)
	}
	if unchanged.ExpiresAt != grant.ExpiresAt {
		t.Fatal("early renewal changed grant")
	}

	now = grant.RenewAt
	updated, renewed, err := manager.RenewIfDue(ctx, grant, "conn-1")
	if err != nil || !renewed {
		t.Fatalf("due lease was not renewed: renewed=%v err=%v", renewed, err)
	}
	if updated.Generation != grant.Generation || !updated.ExpiresAt.After(grant.ExpiresAt) {
		t.Fatalf("unexpected renewed grant: %#v", updated)
	}
}

func TestExpiredActiveSessionIsEffectivelySuspendedWithoutWrite(t *testing.T) {
	now := time.Now().UTC()
	session := Session{Status: StatusActive, Lease: &Lease{ClientInstanceID: "client-a", ConnectionID: "conn-a", Generation: 2, ExpiresAt: now.Add(-time.Second)}}
	if session.EffectiveStatusAt(now) != StatusSuspended || !session.RecoverableAt(now) || session.HasActiveLeaseAt(now) {
		t.Fatalf("expired lease did not become read-only suspended view: %#v", session)
	}
}

func TestLeaseManagerReattachRotatesConnectionAndFencesOldSocket(t *testing.T) {
	store, _ := OpenLocal(t.TempDir())
	manager, _ := NewLeaseManager(store, LeasePolicy{TTL: 60 * time.Second, RenewBefore: 20 * time.Second})
	now := time.Now().UTC().Truncate(time.Second)
	manager.now = func() time.Time { return now }
	ctx := context.Background()
	session, _ := store.Create(ctx, CreateInput{UserID: "user-a"})
	first, err := manager.Claim(ctx, LeaseClaim{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-a", ConnectionID: "conn-old"})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Second)
	second, err := manager.Claim(ctx, LeaseClaim{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-a", ConnectionID: "conn-new", Generation: first.Generation})
	if err != nil {
		t.Fatal(err)
	}
	if second.Generation != first.Generation || second.ConnectionID != "conn-new" {
		t.Fatalf("reattach did not rotate only the connection: old=%#v new=%#v", first, second)
	}

	provider := []ProviderMutation{{ProviderID: "app:a", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{"draft":"old-socket"}`)}}
	if _, err := store.ApplyRecovery(ctx, ApplyInput{SessionID: session.ID, ClientInstanceID: "client-a", ConnectionID: "conn-old", LeaseGeneration: first.Generation, ExpectedRevision: 0, MutationID: "old-socket-write", Providers: provider}); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("old socket recovery write must be fenced after reattach, got %v", err)
	}
	if _, err := store.Checkpoint(ctx, CheckpointInput{SessionID: session.ID, ClientInstanceID: "client-a", ConnectionID: "conn-old", LeaseGeneration: first.Generation, ExpectedRevision: 0, Now: now}); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("old socket checkpoint must be fenced after reattach, got %v", err)
	}
	if _, err := store.ReleaseLease(ctx, ReleaseLeaseInput{SessionID: session.ID, ClientInstanceID: "client-a", ConnectionID: "conn-old", Generation: first.Generation, Now: now}); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("old socket release must be fenced after reattach, got %v", err)
	}
	if _, err := store.ApplyRecovery(ctx, ApplyInput{SessionID: session.ID, ClientInstanceID: "client-a", ConnectionID: "conn-new", LeaseGeneration: second.Generation, ExpectedRevision: 0, MutationID: "new-socket-write", Providers: provider}); err != nil {
		t.Fatalf("new socket should own recovery writes: %v", err)
	}
}

func TestLeaseGrantKeepsAuthorizationContextServerOnly(t *testing.T) {
	grant := LeaseGrant{SessionID: "workspace-a", ClientInstanceID: "client-a", UserID: "user-secret", OrganizationID: "org-secret", Generation: 3, ExpiresAt: time.Now().UTC().Add(time.Minute)}
	raw, err := json.Marshal(grant)
	if err != nil {
		t.Fatal(err)
	}
	encoded := string(raw)
	if strings.Contains(encoded, "user-secret") || strings.Contains(encoded, "org-secret") || strings.Contains(encoded, "userId") || strings.Contains(encoded, "organizationId") {
		t.Fatalf("server-only lease authorization context leaked to JSON: %s", encoded)
	}
}

func TestLeaseManagerConcurrentMultiCoreClaimHasSingleWinner(t *testing.T) {
	store, err := OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	policy := LeasePolicy{TTL: time.Minute, RenewBefore: 20 * time.Second}
	coreA, _ := NewLeaseManager(store, policy)
	coreB, _ := NewLeaseManager(store, policy)
	now := time.Date(2026, 10, 3, 23, 0, 0, 0, time.UTC)
	coreA.now = func() time.Time { return now }
	coreB.now = func() time.Time { return now }
	session, err := store.Create(context.Background(), CreateInput{UserID: "user-a"})
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		grant LeaseGrant
		err   error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	claim := func(manager *LeaseManager, client, connection string) {
		<-start
		grant, err := manager.Claim(context.Background(), LeaseClaim{SessionID: session.ID, UserID: "user-a", ClientInstanceID: client, ConnectionID: connection})
		results <- result{grant: grant, err: err}
	}
	go claim(coreA, "client-a", "core-a/conn")
	go claim(coreB, "client-b", "core-b/conn")
	close(start)
	first := <-results
	second := <-results
	winners := 0
	held := 0
	for _, item := range []result{first, second} {
		if item.err == nil {
			winners++
			if item.grant.Generation != 1 {
				t.Fatalf("winning generation=%d want=1", item.grant.Generation)
			}
		} else if errors.Is(item.err, ErrLeaseHeld) {
			held++
		} else {
			t.Fatalf("unexpected concurrent claim error: %v", item.err)
		}
	}
	if winners != 1 || held != 1 {
		t.Fatalf("concurrent claim winners=%d held=%d, want 1/1", winners, held)
	}
}
