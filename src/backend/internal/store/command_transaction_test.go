package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestCommandTransactionCommitsMutationEventsAuditAndIdempotencyTogether(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	meta := MutationMeta{Scope: "user-1", Key: "cmd-1", Operation: "commands.execute", Fingerprint: "fp-1", IdempotencyTTL: time.Hour}
	audit := CommandAuditContext{UserID: "user-1", Username: "tester", CommandID: "example.note.create", RequestID: "req-1", TraceID: "trace-1", ClientKind: "desktop", ClientName: "nelvi-desktop/1", Retention: 100, SensitiveFields: map[string][]string{"example.note": {"secret"}}}

	raw, replayed, err := s.RunCommandTransaction(context.Background(), meta, audit, func(tx CommandTx) (any, error) {
		record, err := tx.CreateEntity("example.note", map[string]any{"title": "Atomic", "secret": "do-not-audit"})
		if err != nil {
			return nil, err
		}
		if err := tx.Emit("example.note.created", record); err != nil {
			return nil, err
		}
		return record, nil
	})
	if err != nil || replayed {
		t.Fatalf("transaction failed: replayed=%v err=%v", replayed, err)
	}
	var result EntityRecord
	if err := json.Unmarshal(raw, &result); err != nil || result.ID == "" {
		t.Fatalf("invalid result: %#v err=%v", result, err)
	}
	if got := len(mustS1fListEntities(t, s, "example.note")); got != 1 {
		t.Fatalf("entity not committed: %d", got)
	}
	pending := mustS1fPendingOutbox(t, s, 10)
	if len(pending) != 3 || pending[0].Topic != "nelvi.entity.created" || pending[1].Topic != "example.note.created" {
		t.Fatalf("outbox not committed atomically: %#v", pending)
	}
	outbox, idem := mustS1fReliabilityCounts(t, s)
	if outbox != 3 || idem != 1 {
		t.Fatalf("reliability records mismatch: outbox=%d idem=%d", outbox, idem)
	}
	audits := mustS1fListCommandAudit(t, s, 10)
	if len(audits) != 1 {
		t.Fatalf("audit not committed: %#v", audits)
	}
	entry := audits[0]
	if entry.CommandID != audit.CommandID || entry.UserID != audit.UserID || entry.ResultSHA256 == "" || len(entry.Mutations) != 1 || len(entry.Events) != 2 {
		t.Fatalf("audit mismatch: %#v", entry)
	}
	if entry.Mutations[0].Before != nil || entry.Mutations[0].After == nil || entry.Mutations[0].After.ID != result.ID || entry.Mutations[0].After.Data["secret"] != "[REDACTED]" {
		t.Fatalf("audit before/after mismatch: %#v", entry.Mutations[0])
	}

	secondRaw, replayed, err := s.RunCommandTransaction(context.Background(), meta, audit, func(tx CommandTx) (any, error) {
		t.Fatal("idempotent replay must not execute transaction callback")
		return nil, nil
	})
	if err != nil || !replayed || string(secondRaw) != string(raw) {
		t.Fatalf("replay mismatch: replayed=%v err=%v first=%s second=%s", replayed, err, raw, secondRaw)
	}
	if len(mustS1fListEntities(t, s, "example.note")) != 1 || len(mustS1fPendingOutbox(t, s, 10)) != 3 || mustS1fCommandAuditCount(t, s) != 1 {
		t.Fatal("replay duplicated committed side effects")
	}
}

func TestCommandTransactionRollsBackEverythingOnBoundaryFailure(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	meta := MutationMeta{Scope: "user-1", Key: "cmd-rollback", Operation: "commands.execute", Fingerprint: "fp-rollback", IdempotencyTTL: time.Hour}
	boundaryErr := errors.New("event schema rejected")
	_, _, err = s.RunCommandTransaction(context.Background(), meta, CommandAuditContext{UserID: "user-1", CommandID: "example.note.create"}, func(tx CommandTx) (any, error) {
		record, err := tx.CreateEntity("example.note", map[string]any{"title": "Must rollback"})
		if err != nil {
			return nil, err
		}
		if err := tx.Emit("example.note.created", record); err != nil {
			return nil, err
		}
		return nil, boundaryErr
	})
	if !errors.Is(err, boundaryErr) {
		t.Fatalf("expected boundary error, got %v", err)
	}
	if len(mustS1fListEntities(t, s, "example.note")) != 0 {
		t.Fatal("entity survived rollback")
	}
	outbox, idem := mustS1fReliabilityCounts(t, s)
	if outbox != 0 || idem != 0 || mustS1fCommandAuditCount(t, s) != 0 {
		t.Fatalf("side effects survived rollback: outbox=%d idem=%d audit=%d", outbox, idem, mustS1fCommandAuditCount(t, s))
	}
}

func TestCommandTransactionUpdateAuditContainsBeforeAndAfter(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	created, err := s.CreateEntity(context.Background(), "example.note", map[string]any{"title": "Before"})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = s.RunCommandTransaction(context.Background(), MutationMeta{}, CommandAuditContext{UserID: "user-1", CommandID: "example.note.update"}, func(tx CommandTx) (any, error) {
		return tx.UpdateEntity("example.note", created.ID, map[string]any{"title": "After"}, 1)
	})
	if err != nil {
		t.Fatal(err)
	}
	audits := mustS1fListCommandAudit(t, s, 1)
	if len(audits) != 1 || len(audits[0].Mutations) != 1 {
		t.Fatalf("missing audit mutation: %#v", audits)
	}
	m := audits[0].Mutations[0]
	if m.Before == nil || m.After == nil || m.Before.Data["title"] != "Before" || m.After.Data["title"] != "After" || m.After.Revision != 2 {
		t.Fatalf("before/after audit incorrect: %#v", m)
	}
}

func TestS1fCommandCancellationBeforeCommit(t *testing.T) {
	backend := &coordinatedMemoryBackend{}
	s, _, err := OpenWithBackend(backend, "", "admin", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	revision := backend.rev
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, _, err = s.RunCommandTransaction(ctx, MutationMeta{}, CommandAuditContext{CommandID: "cancelled", OrganizationID: DefaultOrganizationID}, func(tx CommandTx) (any, error) {
		record, e := tx.CreateEntity("example.cancelled", map[string]any{"name": "not committed"})
		cancel()
		return record, e
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancel, got %v", err)
	}
	if backend.rev != revision {
		t.Fatal("cancelled command persisted")
	}
	if len(mustS1fListEntities(t, s, "example.cancelled")) != 0 || len(mustS1fPendingOutbox(t, s, 10)) != 0 || mustS1fCommandAuditCount(t, s) != 0 {
		t.Fatal("cancelled command left state or events")
	}
}
