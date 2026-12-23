package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestTransactionalEntityOutboxAndIdempotency(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	meta := MutationMeta{Scope: "user-1", Key: "create-note-1", Operation: "entities.create", Fingerprint: "fingerprint-a", IdempotencyTTL: time.Hour}
	created, replayed, err := s.CreateEntityTransactional(context.Background(), "example.note", map[string]any{"title": "One"}, meta)
	if err != nil || replayed {
		t.Fatalf("first mutation failed: replayed=%v err=%v", replayed, err)
	}
	outbox, idem := mustS1fReliabilityCounts(t, s)
	if outbox != 1 || idem != 1 {
		t.Fatalf("unexpected reliability state: outbox=%d idempotency=%d", outbox, idem)
	}

	replayedRecord, replayed, err := s.CreateEntityTransactional(context.Background(), "example.note", map[string]any{"title": "One"}, meta)
	if err != nil || !replayed || replayedRecord.ID != created.ID {
		t.Fatalf("idempotent replay failed: %#v replayed=%v err=%v", replayedRecord, replayed, err)
	}
	if got := len(mustS1fListEntities(t, s, "example.note")); got != 1 {
		t.Fatalf("idempotent replay duplicated entity: %d", got)
	}
	outbox, idem = mustS1fReliabilityCounts(t, s)
	if outbox != 1 || idem != 1 {
		t.Fatalf("idempotent replay duplicated reliability records: outbox=%d idempotency=%d", outbox, idem)
	}

	conflict := meta
	conflict.Fingerprint = "fingerprint-b"
	if _, _, err := s.CreateEntityTransactional(context.Background(), "example.note", map[string]any{"title": "Other"}, conflict); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("expected idempotency conflict, got %v", err)
	}

	pending := mustS1fPendingOutbox(t, s, 10)
	if len(pending) != 1 || pending[0].Topic != "nelvi.entity.created" || pending[0].ID == "" {
		t.Fatalf("unexpected outbox event: %#v", pending)
	}
	var payload map[string]any
	if err := json.Unmarshal(pending[0].Data, &payload); err != nil || payload["entityType"] != "example.note" {
		t.Fatalf("invalid outbox payload: %#v err=%v", payload, err)
	}
	if err := s.AcknowledgeOutbox(context.Background(), []string{pending[0].ID}); err != nil {
		t.Fatal(err)
	}
	outbox, _ = mustS1fReliabilityCounts(t, s)
	if outbox != 0 {
		t.Fatalf("outbox ack failed: %d", outbox)
	}
}
