package update

import (
	"nelvi.host/internal/engine"
	"strings"
	"testing"
)

func TestManagedEgressPinnedMountCutover(t *testing.T) {
	old := engine.Snapshot{Containers: []engine.ContainerEvidence{{Service: "nelvi-service-controller", ID: "old", Mounts: []engine.Mount{{Type: "volume", Name: "state", Source: "/state", Destination: "/data", RW: true}}}}}
	ids, mounts := containerIdentity(old)
	j := DurableJournal{InstanceID: "sample", ControllerArtifact: true, DockerContainerIDs: ids, VolumeIDs: mounts, NativeEgressMount: true, ControllerImageID: "new-image", TargetRelease: "26.11.0.26112612", Phase: FilesActivated, PendingStep: ControllerActivated}
	if err := checkPinnedInventory(j, old); err != nil {
		t.Fatal(err)
	}
	next := old
	next.Containers = append([]engine.ContainerEvidence(nil), old.Containers...)
	n := &next.Containers[0]
	n.ID = "new"
	n.Image = ControllerRuntimeTag
	n.ImageID = j.ControllerImageID
	n.Mounts = append(append([]engine.Mount(nil), n.Mounts...), engine.Mount{Type: "bind", Source: nativeEgressDir, Destination: nativeEgressDir})
	n.Mounts = appendControllerReleaseMounts(j, n.Mounts)
	if err := checkPinnedInventory(j, next); err != nil {
		t.Fatal(err)
	}
	j.PendingStep = ""
	if checkPinnedInventory(j, next) == nil {
		t.Fatal("unplanned phase accepted")
	}
	j.Phase = ControllerActivated
	if err := checkPinnedInventory(j, next); err != nil {
		t.Fatal(err)
	}
	if checkPinnedInventory(j, old) == nil {
		t.Fatal("old controller accepted after cutover")
	}
	n.Mounts[1].RW = true
	if checkPinnedInventory(j, next) == nil {
		t.Fatal("writable mount accepted")
	}
	n.Mounts[1].RW = false
	n.Mounts[0].Source = "/other"
	if checkPinnedInventory(j, next) == nil {
		t.Fatal("original mount replacement accepted")
	}
	n.Mounts[0].Source = "/state"
	n.Mounts = append(n.Mounts, engine.Mount{Type: "bind", Source: "/other", Destination: "/extra"})
	if checkPinnedInventory(j, next) == nil {
		t.Fatal("unplanned mount accepted")
	}
	n.Mounts = n.Mounts[:4]
	j.NativeEgressMount = false
	if checkPinnedInventory(j, next) == nil {
		t.Fatal("legacy journal accepts additional mount")
	}
}
func TestManagedEgressDinDOuterMount(t *testing.T) {
	old := testDinDOuter()
	j := DurableJournal{InstanceID: "legacy-nelvi-force-4", OperationID: "00000000-0000-4000-8000-000000000001", TargetRelease: "26.11.0.2611276", NativeEgressMount: true}
	args, err := outerRunArgs(j, old)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(args, " "), nativeEgressDir) {
		t.Fatal("external bind emitted", args)
	}
	if !sameOuterConfigForJournal(j, old, old) {
		t.Fatal("unchanged outer mounts rejected")
	}
	next := old
	next.Mounts = append(append([]engine.Mount(nil), old.Mounts...), engine.Mount{Type: "bind", Source: nativeEgressDir, Destination: nativeEgressDir})
	if sameOuterConfigForJournal(j, old, next) {
		t.Fatal("external mount accepted")
	}
	if _, err = outerRunArgs(j, next); err == nil {
		t.Fatal("external guard adopted")
	}
}

func TestManagedEgressOverlayUsesPinnedGroup(t *testing.T) {
	overlay, err := NativeEgressOverlay(65532, "daemon-1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(overlay, `NELVI_SERVICE_CONTROLLER_DOCKER_DAEMON_ID: "daemon-1"`) || !strings.Contains(overlay, `NELVI_SERVICE_CONTROLLER_REQUIRE_DAEMON_ID: "true"`) || !strings.Contains(overlay, `group_add: ["65532"]`) || !strings.Contains(overlay, "read_only: true") || !strings.Contains(overlay, "create_host_path: false") {
		t.Fatal(overlay)
	}
}

func TestManagedEgressOverlayRejectsMissingDaemon(t *testing.T) {
	for _, id := range []string{"", "fake\nother: true", "${DOCKER_HOST}"} {
		if _, err := NativeEgressOverlay(65532, id); err == nil {
			t.Fatalf("invalid daemon accepted: %q", id)
		}
	}
	if _, err := NativeEgressOverlay(0, "daemon-1"); err == nil {
		t.Fatal("root group accepted")
	}
}

func TestDinDNativeImageMountIndependentOfEgress(t *testing.T) {
	old := engine.Snapshot{Containers: []engine.ContainerEvidence{{Service: "nelvi-service-controller", ID: "old", Mounts: []engine.Mount{{Type: "bind", Source: "/var/run/docker.sock", Destination: "/var/run/docker.sock", RW: true}}}}}
	ids, mounts := containerIdentity(old)
	enabled, err := planNativeImageMount(engine.Client{InnerContainer: "nelvi-dind-test"}, mounts)
	if err != nil || !enabled {
		t.Fatal(enabled, err)
	}
	enabled, err = planNativeImageMount(engine.Client{}, mounts)
	if err == nil || enabled {
		t.Fatal("direct unmanaged engine enabled", enabled, err)
	}
	j := DurableJournal{InstanceID: "sample", ControllerArtifact: true, DockerContainerIDs: ids, VolumeIDs: mounts, NativeImageMount: true, ControllerImageID: "new-image", TargetRelease: "26.11.0.26112633", Phase: FilesActivated, PendingStep: ControllerActivated}
	if err = checkPinnedInventory(j, old); err != nil {
		t.Fatal(err)
	}
	next := old
	next.Containers = append([]engine.ContainerEvidence(nil), old.Containers...)
	c := &next.Containers[0]
	c.ID = "new"
	c.Image = ControllerRuntimeTag
	c.ImageID = j.ControllerImageID
	c.Mounts = append(append([]engine.Mount(nil), c.Mounts...), engine.Mount{Type: "bind", Source: nativeImageLockSource, Destination: nativeImageLockTarget})
	c.Mounts = appendControllerReleaseMounts(j, c.Mounts)
	if err = checkPinnedInventory(j, next); err != nil {
		t.Fatal(err)
	}
	c.Mounts[1].RW = true
	if checkPinnedInventory(j, next) == nil {
		t.Fatal("writable coordination mount accepted")
	}
	c.Mounts[1].RW = false
	j.NativeImageMount = false
	if checkPinnedInventory(j, next) == nil {
		t.Fatal("unplanned coordination mount accepted")
	}
}

func TestNativeImageOnlyOverlay(t *testing.T) {
	id := "sha256:" + strings.Repeat("a", 64)
	overlay, err := NativeProviderOverlay(0, "daemon-1", true, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`NELVI_NATIVE_IMAGE_PROVIDER: "true"`, `NELVI_SERVICE_CONTROLLER_DOCKER_DAEMON_ID: "daemon-1"`, nativeImageLockSource, nativeImageLockTarget, `read_only: true`, id} {
		if !strings.Contains(overlay, s) {
			t.Fatal("missing", s, overlay)
		}
	}
	if strings.Contains(overlay, "NELVI_NATIVE_EGRESS_MANAGED") || strings.Contains(overlay, nativeEgressDir) {
		t.Fatal("offline image provisioning enabled egress", overlay)
	}
	overlay, err = NativeProviderOverlay(65532, "daemon-1", true, id)
	if err != nil || !strings.Contains(overlay, nativeEgressDir) || !strings.Contains(overlay, nativeImageLockTarget) || strings.Count(overlay, "    environment:") != 1 || strings.Count(overlay, "    volumes:") != 1 {
		t.Fatal(overlay, err)
	}
}
