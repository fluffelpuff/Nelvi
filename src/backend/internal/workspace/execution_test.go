package workspace

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestExecutionRegistryPersistentAndFenced(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	s, err := OpenLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	session, err := s.Create(ctx, CreateInput{UserID: "user", OrganizationID: "org"})
	if err != nil {
		t.Fatal(err)
	}
	leased, err := s.AcquireLease(ctx, AcquireLeaseInput{SessionID: session.ID, UserID: "user", ClientInstanceID: "client", ConnectionID: "connection", TTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	in := ExecutionInput{SessionID: session.ID, ClientInstanceID: "client", ConnectionID: "connection", Generation: leased.Lease.Generation, Sequence: 1, Apps: []ExecutionApp{{ID: "instance", AppID: "example.app", Lifecycle: "active", Contexts: []ExecutionContext{{ID: "document", State: "dirty"}}}}}
	if err = s.UpdateExecution(ctx, in); err != nil {
		t.Fatal(err)
	}
	if err = s.UpdateExecution(ctx, in); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale snapshot accepted: %v", err)
	}
	in.Sequence = 2
	in.ConnectionID = "foreign"
	if err = s.UpdateExecution(ctx, in); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("foreign connection accepted: %v", err)
	}
	reopened, err := OpenLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := reopened.ListExecutionSessions(ctx)
	if err != nil || len(rows) != 1 || rows[0].Execution == nil || rows[0].Execution.Apps[0].Contexts[0].State != "dirty" {
		t.Fatalf("persisted registry missing: %+v %v", rows, err)
	}
	if rows[0].Revision != 0 {
		t.Fatal("live execution mutated recovery revision")
	}
	if err = reopened.UpdateExecution(ctx, ExecutionInput{SessionID: session.ID, ClientInstanceID: "client", ConnectionID: "connection", Generation: leased.Lease.Generation, Sequence: 2}); err != nil {
		t.Fatal(err)
	}
	row, err := reopened.GetSession(ctx, session.ID)
	if err != nil || len(row.Execution.Apps) != 0 {
		t.Fatalf("close not recorded: %+v %v", row, err)
	}
}

func TestExecutionRegistryRetryReconcilesUncertainCommit(t *testing.T) {
	ctx := context.Background()
	s, err := OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	session, err := s.Create(ctx, CreateInput{UserID: "user", OrganizationID: "org"})
	if err != nil {
		t.Fatal(err)
	}
	leased, err := s.AcquireLease(ctx, AcquireLeaseInput{SessionID: session.ID, UserID: "user", ClientInstanceID: "client", ConnectionID: "connection", TTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	in := ExecutionInput{SessionID: session.ID, ClientInstanceID: "client", ConnectionID: "connection", Generation: leased.Lease.Generation, Sequence: 1, Apps: []ExecutionApp{{ID: "same-instance", AppID: "example.app", Lifecycle: "starting"}}}
	if err = s.UpdateExecution(ctx, in); err != nil {
		t.Fatal(err)
	} // response lost
	retry := in
	retry.Sequence = 2
	if err = s.UpdateExecution(ctx, retry); err != nil {
		t.Fatal(err)
	}
	if err = s.UpdateExecution(ctx, in); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("late report accepted: %v", err)
	}
	row, err := s.GetSession(ctx, session.ID)
	if err != nil || row.Execution == nil || row.Execution.Sequence != 2 || len(row.Execution.Apps) != 1 || row.Execution.Apps[0].ID != "same-instance" {
		t.Fatalf("retry duplicated or lost instance: %+v %v", row, err)
	}
}
