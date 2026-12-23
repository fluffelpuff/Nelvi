package narstore

import (
	"context"
	"nelvi/internal/nar"
	"os"
	"path/filepath"
	"testing"
)

func rollbackApp(t *testing.T, version string) []byte {
	t.Helper()
	document := testApp("com.example.rollback")
	document.Version = version
	raw, err := nar.Encode(document)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestManualPackageUpdateCanRollbackAfterRestart(t *testing.T) {
	root := t.TempDir()
	s, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	raw1 := rollbackApp(t, "1.0.0")
	first, err := s.InstallArtifact("rollback.napp", raw1)
	if err != nil {
		t.Fatal(err)
	}
	raw2 := rollbackApp(t, "2.0.0")
	updated, err := s.InstallArtifact("rollback.napp", raw2)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Version != "2.0.0" {
		t.Fatalf("unexpected updated version: %+v", updated)
	}
	s, err = New(root)
	if err != nil {
		t.Fatal(err)
	}
	current, exists, err := s.Get(first.ID)
	if err != nil || !exists || current.RollbackVersion != "1.0.0" {
		t.Fatalf("rollback record lost after restart: %+v %v", current, err)
	}
	// Content-addressed GC must not remove the previous release.
	if err := s.gcTest(); err != nil {
		t.Fatal(err)
	}
	previous, err := s.Rollback(first.ID)
	if err != nil || previous.Version != "1.0.0" || previous.SHA256 != first.SHA256 {
		t.Fatalf("unexpected rollback: %+v %v", previous, err)
	}
	current, _, err = s.Get(first.ID)
	if err != nil || current.RollbackVersion != "" {
		t.Fatalf("rollback should be single-use: %+v %v", current, err)
	}
	if _, err := s.Rollback(first.ID); err == nil {
		t.Fatal("second rollback must fail")
	}
}

func (s *Store) gcTest() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return err
	}
	return s.gcLocked(state)
}

func TestManualUpdatePreservesDisabledStateAndRejectsBadPackage(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.InstallArtifact("rollback.napp", rollbackApp(t, "1.0.0"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetEnabled(context.Background(), first.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InstallArtifact("rollback.napp", []byte("invalid")); err == nil {
		t.Fatal("invalid install must fail")
	}
	current, _, _ := s.Get(first.ID)
	if current.Version != "1.0.0" || current.RollbackVersion != "" {
		t.Fatalf("failed update changed state: %+v", current)
	}
	next, err := s.InstallArtifact("rollback.napp", rollbackApp(t, "2.0.0"))
	if err != nil {
		t.Fatal(err)
	}
	if next.Enabled {
		t.Fatal("disabled package unexpectedly enabled by update")
	}
	restored, err := s.Rollback(first.ID)
	if err != nil || restored.Enabled || restored.Version != "1.0.0" {
		t.Fatalf("disabled state not restored: %+v %v", restored, err)
	}
}

func TestDamagedRecoveryArtifactPreventsRollbackWithoutMutatingCurrent(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.InstallArtifact("rollback.napp", rollbackApp(t, "1.0.0"))
	if err != nil {
		t.Fatal(err)
	}
	next, err := s.InstallArtifact("rollback.napp", rollbackApp(t, "2.0.0"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(s.Root(), first.SHA256+nar.ExtensionApp)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Rollback(first.ID); err == nil {
		t.Fatal("corrupt rollback should not activate")
	}
	current, _, err := s.Get(first.ID)
	if err != nil || current.SHA256 != next.SHA256 {
		t.Fatalf("failed rollback changed live state: %+v %v", current, err)
	}
}

func TestUninstallDiscardsRollbackAndManagedDoesNotHaveIt(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.InstallArtifact("rollback.napp", rollbackApp(t, "1.0.0"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.InstallArtifact("rollback.napp", rollbackApp(t, "2.0.0")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Uninstall(first.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Rollback(first.ID); err == nil {
		t.Fatal("uninstalled app should have no history")
	}
	managed, err := s.InstallDistributionArtifact("rollback.napp", rollbackApp(t, "3.0.0"), "distribution", lockedManagedArtifactPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if managed.RollbackVersion != "" {
		t.Fatal("managed release must not have manual rollback")
	}
	if _, err := s.Rollback(managed.ID); err == nil {
		t.Fatal("managed rollback must be rejected")
	}
}

func TestRollbackPreconditionPinsBothRevisions(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.InstallArtifact("rollback.napp", rollbackApp(t, "1.0.0"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.InstallArtifact("rollback.napp", rollbackApp(t, "2.0.0"))
	if err != nil {
		t.Fatal(err)
	}
	current, preview, raw, err := s.RollbackArtifact(first.ID)
	if err != nil || current.SHA256 != second.SHA256 || preview.SHA256 != first.SHA256 || hashHex(raw) != first.SHA256 {
		t.Fatal("wrong rollback identity", err)
	}
	if _, err = s.RollbackWithPrecondition(context.Background(), first.ID, first.SHA256, first.SHA256); err != ErrInstallationChanged {
		t.Fatal("current precondition not enforced", err)
	}
	if _, err = s.RollbackWithPrecondition(context.Background(), first.ID, second.SHA256, second.SHA256); err != ErrInstallationChanged {
		t.Fatal("previous precondition not enforced", err)
	}
	restored, err := s.RollbackWithPrecondition(context.Background(), first.ID, second.SHA256, first.SHA256)
	if err != nil || restored.SHA256 != first.SHA256 {
		t.Fatal("rollback failed", err)
	}
}
