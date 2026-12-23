package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"nelvi/internal/lockservice"
)

func TestS1FinalGuardLostBeforeOAuthCommit(t *testing.T) {
	db, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	record := OAuthStateRecord{Key: "test:ticket", Envelope: json.RawMessage(`{"sealed":"old"}`)}
	if err := db.SaveOAuthRecord(ctx, record); err != nil {
		t.Fatal(err)
	}
	lost := errors.New("test lost coordination authority")
	guard := lockservice.NewGuard(ctx, func() {}, time.Hour, func(context.Context) error { return lost })
	defer guard.Release()
	if _, found, err := db.ConsumeOAuthRecord(guard.Context(), record.Key); found || !errors.Is(err, lost) {
		t.Fatalf("consume after lost guard: %v %v", found, err)
	}
	if stored, found, err := db.OAuthRecord(ctx, record.Key); err != nil || !found || string(stored.Envelope) != string(record.Envelope) {
		t.Fatalf("ticket lost: %v %v", found, err)
	}
	if _, found, err := db.ConsumeOAuthRecord(ctx, record.Key); err != nil || !found {
		t.Fatalf("recovery consume: %v %v", found, err)
	}
}

func TestS1FinalSchedulerAtomicMarkerAndJob(t *testing.T) {
	backend := &memoryBackend{}
	db, _, err := OpenWithBackend(backend, "", "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	marker := ScheduleMarker{Scope: "system", Namespace: "nar.scheduler", Key: "test", Slot: "slot1", FiredAt: time.Now().UTC()}
	meta := MutationMeta{Scope: "nar-scheduler:test", Key: "slot1", Operation: "nar.schedule", Fingerprint: "test", IdempotencyTTL: time.Hour, Schedule: &marker}
	input := EnqueueJobInput{Type: "nar.worker", OwnerID: "system:nar-scheduler"}
	backend.failSave = true
	if _, _, err := db.EnqueueJob(ctx, input, meta); err == nil {
		t.Fatal("expected commit failure")
	}
	backend.failSave = false
	if _, found, err := db.Setting(ctx, marker.Scope, marker.OwnerID, marker.Namespace, marker.Key); err != nil || found {
		t.Fatalf("marker survived failed job: %v %v", found, err)
	}
	job, _, err := db.EnqueueJob(ctx, input, meta)
	if err != nil {
		t.Fatal(err)
	}
	item, found, err := db.Setting(ctx, marker.Scope, marker.OwnerID, marker.Namespace, marker.Key)
	if err != nil || !found || item.Value.(map[string]any)["jobId"] != job.ID {
		t.Fatalf("marker not committed with job: %+v %v", item, err)
	}
	if _, _, err := db.EnqueueJob(ctx, input, meta); !errors.Is(err, ErrScheduleAlreadyFired) {
		t.Fatalf("duplicate slot accepted: %v", err)
	}
}

func TestS1FinalFileEventAtomicWithMutation(t *testing.T) {
	backend := &memoryBackend{}
	db, _, err := OpenWithBackend(backend, "", "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	input := FileCreateInput{Name: "s1-test", Path: "/s1-test", ParentPath: "/", Scope: FileScopeSystem}
	before, err := db.PendingOutbox(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	backend.failSave = true
	if _, err := db.CreateFolder(context.Background(), input); err == nil {
		t.Fatal("expected failure")
	}
	backend.failSave = false
	events, err := db.PendingOutbox(ctx, 100)
	if err != nil || len(events) != len(before) {
		t.Fatalf("failed mutation emitted event: %v %v", len(events), err)
	}
	if _, found, err := db.FileByPath(ctx, input.Path); err != nil || found {
		t.Fatalf("failed mutation persisted folder: %v %v", found, err)
	}
	record, err := db.CreateFolder(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	events, err = db.PendingOutbox(ctx, 100)
	if err != nil || len(events) != len(before)+1 {
		t.Fatalf("missing committed file event: %v %v", len(events), err)
	}
	var payload map[string]any
	event := events[len(events)-1]
	if err := json.Unmarshal(event.Data, &payload); err != nil || event.Topic != "nelvi.file.created" || payload["itemId"] != record.ID {
		t.Fatalf("incorrect file event: %+v %v", event, err)
	}
}

func TestS1FinalFileAuthorityRejectsStaleRevision(t *testing.T) {
	db, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	actor, ok, err := db.UserByUsername(ctx, "admin")
	if err != nil || !ok {
		t.Fatalf("admin: %v %v", ok, err)
	}
	root, err := db.CreateFolder(context.Background(), FileCreateInput{Name: "s1-authority", Path: "/s1-authority", ParentPath: "/", Scope: FileScopeUser, OrganizationID: DefaultOrganizationID, OwnerID: actor.ID})
	if err != nil {
		t.Fatal(err)
	}
	child, err := db.CreateFolder(context.Background(), FileCreateInput{Name: "child", Path: root.Path + "/child", ParentPath: root.Path, Scope: FileScopeUser, OrganizationID: DefaultOrganizationID, OwnerID: actor.ID})
	if err != nil {
		t.Fatal(err)
	}
	root, err = db.SetFileGrants(context.Background(), root.ID, []FileGrant{{PrincipalType: "user", PrincipalID: "recipient", Permissions: []string{"read"}}})
	if err != nil {
		t.Fatal(err)
	}
	authority, chain, err := db.FileAuthorizationSnapshot(ctx, actor.ID, DefaultOrganizationID, child, false)
	if err != nil || !authority.Found || len(chain) != 2 || len(chain[1].Grants) != 1 {
		t.Fatalf("invalid file authority chain: %+v %v", chain, err)
	}
	if _, err = db.SetFileGrants(context.Background(), child.ID, []FileGrant{{PrincipalType: "user", PrincipalID: "recipient", Permissions: []string{"read"}}}); err != nil {
		t.Fatal(err)
	}
	_, chain, err = db.FileAuthorizationSnapshot(ctx, actor.ID, DefaultOrganizationID, child, false)
	if err != nil || len(chain) != 0 {
		t.Fatalf("stale file revision accepted: %v %v", chain, err)
	}
	_, chain, err = db.FileAuthorizationSnapshot(ctx, actor.ID, DefaultOrganizationID, child, true)
	if err != nil || len(chain) != 2 {
		t.Fatalf("historical event unavailable: %v %v", chain, err)
	}
}
