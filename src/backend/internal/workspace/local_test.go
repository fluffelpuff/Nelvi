package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLocalStorePersistsRecoveryOutsideMonolithicState(t *testing.T) {
	root := t.TempDir()
	store, err := OpenLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	session, err := store.Create(ctx, CreateInput{UserID: "user-a", OrganizationID: "org-a"})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.AcquireLease(ctx, AcquireLeaseInput{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-a", ConnectionID: "conn-a", Now: time.Now().UTC(), TTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	result, err := store.ApplyRecovery(ctx, ApplyInput{
		SessionID: session.ID, ClientInstanceID: "client-a", ConnectionID: "conn-a", LeaseGeneration: lease.Lease.Generation,
		ExpectedRevision: 0, MutationID: "mutation-1",
		Providers: []ProviderMutation{{ProviderID: "app:wiki:editor", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{"draft":"hello"}`)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Revision != 1 || result.Replayed {
		t.Fatalf("unexpected apply result: %#v", result)
	}
	snapshot, err := store.Get(ctx, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Session.Revision != 1 || len(snapshot.Providers) != 1 || string(snapshot.Providers[0].Payload) != `{"draft":"hello"}` {
		t.Fatalf("unexpected snapshot: %#v %#v", snapshot.Session, snapshot.Providers)
	}
	if _, err := os.Stat(filepath.Join(root, localDirName, session.ID, localSessionFile)); err != nil {
		t.Fatalf("workspace metadata not stored in dedicated directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "state.json")); err == nil {
		t.Fatal("workspace store must not create or rewrite Nelvi's monolithic state.json")
	}
}

func TestLocalStoreMutationReplayAndRevisionConflict(t *testing.T) {
	store, err := OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	session, _ := store.Create(ctx, CreateInput{UserID: "user-a"})
	leased, _ := store.AcquireLease(ctx, AcquireLeaseInput{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-a", ConnectionID: "conn-a", Now: time.Now().UTC(), TTL: time.Minute})
	input := ApplyInput{SessionID: session.ID, ClientInstanceID: "client-a", ConnectionID: "conn-a", LeaseGeneration: leased.Lease.Generation, ExpectedRevision: 0, MutationID: "m1", Providers: []ProviderMutation{{ProviderID: "window:1", ProviderKind: "window", SchemaVersion: 1, Payload: json.RawMessage(`{"x":20}`)}}}
	first, err := store.ApplyRecovery(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := store.ApplyRecovery(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if replay.Revision != first.Revision || !replay.Replayed {
		t.Fatalf("expected idempotent replay, got %#v", replay)
	}
	input.MutationID = "m2"
	if _, err := store.ApplyRecovery(ctx, input); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("expected revision conflict, got %v", err)
	}
}

func TestLocalStoreLeaseGenerationFencesOldOwner(t *testing.T) {
	store, err := OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now().UTC()
	session, _ := store.Create(ctx, CreateInput{UserID: "user-a"})
	first, err := store.AcquireLease(ctx, AcquireLeaseInput{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-a", ConnectionID: "conn-a", Now: now, TTL: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AcquireLease(ctx, AcquireLeaseInput{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-b", ConnectionID: "conn-b", Now: now.Add(500 * time.Millisecond), TTL: time.Minute}); !errors.Is(err, ErrLeaseHeld) {
		t.Fatalf("expected held lease, got %v", err)
	}
	second, err := store.AcquireLease(ctx, AcquireLeaseInput{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-b", ConnectionID: "conn-b", Now: now.Add(2 * time.Second), TTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if second.Lease.Generation <= first.Lease.Generation {
		t.Fatalf("generation did not advance: %d -> %d", first.Lease.Generation, second.Lease.Generation)
	}
	_, err = store.ApplyRecovery(ctx, ApplyInput{SessionID: session.ID, ClientInstanceID: "client-a", ConnectionID: "conn-a", LeaseGeneration: first.Lease.Generation, ExpectedRevision: 0, MutationID: "old", Providers: []ProviderMutation{{ProviderID: "app:a", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{}`)}}})
	if !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("old owner must be fenced, got %v", err)
	}
}

func TestLocalStoreCheckpointAndRecoverableList(t *testing.T) {
	store, err := OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now().UTC()
	session, _ := store.Create(ctx, CreateInput{UserID: "user-a", OrganizationID: "org-a"})
	leased, _ := store.AcquireLease(ctx, AcquireLeaseInput{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-a", ConnectionID: "conn-a", Now: now, TTL: time.Minute})
	applied, _ := store.ApplyRecovery(ctx, ApplyInput{SessionID: session.ID, ClientInstanceID: "client-a", ConnectionID: "conn-a", LeaseGeneration: leased.Lease.Generation, ExpectedRevision: 0, MutationID: "m1", Providers: []ProviderMutation{{ProviderID: "app:a", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{"draft":1}`)}}})
	checkpoint, err := store.Checkpoint(ctx, CheckpointInput{SessionID: session.ID, ClientInstanceID: "client-a", ConnectionID: "conn-a", LeaseGeneration: leased.Lease.Generation, ExpectedRevision: applied.Revision, Now: now.Add(time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	if checkpoint.CheckpointRevision != applied.Revision {
		t.Fatalf("checkpoint did not reach revision %d: %#v", applied.Revision, checkpoint)
	}
	items, err := store.ListRecoverable(ctx, "user-a", "org-a")
	if err != nil || len(items) != 1 {
		t.Fatalf("recoverable list: %d %v", len(items), err)
	}
	if _, err := store.End(ctx, session.ID, "client-a", "conn-a", leased.Lease.Generation, now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	items, err = store.ListRecoverable(ctx, "user-a", "org-a")
	if err != nil || len(items) != 0 {
		t.Fatalf("ended workspace must not be recoverable: %d %v", len(items), err)
	}
}

func TestLocalStoreRepeatedCheckpointAtSameRevisionSkipsMetadataWrite(t *testing.T) {
	store, err := OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	session, _ := store.Create(ctx, CreateInput{UserID: "user-a"})
	leased, _ := store.AcquireLease(ctx, AcquireLeaseInput{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-a", ConnectionID: "conn-a", Now: now, TTL: time.Minute})
	applied, err := store.ApplyRecovery(ctx, ApplyInput{SessionID: session.ID, ClientInstanceID: "client-a", ConnectionID: "conn-a", LeaseGeneration: leased.Lease.Generation, ExpectedRevision: 0, MutationID: "checkpoint-noop", Providers: []ProviderMutation{{ProviderID: "app:a", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{"draft":1}`)}}})
	if err != nil {
		t.Fatal(err)
	}
	firstAt := now.Add(time.Second)
	if _, err := store.Checkpoint(ctx, CheckpointInput{SessionID: session.ID, ClientInstanceID: "client-a", ConnectionID: "conn-a", LeaseGeneration: leased.Lease.Generation, ExpectedRevision: applied.Revision, Now: firstAt}); err != nil {
		t.Fatal(err)
	}
	first, err := store.GetSession(ctx, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !first.UpdatedAt.Equal(firstAt) {
		t.Fatalf("first checkpoint updatedAt=%s want=%s", first.UpdatedAt, firstAt)
	}
	secondAt := now.Add(10 * time.Second)
	if _, err := store.Checkpoint(ctx, CheckpointInput{SessionID: session.ID, ClientInstanceID: "client-a", ConnectionID: "conn-a", LeaseGeneration: leased.Lease.Generation, ExpectedRevision: applied.Revision, Now: secondAt}); err != nil {
		t.Fatal(err)
	}
	second, err := store.GetSession(ctx, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !second.UpdatedAt.Equal(first.UpdatedAt) {
		t.Fatalf("redundant checkpoint rewrote session metadata: first=%s second=%s", first.UpdatedAt, second.UpdatedAt)
	}
}

func TestLocalStoreOrphanProviderRevisionNeverBecomesVisible(t *testing.T) {
	store, err := OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now().UTC()
	session, _ := store.Create(ctx, CreateInput{UserID: "user-a"})
	leased, _ := store.AcquireLease(ctx, AcquireLeaseInput{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-a", ConnectionID: "conn-a", Now: now, TTL: time.Minute})

	// Simulate a crash after a provider revision file was fsynced but before
	// session.json advanced its provider head/revision.
	if err := store.saveProvider(session.ID, RecoveryProviderState{ProviderID: "app:orphan", ProviderKind: "app", SchemaVersion: 1, Revision: 1, Payload: json.RawMessage(`{"should":"not-appear"}`), UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyRecovery(ctx, ApplyInput{SessionID: session.ID, ClientInstanceID: "client-a", ConnectionID: "conn-a", LeaseGeneration: leased.Lease.Generation, ExpectedRevision: 0, MutationID: "m1", Providers: []ProviderMutation{{ProviderID: "app:real", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{"visible":true}`)}}}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := store.Get(ctx, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Providers) != 1 || snapshot.Providers[0].ProviderID != "app:real" {
		t.Fatalf("orphan recovery file became visible: %#v", snapshot.Providers)
	}
}

func TestLocalStoreLeaseGenerationFailsClosedAtPostgresBigintLimit(t *testing.T) {
	store, err := OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	session, err := store.Create(ctx, CreateInput{UserID: "user-a"})
	if err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	record, err := store.loadRecord(session.ID)
	if err == nil {
		record.LastLeaseGeneration = MaxLeaseGeneration
		record.Session.Lease = nil
		record.Session.Status = StatusSuspended
		err = store.saveRecord(record)
	}
	store.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.AcquireLease(ctx, AcquireLeaseInput{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-a", ConnectionID: "conn-a", Now: time.Now().UTC(), TTL: time.Minute})
	if !errors.Is(err, ErrLeaseGenerationExhausted) {
		t.Fatalf("expected generation exhaustion, got %v", err)
	}
}

func TestLocalStoreMutationIDIsBoundToRecoveryPayload(t *testing.T) {
	store, err := OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now().UTC()
	session, _ := store.Create(ctx, CreateInput{UserID: "user-a"})
	leased, _ := store.AcquireLease(ctx, AcquireLeaseInput{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-a", ConnectionID: "conn-a", Now: now, TTL: time.Minute})
	first := ApplyInput{SessionID: session.ID, ClientInstanceID: "client-a", ConnectionID: "conn-a", LeaseGeneration: leased.Lease.Generation, ExpectedRevision: 0, MutationID: "stable-id", Providers: []ProviderMutation{{ProviderID: "app:a", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{"draft":1}`)}}}
	if _, err := store.ApplyRecovery(ctx, first); err != nil {
		t.Fatal(err)
	}
	changed := first
	changed.Providers = []ProviderMutation{{ProviderID: "app:a", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{"draft":2}`)}}
	if _, err := store.ApplyRecovery(ctx, changed); !errors.Is(err, ErrMutationConflict) {
		t.Fatalf("mutation id reuse with different data must fail, got %v", err)
	}
}

func TestMutationDigestIncludesExpectedRevisionAndProviderOrder(t *testing.T) {
	base := ApplyInput{ExpectedRevision: 4, Providers: []ProviderMutation{{ProviderID: "a", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{"x":1}`)}, {ProviderID: "b", ProviderKind: "window", SchemaVersion: 2, Payload: json.RawMessage(`{"x":2}`)}}}
	if MutationDigest(base) == "" {
		t.Fatal("mutation digest is empty")
	}
	changedRevision := base
	changedRevision.ExpectedRevision++
	if MutationDigest(base) == MutationDigest(changedRevision) {
		t.Fatal("expectedRevision must be part of mutation digest")
	}
	reordered := base
	reordered.Providers = []ProviderMutation{base.Providers[1], base.Providers[0]}
	if MutationDigest(base) == MutationDigest(reordered) {
		t.Fatal("provider batch ordering must be bound by the mutation digest")
	}
}

func TestLocalStoreLostAckReplaySurvivesReattachAndRestart(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	now := time.Now().UTC()
	store, err := OpenLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	session, _ := store.Create(ctx, CreateInput{UserID: "user-a"})
	leased, err := store.AcquireLease(ctx, AcquireLeaseInput{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-a", ConnectionID: "conn-old", Now: now, TTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	input := ApplyInput{SessionID: session.ID, ClientInstanceID: "client-a", ConnectionID: "conn-old", LeaseGeneration: leased.Lease.Generation, ExpectedRevision: 0, MutationID: "lost-ack", Providers: []ProviderMutation{{ProviderID: "app:a", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{"draft":"durable"}`)}}}
	committed, err := store.ApplyRecovery(ctx, input)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate Core restart: reconstruct the store from disk, then reconnect the
	// same client with the persisted fencing generation but a new WebSocket id.
	restarted, err := OpenLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	reconnected, err := restarted.ReattachLease(ctx, ReattachLeaseInput{SessionID: session.ID, ClientInstanceID: "client-a", ConnectionID: "conn-new", Generation: leased.Lease.Generation, Now: now.Add(time.Second), TTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	input.ConnectionID = "conn-new"
	input.LeaseGeneration = reconnected.Lease.Generation
	replay, err := restarted.ApplyRecovery(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if !replay.Replayed || replay.Revision != committed.Revision {
		t.Fatalf("lost ACK retry after restart/reattach was not idempotent: committed=%#v replay=%#v", committed, replay)
	}
	checkpoint1, err := restarted.Checkpoint(ctx, CheckpointInput{SessionID: session.ID, ClientInstanceID: "client-a", ConnectionID: "conn-new", LeaseGeneration: reconnected.Lease.Generation, ExpectedRevision: committed.Revision, Now: now.Add(2 * time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	checkpoint2, err := restarted.Checkpoint(ctx, CheckpointInput{SessionID: session.ID, ClientInstanceID: "client-a", ConnectionID: "conn-new", LeaseGeneration: reconnected.Lease.Generation, ExpectedRevision: committed.Revision, Now: now.Add(3 * time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	if checkpoint2.CheckpointRevision != checkpoint1.CheckpointRevision || checkpoint2.Revision != checkpoint1.Revision {
		t.Fatalf("checkpoint retry after a lost ACK must be idempotent: first=%#v second=%#v", checkpoint1, checkpoint2)
	}
}

func TestLocalWorkspaceBackupRedactsLeaseAndRestoresGeneration(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	store, err := OpenLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	session, _ := store.Create(ctx, CreateInput{UserID: "user-a", OrganizationID: "org-a"})
	leased, err := store.AcquireLease(ctx, AcquireLeaseInput{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-secret", ConnectionID: "connection-secret", Now: now, TTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyRecovery(ctx, ApplyInput{SessionID: session.ID, ClientInstanceID: "client-secret", ConnectionID: "connection-secret", LeaseGeneration: leased.Lease.Generation, ExpectedRevision: 0, MutationID: "backup", Providers: []ProviderMutation{{ProviderID: "app:a", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{"draft":true}`)}}}); err != nil {
		t.Fatal(err)
	}
	raw, err := store.ExportWorkspaceBackup(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("client-secret")) || bytes.Contains(raw, []byte("connection-secret")) {
		t.Fatalf("workspace backup leaked live lease identity: %s", raw)
	}
	doc, err := DecodeBackupDocument(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Sessions) != 1 || doc.Sessions[0].Session.Status != StatusSuspended || doc.Sessions[0].LastLeaseGeneration != leased.Lease.Generation {
		t.Fatalf("unexpected workspace backup document: %#v", doc)
	}
	if err := store.RestoreWorkspaceBackup(ctx, raw); err != nil {
		t.Fatal(err)
	}
	restored, err := store.GetSession(ctx, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Lease != nil || restored.Status != StatusSuspended {
		t.Fatalf("restore resurrected lease ownership: %#v", restored)
	}
	fresh, err := store.AcquireLease(ctx, AcquireLeaseInput{SessionID: session.ID, UserID: "user-a", ClientInstanceID: "client-new", ConnectionID: "connection-new", Now: now.Add(time.Second), TTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Lease.Generation <= leased.Lease.Generation {
		t.Fatalf("fencing generation did not advance after restore: old=%d new=%d", leased.Lease.Generation, fresh.Lease.Generation)
	}
}

func TestOpenLocalRecoversInterruptedWorkspaceRestore(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	store, err := OpenLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	session, err := store.Create(ctx, CreateInput{UserID: "user-a"})
	if err != nil {
		t.Fatal(err)
	}
	previous := filepath.Join(root, localRestoreOldPrefix+"20261003T223000.000000000")
	if err := os.Rename(filepath.Join(root, localDirName), previous); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(root, localRestoreStagePrefix+"orphan")
	if err := os.MkdirAll(stage, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "partial"), []byte("incomplete"), 0o600); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.GetSession(ctx, session.ID); err != nil {
		t.Fatalf("interrupted restore did not recover previous complete workspace store: %v", err)
	}
	if _, err := os.Stat(stage); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphan restore stage was not cleaned up: %v", err)
	}
}

func TestOpenLocalUpgradeFromRC6LeavesLegacyStateUntouched(t *testing.T) {
	root := t.TempDir()
	legacy := []byte(`{"version":1,"legacy":"rc6"}`)
	legacyPath := filepath.Join(root, "nelvi-state.json")
	if err := os.WriteFile(legacyPath, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(context.Background(), CreateInput{UserID: "user-a"}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, legacy) {
		t.Fatalf("RC7 workspace initialization rewrote RC6 nelvi-state.json: %s", got)
	}
}
