package narstore

import (
	"context"
	"errors"
	"testing"

	"nelvi/internal/nar"
)

func encodedManualApp(t *testing.T, id, version string) []byte {
	t.Helper()
	doc := testApp(id)
	doc.Version = version
	raw, err := nar.Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestInstallManualWithFinalizeDoesNotCommitFailedGrant(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	raw := encodedManualApp(t, "com.example.tx-new", "1.0.0")
	sawInstalled := false
	_, err = s.InstallManualWithFinalize(context.Background(), "new.napp", raw, false, func(inst Installation) error {
		sawInstalled = inst.ID == "com.example.tx-new"
		return errors.New("organization persistence unavailable")
	})
	if err == nil || !sawInstalled {
		t.Fatalf("expected failed finalize callback; err=%v called=%t", err, sawInstalled)
	}
	if _, ok, err := s.Get("com.example.tx-new"); err != nil || ok {
		t.Fatalf("failed install committed: ok=%t err=%v", ok, err)
	}
	if _, err = s.InstallArtifact("new.napp", raw); err != nil {
		t.Fatalf("retry should work: %v", err)
	}
}

func TestFailedUpgradeRestoresCurrentPackageAndPriorRollback(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := "com.example.tx-upgrade"
	v1, v2, v3 := encodedManualApp(t, id, "1.0.0"), encodedManualApp(t, id, "2.0.0"), encodedManualApp(t, id, "3.0.0")
	if _, err := s.InstallArtifact("test.napp", v1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InstallArtifact("test.napp", v2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InstallManualWithFinalize(context.Background(), "test.napp", v3, false, func(Installation) error { return errors.New("no grant") }); err == nil {
		t.Fatal("expected failed grant")
	}
	current, ok, err := s.Get(id)
	if err != nil || !ok || current.Version != "2.0.0" || current.RollbackVersion != "1.0.0" {
		t.Fatalf("failed upgrade corrupted recovery state: %#v %v", current, err)
	}
	reverted, err := s.Rollback(id)
	if err != nil || reverted.Version != "1.0.0" {
		t.Fatalf("original rollback lost: %#v %v", reverted, err)
	}
}

func TestUninstallWithFinalizeRestoresFailedCleanup(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	raw := encodedManualApp(t, "com.example.tx-remove", "1.0.0")
	if _, err := s.InstallArtifact("test.napp", raw); err != nil {
		t.Fatal(err)
	}
	_, err = s.UninstallWithFinalize(context.Background(), "com.example.tx-remove", true, func(Installation) error { return errors.New("cannot revoke grants") })
	if err == nil {
		t.Fatal("expected cleanup error")
	}
	if _, ok, err := s.Get("com.example.tx-remove"); err != nil || !ok {
		t.Fatalf("uninstall was committed without cleanup: %v", err)
	}
	sawRemoved := false
	if _, err := s.UninstallWithFinalize(context.Background(), "com.example.tx-remove", true, func(inst Installation) error { sawRemoved = inst.ID == "com.example.tx-remove"; return nil }); err != nil || !sawRemoved {
		t.Fatalf("successful callback: err=%v called=%t", err, sawRemoved)
	}
	if _, ok, err := s.Get("com.example.tx-remove"); err != nil || ok {
		t.Fatalf("uninstall did not commit: %v", err)
	}
}
