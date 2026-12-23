package narstore

import (
	"context"
	"errors"
	"testing"
)

func TestManualInstallCurrentRevisionPrecondition(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := "com.example.precondition"
	v1 := encodedManualApp(t, id, "1.0.0")
	v2 := encodedManualApp(t, id, "2.0.0")
	empty := ""
	first, err := s.InstallManualWithPrecondition(context.Background(), "test.napp", v1, false, &empty, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.InstallManualWithPrecondition(context.Background(), "test.napp", v2, false, &empty, nil); !errors.Is(err, ErrInstallationChanged) {
		t.Fatalf("new-package precondition overwrote an existing installation: %v", err)
	}
	previousSHA := first.SHA256
	updated, err := s.InstallManualWithPrecondition(context.Background(), "test.napp", v2, false, &previousSHA, nil)
	if err != nil || updated.Version != "2.0.0" {
		t.Fatalf("pinned update failed: %+v %v", updated, err)
	}
	withRollback, exists, err := s.Get(id)
	if err != nil || !exists || withRollback.RollbackVersion != "1.0.0" {
		t.Fatalf("pinned update did not preserve rollback: %+v %v", withRollback, err)
	}
	if _, err := s.InstallManualWithPrecondition(context.Background(), "test.napp", v1, false, &previousSHA, nil); !errors.Is(err, ErrInstallationChanged) {
		t.Fatalf("stale inspected revision overwrote update: %v", err)
	}
	current, exists, err := s.Get(id)
	if err != nil || !exists || current.Version != "2.0.0" || current.RollbackVersion != "1.0.0" {
		t.Fatalf("stale update changed state: %+v %v", current, err)
	}
	// A failed precondition must never run the organization grant callback.
	called := false
	if _, err := s.InstallManualWithPrecondition(context.Background(), "test.napp", v1, false, &previousSHA, func(Installation) error { called = true; return nil }); !errors.Is(err, ErrInstallationChanged) || called {
		t.Fatalf("failed CAS ran finalize callback: err=%v called=%t", err, called)
	}
	// An explicit pinned retry with the current revision may restore the previous version.
	currentSHA := current.SHA256
	if restored, err := s.InstallManualWithPrecondition(context.Background(), "test.napp", v1, false, &currentSHA, nil); err != nil || restored.Version != "1.0.0" {
		t.Fatalf("intentional pinned replacement failed: %+v %v", restored, err)
	}
}
