package update

import (
	"nelvi.host/internal/instances"
	"testing"
)

func TestExistingLockCannotPlanNewUpdate(t *testing.T) {
	r := instances.Registry{Home: t.TempDir()}
	_, err := Assess(r, "legacy-nelvi-force-4")
	if err == nil {
		t.Fatal("missing instance accepted")
	}
}

func TestObsoleteRecoveryPhaseCannotBeRecorded(t *testing.T) {
	store, j := createJournalFixture(t)
	if err := store.Create(j); err != nil {
		t.Fatal(err)
	}
	before, err := store.Read()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordEvidence(j.OperationID, j.EngineID, Phase("recovery-required"), []byte("old recovery")); err == nil {
		t.Fatal("obsolete recovery phase accepted")
	}
	after, err := store.Read()
	if err != nil || after.Checksum != before.Checksum || after.Phase != Planned {
		t.Fatalf("journal changed after rejection: %+v %v", after, err)
	}
}
