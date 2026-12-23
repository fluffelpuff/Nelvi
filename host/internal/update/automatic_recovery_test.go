package update

import (
	"context"
	"strings"
	"testing"

	"nelvi.host/internal/engine"
)

func TestBatchFindsOriginalJournalBeforeAnyBuild(t *testing.T) {
	store, j := createJournalFixture(t)
	if err := store.Create(j); err != nil {
		t.Fatal(err)
	}
	got, err := store.Read()
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{j.TargetRelease, "26.11.0.26112813"} {
		pending, e := pendingBatchRecoveries(store.Registry, []string{j.InstanceID}, target)
		if e != nil || len(pending) != 1 || pending[0].Checksum != got.Checksum {
			t.Fatal(pending, e)
		}
	}
	if _, e := pendingBatchRecoveries(store.Registry, []string{j.InstanceID}, j.SourceRelease); e == nil {
		t.Fatal("downgrade permitted")
	}
	if _, e := pendingBatchRecoveries(store.Registry, []string{j.InstanceID, j.InstanceID}, j.TargetRelease); e == nil {
		t.Fatal("duplicate permitted")
	}
	if _, e := BatchApply(context.Background(), store.Registry, engine.Client{}, []string{j.InstanceID}, j.SourceRelease, t.TempDir(), "nelvi", nil); e == nil || !strings.Contains(e.Error(), "UPDATE_RECOVERY_TARGET_NEWER_THAN_REQUEST") {
		t.Fatal(e)
	}
	// No launch record/daemon: recovery must block before invoking a new build.
	if _, e := BatchApply(context.Background(), store.Registry, engine.Client{}, []string{j.InstanceID}, "26.11.0.26112813", t.TempDir(), "nelvi", nil); e == nil || !strings.Contains(e.Error(), "UPDATE_RECOVERY_ENGINE") {
		t.Fatal(e)
	}
	after, e := store.Read()
	if e != nil || after.Checksum != got.Checksum {
		t.Fatal("original journal changed", e)
	}
}

func TestRecoveryCanonicalReleaseAfterSourceDeleted(t *testing.T) {
	store, j := permanentJournalFixture(t)
	if err := store.Create(j); err != nil {
		t.Fatal(err)
	}
	j, err := store.Read()
	if err != nil {
		t.Fatal(err)
	}
	root, err := recoveryDeploymentRoot(store.Registry.Home, j)
	if err != nil || root != j.deploymentRoot(store.Registry.Home) {
		t.Fatal(root, err)
	}
}

func TestLiveRecoveryRejectsHistoricalJournalWithoutPermanentPins(t *testing.T) {
	store, j := createJournalFixture(t)
	j.ControllerSource = t.TempDir()
	if err := store.Create(j); err != nil {
		t.Fatal(err)
	}
	before, err := store.Read()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = recoveryDeploymentRoot(store.Registry.Home, before); err == nil || !strings.Contains(err.Error(), "UPDATE_PINNED_RELEASE_MANIFEST_REQUIRED") {
		t.Fatal("historical source accepted", err)
	}
	live := LiveUpdate{Registry: store.Registry}
	if _, err = live.Resume(context.Background(), j.InstanceID, j.OperationID, j.EngineID, true); err == nil || !strings.Contains(err.Error(), "UPDATE_PINNED_RELEASE_MANIFEST_REQUIRED") {
		t.Fatal("historical journal resumed", err)
	}
	after, err := store.Read()
	if err != nil || after.Checksum != before.Checksum {
		t.Fatal("historical journal modified", err)
	}
}

func TestPendingDinDRecoveryRejectsHistoricalJournalWithoutPermanentPins(t *testing.T) {
	store, j := createJournalFixture(t)
	j.ControllerSource = t.TempDir()
	j.DinDImageID = "sha256:" + strings.Repeat("a", 64)
	j.DinDOriginalID = strings.Repeat("b", 64)
	if err := store.Create(j); err != nil {
		t.Fatal(err)
	}
	for _, phase := range []Phase{BuiltVerified, AppStopped} {
		if _, err := store.RecordEvidence(j.OperationID, j.EngineID, phase, []byte("verified")); err != nil {
			t.Fatal(err)
		}
	}
	before, err := store.PrepareStep(j.OperationID, j.EngineID, DinDOuterActivated)
	if err != nil {
		t.Fatal(err)
	}
	if err = RecoverPendingDinDOuter(context.Background(), store.Registry, engine.Client{}, j.InstanceID, j.OperationID, j.EngineID); err == nil || !strings.Contains(err.Error(), "UPDATE_PINNED_RELEASE_MANIFEST_REQUIRED") {
		t.Fatal("historical DinD recovery resumed", err)
	}
	after, err := store.Read()
	if err != nil || after.Checksum != before.Checksum {
		t.Fatal("historical journal modified", err)
	}
}

func TestLiveRecoveryRejectsImageBackedControllerWithPermanentPins(t *testing.T) {
	store, j := permanentJournalFixture(t, true)
	j.ControllerImageID = "sha256:" + strings.Repeat("a", 64)
	if err := store.Create(j); err != nil {
		t.Fatal(err)
	}
	before, err := store.Read()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = recoveryDeploymentRoot(store.Registry.Home, before); err == nil || !strings.Contains(err.Error(), "UPDATE_CONTROLLER_ARTIFACT_REQUIRED") {
		t.Fatal("obsolete controller recovery accepted", err)
	}
	live := LiveUpdate{Registry: store.Registry}
	if _, err = live.Resume(context.Background(), j.InstanceID, j.OperationID, j.EngineID, true); err == nil || !strings.Contains(err.Error(), "UPDATE_CONTROLLER_ARTIFACT_REQUIRED") {
		t.Fatal("obsolete controller update resumed", err)
	}
	after, err := store.Read()
	if err != nil || after.Checksum != before.Checksum {
		t.Fatal("historical journal modified", err)
	}
}

func TestLiveRecoveryRejectsObsoleteServiceLauncherMigration(t *testing.T) {
	for _, scenario := range []string{"generation", "image", "mount"} {
		t.Run(scenario, func(t *testing.T) {
			store, j := permanentJournalFixture(t)
			want := "UPDATE_OBSOLETE_LAUNCHER_MIGRATION_UNSUPPORTED"
			name := "nelvi-metrics-agent"
			switch scenario {
			case "generation":
				j.RuntimeLauncher = ""
				j.CoreRuntimeImageID = ""
				j.ServiceRuntimeImageID = ""
				j.FrontendRuntimeImageID = ""
				j.FrontendOriginalTag = ""
				j.FileServiceConfigSHA256 = ""
				want = "UPDATE_CURRENT_RUNTIME_LAUNCHER_REQUIRED"
			case "image":
				j.ServiceRuntimeMigrations = map[string]serviceRuntimeMigration{name: {OriginalImageID: "sha256:" + strings.Repeat("f", 64)}}
			case "mount":
				j.ServiceRuntimeMigrations = map[string]serviceRuntimeMigration{name: {OriginalImageID: j.ServiceRuntimeImageID}}
				for key := range runtimeMounts(j, name) {
					delete(j.VolumeIDs, key)
				}
			}
			if err := store.Create(j); err != nil {
				t.Fatal(err)
			}
			before, err := store.Read()
			if err != nil {
				t.Fatal(err)
			}
			live := LiveUpdate{Registry: store.Registry}
			if _, err = live.Resume(context.Background(), j.InstanceID, j.OperationID, j.EngineID, true); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatal("obsolete launcher resumed", err)
			}
			after, err := store.Read()
			if err != nil || after.Checksum != before.Checksum {
				t.Fatal("historical journal modified", err)
			}
		})
	}
}

func TestRecoveryAcceptsCurrentServiceReplacement(t *testing.T) {
	store, j := permanentJournalFixture(t)
	j.ServiceRuntimeMigrations = map[string]serviceRuntimeMigration{"nelvi-file-service": {OriginalImageID: j.ServiceRuntimeImageID}}
	if err := store.Create(j); err != nil {
		t.Fatal(err)
	}
	j, err := store.Read()
	if err != nil {
		t.Fatal(err)
	}
	if root, err := recoveryDeploymentRoot(store.Registry.Home, j); err != nil || root != j.deploymentRoot(store.Registry.Home) {
		t.Fatal(root, err)
	}
}
