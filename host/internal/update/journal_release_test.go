package update

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nelvi.host/internal/instances"
)

func permanentJournalFixture(t *testing.T, historical ...bool) (JournalStore, DurableJournal) {
	t.Helper()
	home, source, core, frontend, dist := deploymentFixture(t)
	current := len(historical) == 0 || !historical[0]
	if current {
		compose := "services:\n  nelvi-service-controller:\n    image: " + ControllerRuntimeTag + "\n  nelvi-core:\n    image: " + coreRuntimeTagV2 + "\n"
		for _, name := range managedRuntimeServices {
			compose += "  " + name + ":\n    image: " + serviceRuntimeTagV2 + "\n"
		}
		testWrite(t, filepath.Join(source, "compose.host-runtime.yml"), []byte(compose))
		testWrite(t, filepath.Join(source, "docker/host-runtime/Dockerfile.controller"), []byte("fixture\n"))
		testWrite(t, filepath.Join(source, "docker/host-runtime/nelvi-controller-start.sh"), []byte("fixture\n"))
		binary, err := os.ReadFile(core)
		if err != nil {
			t.Fatal(err)
		}
		testWrite(t, filepath.Join(source, "nelvi-service-controller"), binary)
	}
	store := JournalStore{Registry: instances.Registry{Home: home}, InstanceID: "sample"}
	from := "26.11.0.26112011"
	testRelease(t, home, from)
	testJSON(t, filepath.Join(home, "instances", "sample", "config", "instance.json"), map[string]any{"schema": "nelvi.host-instance/v1", "id": "sample", "engine": "dind", "status": "running", "activeRelease": from})
	if _, err := StageReleaseBundle(context.Background(), home, deploymentTestVersion, core, frontend, dist, source, filepath.Join(source, "dist-compose")); err != nil {
		t.Fatal(err)
	}
	sourceSHA, err := sourceReleaseDigest(home, from)
	if err != nil {
		t.Fatal(err)
	}
	_, _, targetSHA, err := DeploymentRelease(home, deploymentTestVersion)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(source); err != nil {
		t.Fatal(err)
	}
	j := DurableJournal{InstanceID: "sample", OperationID: testOperation, EngineID: "daemon-a", Project: "nelvi-sample", SourceRelease: from, TargetRelease: deploymentTestVersion, SourceManifestSHA256: sourceSHA, ReleaseManifestSHA256: targetSHA, Phase: Planned, DockerContainerIDs: map[string]string{"core": "abc123"}, VolumeIDs: map[string]string{"postgres": "volume-123"}}
	if current {
		j.ControllerArtifact = true
		j.ControllerImageID = "sha256:" + strings.Repeat("a", 64)
		j.RuntimeLauncher = runtimeLauncherV2
		j.CoreRuntimeImageID = "sha256:" + strings.Repeat("b", 64)
		j.ServiceRuntimeImageID = "sha256:" + strings.Repeat("c", 64)
		j.FrontendRuntimeImageID = "sha256:" + strings.Repeat("d", 64)
		j.FrontendOriginalTag = instances.FrontendRuntimeV3
		j.FileServiceConfigSHA256 = strings.Repeat("e", 64)
		for i, name := range append(append([]string(nil), managedRuntimeServices...), "nelvi-core", "nelvi-frontend") {
			j.DockerContainerIDs[name] = fmt.Sprintf("%064x", i+1)
			for key, value := range runtimeMounts(j, name) {
				j.VolumeIDs[key] = value
			}
		}
	}
	return store, j
}

func TestPermanentJournalPinsBothReleasesAndRecordsEveryPhase(t *testing.T) {
	store, j := permanentJournalFixture(t)
	j.ControllerImageID = "sha256:" + strings.Repeat("a", 64)
	j.DinDImageID = "sha256:" + strings.Repeat("b", 64)
	j.DinDOriginalID = strings.Repeat("c", 64)
	if err := store.Create(j); err != nil {
		t.Fatal(err)
	}
	got, err := store.Read()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "controllerSource") || strings.Contains(string(raw), store.Registry.Home) {
		t.Fatal("absolute deployment path persisted")
	}
	if err = verifyJournalDeployment(store.Registry.Home, got); err != nil {
		t.Fatal(err)
	}
	if got.deploymentRoot(store.Registry.Home) != filepath.Join(store.Registry.Home, "shared", "releases", j.TargetRelease, "deployment") {
		t.Fatal("invalid deployment root")
	}
	for i := 0; got.Phase != Committed; i++ {
		next, ok := nextJournalPhase(got)
		if !ok || i >= len(succession) {
			t.Fatal("phase sequence ended early", got.Phase)
		}
		pending, err := store.PrepareStep(j.OperationID, j.EngineID, next)
		if err != nil {
			t.Fatal(next, err)
		}
		// Crash before effect: a generic driver may not blindly replay a
		// pending mutation. Recovery must first inspect actual state.
		d := &fakeStepDriver{proof: []byte("verified " + string(next))}
		if _, err = AdvanceOne(context.Background(), store, j.OperationID, j.EngineID, next, d); err == nil || d.performs != 0 {
			t.Fatal("unverified replay", next, err)
		}
		// Crash after effect: independent observation records completion once.
		d.done = true
		got, err = AdvanceOne(context.Background(), store, j.OperationID, j.EngineID, next, d)
		if err != nil || d.performs != 0 || got.Phase != next || got.PendingStep != "" {
			t.Fatal(next, err)
		}
		if len(got.StepReceipts) != i+1 {
			t.Fatal("lost prior receipt", next)
		}
		r := got.StepReceipts[i]
		if r.Phase != next || r.IntentAt != pending.PendingAt || r.SHA256 != hashBytes(d.proof) {
			t.Fatal("invalid receipt", r)
		}
		if next == CoreStarting && !pending.CoreActivationStarted {
			t.Fatal("migration boundary not durable")
		}
	}
	if err = verifyJournalDeployment(store.Registry.Home, got); err != nil {
		t.Fatal(err)
	}
	// Rewrite even a valid manifest (whitespace) to prove both exact manifest
	// byte identities are pinned, not just the current artifact hashes.
	sourceManifest := filepath.Join(store.Registry.Home, "shared", "releases", j.SourceRelease, "release.json")
	sourceBytes, err := os.ReadFile(sourceManifest)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(sourceManifest, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(sourceManifest, append(sourceBytes, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	if err = verifyJournalDeployment(store.Registry.Home, got); err == nil || !strings.Contains(err.Error(), "PINNED_SOURCE_RELEASE_CHANGED") {
		t.Fatal("source repinned", err)
	}
	if err = os.WriteFile(sourceManifest, sourceBytes, 0600); err != nil {
		t.Fatal(err)
	}
	targetManifest := filepath.Join(store.Registry.Home, "shared", "releases", j.TargetRelease, "release.json")
	targetBytes, err := os.ReadFile(targetManifest)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(targetManifest, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(targetManifest, append(targetBytes, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(targetManifest, 0444); err != nil {
		t.Fatal(err)
	}
	if err = verifyJournalDeployment(store.Registry.Home, got); err == nil || !strings.Contains(err.Error(), "PINNED_RELEASE_MANIFEST_CHANGED") {
		t.Fatal("target repinned", err)
	}
}

func TestPermanentJournalRejectsAbsolutePath(t *testing.T) {
	store, j := permanentJournalFixture(t)
	j.ControllerSource = j.deploymentRoot(store.Registry.Home)
	if err := store.Create(j); err == nil {
		t.Fatal("absolute path accepted")
	}
	j.ControllerSource = ""
	if err := store.Create(j); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordEvidence(j.OperationID, j.EngineID, BuiltVerified, []byte("built")); err != nil {
		t.Fatal(err)
	}
	got, err := store.Read()
	if err != nil || got.OperationID != j.OperationID {
		t.Fatal(got, err)
	}
}

func TestExclusiveProofPublicationNeverOverwrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "proof.json")
	if err := publishExclusiveProof(path, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := publishExclusiveProof(path, []byte("second")); err == nil {
		t.Fatal("proof overwritten")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "first" {
		t.Fatal(string(got), err)
	}
}
