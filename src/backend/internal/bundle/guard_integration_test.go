package bundle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"nelvi/internal/lockservice"
	"nelvi/internal/statebackend"
)

func failBundleGuard(t *testing.T, at int) lockservice.Guard {
	t.Helper()
	calls := 0
	guard := lockservice.NewGuard(context.Background(), func() {}, time.Hour, func(context.Context) error {
		calls++
		if calls >= at {
			return errors.New("simulated bundle authority loss")
		}
		return nil
	})
	t.Cleanup(guard.Release)
	return guard
}

func TestS101InstallerRejectsLostGuardAtCommit(t *testing.T) {
	for _, op := range []string{"install", "enable", "disable", "rollback", "uninstall"} {
		t.Run(op, func(t *testing.T) {
			ctx := context.Background()
			m, err := NewManager(t.TempDir(), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			first := uploadBundle(t, m, makeTestBundle(t, "1.0.0"))
			if _, err := m.Install(ctx, first.StageID, "notes-prod"); err != nil {
				t.Fatal(err)
			}
			second := uploadBundle(t, m, makeTestBundle(t, "1.1.0"))
			if _, err := m.Install(ctx, second.StageID, "notes-prod"); err != nil {
				t.Fatal(err)
			}
			if op == "enable" {
				if _, err := m.SetEnabled(ctx, "notes-prod", false); err != nil {
					t.Fatal(err)
				}
			}
			before, err := m.List()
			if err != nil {
				t.Fatal(err)
			}
			beforeRaw, err := os.ReadFile(m.statePath)
			if err != nil {
				t.Fatal(err)
			}
			var stage Review
			switch op {
			case "install":
				stage = uploadBundle(t, m, makeTestBundle(t, "1.2.0"))
				// entry, directory preparation, stage move, state commit
				_, err = m.Install(failBundleGuard(t, 4).Context(), stage.StageID, "notes-prod")
			case "enable", "disable":
				_, err = m.SetEnabled(failBundleGuard(t, 2).Context(), "notes-prod", op == "enable")
			case "rollback":
				_, err = m.Rollback(failBundleGuard(t, 2).Context(), "notes-prod")
			case "uninstall":
				_, err = m.Uninstall(failBundleGuard(t, 2).Context(), "notes-prod", true)
			}
			if !errors.Is(err, statebackend.ErrUnavailable) {
				t.Fatalf("expected guard failure, got %v", err)
			}
			after, err := m.List()
			if err != nil {
				t.Fatal(err)
			}
			afterRaw, err := os.ReadFile(m.statePath)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, after) || string(beforeRaw) != string(afterRaw) {
				t.Fatalf("state changed after authority loss: %+v -> %+v", before, after)
			}
			for _, version := range []string{"1.0.0", "1.1.0"} {
				if _, err := os.Stat(filepath.Join(m.root, "notes-prod", "versions", version, manifestName)); err != nil {
					t.Fatal(err)
				}
			}
			if op == "install" {
				if _, err := m.CandidateManifests("notes-prod", stage.StageID); err != nil {
					t.Fatalf("stage not restored: %v", err)
				}
				if _, err := m.Install(ctx, stage.StageID, "notes-prod"); err != nil {
					t.Fatalf("retry failed: %v", err)
				}
			}
		})
	}
}

func TestS101UninstallPreservesFilesWhenGuardLostAfterCommit(t *testing.T) {
	m, err := NewManager(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stage := uploadBundle(t, m, makeTestBundle(t, "1.0.0"))
	if _, err := m.Install(context.Background(), stage.StageID, "notes-prod"); err != nil {
		t.Fatal(err)
	}
	inst, err := m.Uninstall(failBundleGuard(t, 3).Context(), "notes-prod", true)
	if inst.ID != "notes-prod" || !errors.Is(err, statebackend.ErrUnavailable) {
		t.Fatalf("expected committed uninstall with guard failure, got %+v %v", inst, err)
	}
	list, err := m.List()
	if err != nil || len(list) != 0 {
		t.Fatalf("expected committed state: %+v %v", list, err)
	}
	if _, err := os.Stat(filepath.Join(m.root, "notes-prod", "versions", "1.0.0", manifestName)); err != nil {
		t.Fatalf("files lost after guard loss: %v", err)
	}
}
