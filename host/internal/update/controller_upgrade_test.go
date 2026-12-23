package update

import (
	"nelvi.host/internal/engine"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestControllerReleaseSourceRequiresExactVersion(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "VERSION"), []byte("26.11.0.2611233\n"), 0600); err != nil {
		t.Fatal(err)
	}
	image := "sha256:" + strings.Repeat("a", 64)
	if !validControllerProof(image, root, "26.11.0.2611233") {
		t.Fatal("matching, regular source rejected")
	}
	if validControllerProof(image, root, "26.11.0.2611232") || validControllerProof("nelvi:latest", root, "26.11.0.2611233") {
		t.Fatal("foreign controller version or mutable image tag accepted")
	}
	link := filepath.Join(t.TempDir(), "source")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	if validControllerProof(image, link, "26.11.0.2611233") {
		t.Fatal("symlinked source accepted")
	}
}

func TestControllerReplacementOnlyExactImageAndMounts(t *testing.T) {
	original := engine.Snapshot{Containers: []engine.ContainerEvidence{
		{Service: "nelvi-core", ID: "core1", Mounts: []engine.Mount{{Type: "volume", Name: "db", Source: "/var/db", Destination: "/db", RW: true}}},
		{Service: "nelvi-service-controller", ID: "controller1", Image: "nelvi-service-controller:26.11.0.2611174", ImageID: "sha256:" + strings.Repeat("b", 64), Mounts: []engine.Mount{{Type: "bind", Source: "/run/docker.sock", Destination: "/var/run/docker.sock", RW: true}}},
	}}
	ids, mounts := containerIdentity(original)
	j := DurableJournal{InstanceID: "test", Phase: FilesActivated, PendingStep: ControllerActivated, ControllerArtifact: true, TargetRelease: "26.11.0.2611233", ControllerImageID: "sha256:" + strings.Repeat("a", 64), DockerContainerIDs: ids, VolumeIDs: mounts}
	if err := checkPinnedInventory(j, original); err != nil {
		t.Fatal(err)
	}
	newSnapshot := original
	newSnapshot.Containers = append([]engine.ContainerEvidence(nil), original.Containers...)
	newSnapshot.Containers[1].ID = "controller2"
	newSnapshot.Containers[1].ImageID = j.ControllerImageID
	newSnapshot.Containers[1].Image = ControllerRuntimeTag
	newSnapshot.Containers[1].Mounts = appendControllerReleaseMounts(j, newSnapshot.Containers[1].Mounts)
	if err := checkPinnedInventory(j, newSnapshot); err != nil {
		t.Fatal("verified controller-only replacement rejected", err)
	}
	obsolete := newSnapshot
	obsolete.Containers = append([]engine.ContainerEvidence(nil), newSnapshot.Containers...)
	obsolete.Containers[1].Image = "nelvi-service-controller:" + j.TargetRelease
	if checkPinnedInventory(j, obsolete) == nil {
		t.Fatal("obsolete versioned controller accepted")
	}
	foreign := newSnapshot
	foreign.Containers = append([]engine.ContainerEvidence(nil), newSnapshot.Containers...)
	foreign.Containers[1].ImageID = "sha256:" + strings.Repeat("f", 64)
	if checkPinnedInventory(j, foreign) == nil {
		t.Fatal("foreign controller image accepted")
	}
	changedMount := newSnapshot
	changedMount.Containers = append([]engine.ContainerEvidence(nil), newSnapshot.Containers...)
	changedMount.Containers[1].Mounts = []engine.Mount{{Type: "bind", Source: "/foreign/socket", Destination: "/var/run/docker.sock", RW: true}}
	if checkPinnedInventory(j, changedMount) == nil {
		t.Fatal("changed Docker socket mount accepted")
	}
	changedCore := newSnapshot
	changedCore.Containers = append([]engine.ContainerEvidence(nil), newSnapshot.Containers...)
	changedCore.Containers[0].ID = "core2"
	if checkPinnedInventory(j, changedCore) == nil {
		t.Fatal("Core container replacement accepted")
	}
}

func TestUpdateCannotSkipControllerActivation(t *testing.T) {
	store, j := createJournalFixture(t)
	j.ControllerImageID = "sha256:" + strings.Repeat("a", 64)
	j.ControllerSource = t.TempDir()
	if err := store.Create(j); err != nil {
		t.Fatal(err)
	}
	for _, phase := range []Phase{BuiltVerified, AppStopped, FilesActivated} {
		if _, err := store.RecordEvidence(j.OperationID, j.EngineID, phase, []byte("verified")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.PrepareStep(j.OperationID, j.EngineID, CoreStarting); err == nil {
		t.Fatal("controller activation skipped")
	}
	if _, err := store.RecordEvidence(j.OperationID, j.EngineID, CoreStarting, []byte("verified")); err == nil {
		t.Fatal("controller activation skipped during evidence recording")
	}
	got, err := store.Read()
	if err != nil || got.Phase != FilesActivated || got.PendingStep != "" || got.CoreActivationStarted {
		t.Fatalf("unexpected journal change: %+v %v", got, err)
	}
	if step, ok := nextJournalPhase(DurableJournal{Phase: FilesActivated}); !ok || step != ControllerActivated {
		t.Fatal("obsolete controller skip is still enabled")
	}
}

func TestControllerArtifactCutoverPreservesStableShell(t *testing.T) {
	c := engine.ContainerEvidence{Service: "nelvi-service-controller", ID: "controller1", Image: ControllerRuntimeTag, ImageID: "sha256:" + strings.Repeat("a", 64), Mounts: []engine.Mount{
		{Type: "bind", Source: "/run/docker.sock", Destination: "/var/run/docker.sock", RW: true},
		{Type: "bind", Source: "/opt/nelvi/host/shared/releases", Destination: "/nelvi/releases"},
		{Type: "bind", Source: "/opt/nelvi/host/instances/test/runtime", Destination: "/nelvi/instance/runtime"},
	}}
	s := engine.Snapshot{Containers: []engine.ContainerEvidence{c}}
	ids, mounts := containerIdentity(s)
	j := DurableJournal{InstanceID: "test", Phase: ControllerActivated, ControllerArtifact: true, ControllerImageID: c.ImageID, DockerContainerIDs: ids, VolumeIDs: mounts}
	if err := checkPinnedInventory(j, s); err != nil {
		t.Fatal("stable shell rejected", err)
	}
	s.Containers[0].ImageID = "sha256:" + strings.Repeat("f", 64)
	if err := checkPinnedInventory(j, s); err == nil {
		t.Fatal("foreign image accepted")
	}
	s.Containers[0] = c
	s.Containers[0].Mounts = append([]engine.Mount(nil), c.Mounts...)
	s.Containers[0].Mounts[1].RW = true
	if err := checkPinnedInventory(j, s); err == nil {
		t.Fatal("writable release mount accepted")
	}
	s.Containers[0] = c
	s.Containers[0].ID = "replacement"
	j.Phase = AppStopped
	if err := checkPinnedInventory(j, s); err == nil {
		t.Fatal("premature replacement accepted")
	}
	j.Phase, j.PendingStep = FilesActivated, ControllerActivated
	if err := checkPinnedInventory(j, s); err != nil {
		t.Fatal("necessary replacement rejected", err)
	}
	// The previous shell can lack the two mounts: first activation may add
	// exactly those read-only mounts, never an arbitrary writable mount.
	original := c
	original.Mounts = original.Mounts[:1]
	original.Image = "nelvi-service-controller:26.12.0.2612074"
	j.DockerContainerIDs, j.VolumeIDs = containerIdentity(engine.Snapshot{Containers: []engine.ContainerEvidence{original}})
	if err := checkPinnedInventory(j, s); err != nil {
		t.Fatal("verified initial launcher cutover rejected", err)
	}
	s.Containers[0].Mounts = append(append([]engine.Mount(nil), c.Mounts...), engine.Mount{Type: "bind", Source: "/foreign", Destination: "/foreign", RW: true})
	if err := checkPinnedInventory(j, s); err == nil {
		t.Fatal("unapproved new mount accepted")
	}
}

// Runtime mount evidence used by the current controller cutover fixtures.
func appendControllerReleaseMounts(j DurableJournal, mounts []engine.Mount) []engine.Mount {
	return append(append([]engine.Mount(nil), mounts...),
		engine.Mount{Type: "bind", Source: "/opt/nelvi/host/shared/releases", Destination: "/nelvi/releases"},
		engine.Mount{Type: "bind", Source: "/opt/nelvi/host/instances/" + j.InstanceID + "/runtime", Destination: "/nelvi/instance/runtime"})
}
