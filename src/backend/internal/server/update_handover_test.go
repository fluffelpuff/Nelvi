package server

import (
	"errors"
	"nelvi/internal/config"
	"os"
	"testing"
)

func TestCoreUpdateHandover(t *testing.T) {
	s, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), EventReplayCapacity: 32}, testStore(t))
	if err != nil {
		t.Fatal(err)
	}
	s.updateTick()
	if _, err = s.readPendingUpdate(); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	p := pendingCoreUpdate{ID: "12345678-1234-4234-8234-123456789abc", TargetRelease: "different-release"}
	if err = s.writePendingUpdate(p); err != nil {
		t.Fatal(err)
	}
	s.updateTick()
	got, err := s.readPendingUpdate()
	if err != nil || got.Finalization != nil || got.Completed {
		t.Fatal(got, err)
	}
	p.TargetRelease = runningReleaseArtifact()
	if err = s.writePendingUpdate(p); err != nil {
		t.Fatal(err)
	}
	s.updateTick()
	got, err = s.readPendingUpdate()
	if err != nil || got.Finalization == nil || !got.Completed {
		t.Fatal(got, err)
	}
	s.updateTick()
	again, err := s.readPendingUpdate()
	if err != nil || !again.Completed || again.ID != p.ID {
		t.Fatal(again, err)
	}
}
