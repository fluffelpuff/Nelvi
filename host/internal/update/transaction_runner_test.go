package update

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type fakeStepDriver struct {
	done          bool
	performs      int
	fail          bool
	proof         []byte
	inspectionErr error
}

func (d *fakeStepDriver) Inspect(_ context.Context, _ DurableJournal, _ Phase) ([]byte, bool, error) {
	if d.inspectionErr != nil {
		return nil, false, d.inspectionErr
	}
	if d.done {
		return d.proof, true, nil
	}
	return nil, false, nil
}
func (d *fakeStepDriver) Perform(_ context.Context, _ DurableJournal, _ Phase) error {
	d.performs++
	d.done = true
	if d.fail {
		return errors.New("lost response after commit")
	}
	return nil
}
func TestPreparedIntentDoesNotRepeatTimedOutMutation(t *testing.T) {
	store, j := createJournalFixture(t)
	if err := store.Create(j); err != nil {
		t.Fatal(err)
	}
	d := &fakeStepDriver{proof: []byte("release and checksum matched"), fail: true}
	if _, err := AdvanceOne(context.Background(), store, testOperation, "daemon-a", BuiltVerified, d); err == nil || !strings.Contains(err.Error(), "RECOVERY_REQUIRED") {
		t.Fatal(err)
	}
	pending, err := store.Read()
	if err != nil || pending.Phase != Planned || pending.PendingStep != BuiltVerified {
		t.Fatal(pending, err)
	}
	d.fail = false
	after, err := AdvanceOne(context.Background(), store, testOperation, "daemon-a", BuiltVerified, d)
	if err != nil || after.Phase != BuiltVerified || after.PendingStep != "" || d.performs != 1 {
		t.Fatal(after, err, d.performs)
	}
}
func TestUnverifiedPendingIntentNeverReplays(t *testing.T) {
	store, j := createJournalFixture(t)
	if err := store.Create(j); err != nil {
		t.Fatal(err)
	}
	d := &fakeStepDriver{proof: []byte("proof")}
	if _, err := store.PrepareStep(testOperation, "daemon-a", BuiltVerified); err != nil {
		t.Fatal(err)
	}
	if _, err := AdvanceOne(context.Background(), store, testOperation, "daemon-a", BuiltVerified, d); err == nil {
		t.Fatal("replayed unverified action")
	}
	if d.performs != 0 {
		t.Fatal("mutation executed after crash")
	}
	// Wrong step cannot steal a pending transaction.
	if _, err := AdvanceOne(context.Background(), store, testOperation, "daemon-a", AppStopped, d); err == nil {
		t.Fatal("skipped pending build")
	}
}
func TestRejectWrongDaemonWithoutEffect(t *testing.T) {
	store, j := createJournalFixture(t)
	if err := store.Create(j); err != nil {
		t.Fatal(err)
	}
	d := &fakeStepDriver{proof: []byte("proof")}
	if _, err := AdvanceOne(context.Background(), store, testOperation, "foreign", BuiltVerified, d); err == nil {
		t.Fatal("foreign engine accepted")
	}
	if d.performs != 0 {
		t.Fatal("foreign operation was performed")
	}
}

// Exercise the real intent writer, not just RecordEvidence: optional phases
// must agree across planning, durable intent and recovery.
func TestOptionalPhasesPersistAndResumeIntent(t *testing.T) {
	for _, tc := range []struct {
		name string
		dind bool
	}{{"regular", false}, {"migration", true}} {
		t.Run(tc.name, func(t *testing.T) {
			store, j := createJournalFixture(t)
			j.ControllerImageID = "sha256:" + strings.Repeat("a", 64)
			j.ControllerSource = t.TempDir()
			if tc.dind {
				j.DinDImageID = "sha256:" + strings.Repeat("b", 64)
				j.DinDOriginalID = strings.Repeat("c", 64)
			}
			if err := store.Create(j); err != nil {
				t.Fatal(err)
			}
			if _, err := store.RecordEvidence(j.OperationID, j.EngineID, BuiltVerified, []byte("built")); err != nil {
				t.Fatal(err)
			}
			for _, step := range []Phase{AppStopped} {
				if _, err := store.RecordEvidence(j.OperationID, j.EngineID, step, []byte("fixture proof")); err != nil {
					t.Fatal(err)
				}
			}
			steps := []Phase{FilesActivated}
			forbidden := DinDOuterActivated
			if tc.dind {
				steps = []Phase{DinDOuterActivated, FilesActivated}
				forbidden = FilesActivated
			}
			if _, err := store.PrepareStep(j.OperationID, j.EngineID, forbidden); err == nil {
				t.Fatalf("unauthorized transition to %s", forbidden)
			}
			before, err := store.Read()
			if err != nil || before.Phase != AppStopped || before.PendingStep != "" {
				t.Fatal(before, err)
			}
			steps = append(steps, ControllerActivated)
			steps = append(steps, CoreStarting, FrontendStarting, HandoverReady, CoreCompleted, Committed)
			for _, step := range steps {
				d := &fakeStepDriver{proof: []byte("independently observed"), fail: true}
				if _, err := AdvanceOne(context.Background(), store, j.OperationID, j.EngineID, step, d); err == nil || !strings.Contains(err.Error(), "RECOVERY_REQUIRED") {
					t.Fatalf("%s: expected persisted intent after simulated lost response, got %v", step, err)
				}
				pending, err := store.Read()
				if err != nil || pending.PendingStep != step || d.performs != 1 {
					t.Fatalf("%s: pending=%+v performs=%d err=%v", step, pending, d.performs, err)
				}
				if step == CoreStarting && !pending.CoreActivationStarted {
					t.Fatal("irreversible boundary missing")
				}
				after, err := AdvanceOne(context.Background(), store, j.OperationID, j.EngineID, step, d)
				if err != nil || after.Phase != step || after.PendingStep != "" || d.performs != 1 {
					t.Fatalf("%s: recovery=%+v performs=%d err=%v", step, after, d.performs, err)
				}
			}
		})
	}
}
