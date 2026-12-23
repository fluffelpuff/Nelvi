package jobqueue

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"nelvi/internal/store"
)

func TestRepositoryQueueUsesLeaseBackedStore(t *testing.T) {
	dataStore, _, err := store.Open(filepath.Join(t.TempDir(), "data"), "admin", "very-secure-password")
	if err != nil {
		t.Fatal(err)
	}
	q := NewRepository(dataStore, "local")
	if q.Backend() != "local" {
		t.Fatalf("backend=%q", q.Backend())
	}
	admin := mustListUsers(t, dataStore)[0]
	job, _, err := q.Enqueue(context.Background(), store.EnqueueJobInput{Type: "command", OwnerID: admin.ID, CommandID: "test", Payload: map[string]any{}, MaxAttempts: 1}, store.MutationMeta{})
	if err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := q.Claim(context.Background(), time.Now().UTC(), "worker-a", time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim ok=%v err=%v", ok, err)
	}
	if claimed.ID != job.ID || claimed.LeaseOwner != "worker-a" {
		t.Fatalf("claimed=%#v", claimed)
	}
	if _, err := q.Complete(context.Background(), job.ID, "worker-a", map[string]any{"ok": true}); err != nil {
		t.Fatal(err)
	}
	current, ok := mustS1fGet(t, q, job.ID)
	if !ok || current.State != store.JobSuccess {
		t.Fatalf("current=%#v ok=%v", current, ok)
	}
}
