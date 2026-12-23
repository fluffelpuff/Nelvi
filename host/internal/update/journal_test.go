package update

import (
	"encoding/json"
	"nelvi.host/internal/instances"
	"os"
	"path/filepath"
	"testing"
)

const testOperation = "00000000-0000-4000-8000-000000000001"

func createJournalFixture(t *testing.T) (JournalStore, DurableJournal) {
	t.Helper()
	home := t.TempDir()
	id := "sample"
	dir := filepath.Join(home, "instances", id, "config")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{"schema": "nelvi.host-instance/v1", "id": id, "engine": "dind", "status": "running", "activeRelease": "26.11.0.26112011"})
	if err := os.WriteFile(filepath.Join(dir, "instance.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	s := JournalStore{Registry: instances.Registry{Home: home}, InstanceID: id}
	j := DurableJournal{InstanceID: id, OperationID: testOperation, EngineID: "daemon-a", Project: "nelvi-sample",
		SourceRelease: "26.11.0.26112011", TargetRelease: "26.11.0.26112021", Phase: Planned,
		DockerContainerIDs: map[string]string{"core": "abc123"}, VolumeIDs: map[string]string{"postgres": "volume-123"}}
	return s, j
}
func TestDurableUpdateJournalIdentityAndCrashRecovery(t *testing.T) {
	store, j := createJournalFixture(t)
	if err := store.Create(j); err != nil {
		t.Fatal(err)
	}
	if err := store.Create(j); err == nil {
		t.Fatal("parallel create replaced lock")
	}

	got, err := store.Read()
	if err != nil {
		t.Fatal(err)
	}
	if got.OperationID != testOperation || got.EngineID != "daemon-a" {
		t.Fatal("lost identity", got)
	}
	if _, err := store.RecordEvidence("wrong", "daemon-a", BuiltVerified, []byte("verified")); err == nil {
		t.Fatal("foreign operation accepted")
	}
	if _, err := store.RecordEvidence(testOperation, "changed-engine", BuiltVerified, []byte("verified")); err == nil {
		t.Fatal("wrong daemon accepted")
	}
	if _, err := store.RecordEvidence(testOperation, "daemon-a", BuiltVerified, nil); err == nil {
		t.Fatal("empty proof accepted")
	}
	if _, err := store.RecordEvidence(testOperation, "daemon-a", AppStopped, []byte("forged-transition")); err == nil {
		t.Fatal("unverified build skipped")
	}
	got, err = store.RecordEvidence(testOperation, "daemon-a", BuiltVerified, []byte("release digest verification"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Phase != BuiltVerified || got.LastVerifiedStep != BuiltVerified {
		t.Fatal("incorrect durable phase", got)
	}
	reread, err := store.Read()
	if err != nil || reread.Phase != BuiltVerified {
		t.Fatal("crash recovery unavailable", err)
	}
	journalFile := filepath.Join(store.Registry.Home, "instances", "sample", "maintenance", "host-upgrade.lock", "journal.json")
	raw, err := os.ReadFile(journalFile)
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, []byte(" ")...)
	if err := os.WriteFile(journalFile, raw, 0600); err != nil {
		t.Fatal(err)
	}
	// Whitespace alone is not a content modification; change a hashed field.
	raw = []byte(string(raw))
	raw = []byte(stringReplaceOnce(string(raw), "daemon-a", "daemon-b"))
	if err := os.WriteFile(journalFile, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Read(); err == nil {
		t.Fatal("tampering accepted")
	}
}
func stringReplaceOnce(s, old, new string) string {
	for i := 0; i+len(old) <= len(s); i++ {
		if s[i:i+len(old)] == old {
			return s[:i] + new + s[i+len(old):]
		}
	}
	return s
}
func TestLegacyRecoveryLockNeverReplaced(t *testing.T) {
	store, j := createJournalFixture(t)
	dir := filepath.Join(store.Registry.Home, "instances", "sample", "maintenance", "host-upgrade.lock")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "journal.json"), []byte(`{"schema":"nelvi.host-upgrade-journal/v1"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.Create(j); err == nil {
		t.Fatal("legacy journal replaced")
	}
	if _, err := store.Read(); err == nil {
		t.Fatal("legacy journal accepted as Go v2")
	}
}
