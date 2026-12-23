package update

import (
	"context"
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"nelvi.host/internal/engine"
	"nelvi.host/internal/instances"
)

func runtimeCutoverFixture() (DurableJournal, engine.Snapshot) {
	j := DurableJournal{InstanceID: "test", Project: "nelvi-test", TargetRelease: deploymentTestVersion, Phase: DinDOuterActivated, PendingStep: FilesActivated, ServiceRuntimeImageID: "sha256:" + strings.Repeat("a", 64), ReleaseManifestSHA256: strings.Repeat("b", 64), DockerContainerIDs: map[string]string{}, VolumeIDs: map[string]string{}, ServiceRuntimeMigrations: map[string]serviceRuntimeMigration{}}
	s := engine.Snapshot{Instance: j.InstanceID, Project: j.Project}
	for i, name := range managedRuntimeServices {
		oldID := fmt.Sprintf("%064x", i+1)
		oldImage := "sha256:" + fmt.Sprintf("%064x", i+11)
		j.DockerContainerIDs[name] = oldID
		j.ServiceRuntimeMigrations[name] = serviceRuntimeMigration{OriginalImageID: oldImage}
		c := engine.ContainerEvidence{Service: name, ID: oldID, ImageID: oldImage, Image: j.Project + "-" + name}
		if name == "nelvi-docker-read-proxy" {
			c.Mounts = append(c.Mounts, engine.Mount{Type: "bind", Source: "/var/run/docker.sock", Destination: "/var/run/docker.sock", RW: false})
		}
		s.Containers = append(s.Containers, c)
	}
	_, j.VolumeIDs = containerIdentity(s)
	return j, s
}
func replacement(j DurableJournal, c engine.ContainerEvidence) engine.ContainerEvidence {
	c.ID = strings.Repeat("f", 64)
	c.Image = serviceRuntimeTag
	c.ImageID = j.ServiceRuntimeImageID
	c.Mounts = append(c.Mounts, engine.Mount{Type: "bind", Source: "/opt/nelvi/host/shared/releases", Destination: "/nelvi/releases"}, engine.Mount{Type: "bind", Source: "/opt/nelvi/host/instances/test/runtime", Destination: "/nelvi/instance/runtime"})
	return c
}
func TestManagedServiceMigrationPinnedInventory(t *testing.T) {
	for _, scenario := range []string{"original", "pending-replacement", "pending-missing", "foreign-image", "foreign-mount", "running-unbound", "bound", "bound-foreign-id", "bound-missing", "original-after-bind", "unplanned-replacement", "persistent-volume"} {
		t.Run(scenario, func(t *testing.T) {
			j, s := runtimeCutoverFixture()
			orig := s.Containers[0]
			name := orig.Service
			c := replacement(j, orig)
			m := j.ServiceRuntimeMigrations[name]
			good := false
			switch scenario {
			case "original":
				good = true
			case "pending-replacement":
				s.Containers[0] = c
				good = true
			case "pending-missing":
				s.Containers = s.Containers[1:]
				good = true
			case "foreign-image":
				c.ImageID = "sha256:" + strings.Repeat("c", 64)
				s.Containers[0] = c
			case "foreign-mount":
				c.Mounts = append(c.Mounts, engine.Mount{Type: "volume", Name: "unexpected", Source: "/data", Destination: "/data", RW: true})
				s.Containers[0] = c
			case "running-unbound":
				c.Running = true
				s.Containers[0] = c
			case "bound":
				m.ContainerID = c.ID
				j.ServiceRuntimeMigrations[name] = m
				s.Containers[0] = c
				good = true
			case "bound-foreign-id":
				m.ContainerID = c.ID
				j.ServiceRuntimeMigrations[name] = m
				c.ID = strings.Repeat("e", 64)
				s.Containers[0] = c
			case "bound-missing":
				m.ContainerID = c.ID
				j.ServiceRuntimeMigrations[name] = m
				s.Containers = s.Containers[1:]
			case "original-after-bind":
				m.ContainerID = c.ID
				j.ServiceRuntimeMigrations[name] = m
			case "unplanned-replacement":
				j.PendingStep = ""
				s.Containers[0] = c
			case "persistent-volume":
				j.VolumeIDs[name+":/data"] = "volume|user-data|/data|true"
			}
			if e := checkPinnedInventory(j, s); (e == nil) != good {
				t.Fatalf("scenario %s: %v", scenario, e)
			}
		})
	}
}
func TestManagedServiceStableReleasePreservesIDs(t *testing.T) {
	j, s := runtimeCutoverFixture()
	j.ServiceRuntimeMigrations = nil
	j.Phase = Planned
	j.PendingStep = ""
	for i, c := range s.Containers {
		n := replacement(j, c)
		n.ID = c.ID
		s.Containers[i] = n
	}
	j.DockerContainerIDs, j.VolumeIDs = containerIdentity(s)
	if e := checkPinnedInventory(j, s); e != nil {
		t.Fatal(e)
	}
	s.Containers[0].ID = strings.Repeat("d", 64)
	if e := checkPinnedInventory(j, s); e == nil {
		t.Fatal("stable container replaced")
	}
}
func TestManagedServiceReadinessRejectsRestartingAndUnhealthy(t *testing.T) {
	for _, scenario := range []string{"healthy", "unhealthy", "starting", "restarting", "exited", "oom", "no-health"} {
		t.Run(scenario, func(t *testing.T) {
			var c engine.Container
			c.State.Running = true
			c.State.Status = "running"
			c.State.Health.Status = "healthy"
			switch scenario {
			case "unhealthy", "starting":
				c.State.Health.Status = scenario
			case "restarting":
				c.State.Restarting = true
				c.State.Status = "restarting"
			case "exited":
				c.State.Running = false
				c.State.Status = "exited"
			case "oom":
				c.State.OOMKilled = true
			case "no-health":
				c.State.Health.Status = ""
			}
			if serviceStateReady(c, true) != (scenario == "healthy") {
				t.Fatal("readiness accepted invalid state")
			}
		})
	}
}
func TestFrontendWorkerManifestProvesTargetAssets(t *testing.T) {
	meta := Manifest{Version: deploymentTestVersion, Files: map[string]string{"frontend/index.html": strings.Repeat("a", 64)}}
	body := []byte("exact index")
	digest := fmt.Sprintf("%x", sha1.Sum(body))
	for _, scenario := range []string{"ok", "wrong-version", "wrong-hash", "foreign-path", "missing-index"} {
		t.Run(scenario, func(t *testing.T) {
			v, path, h, index := meta.Version, "/index.html", digest, "/index.html"
			switch scenario {
			case "wrong-version":
				v = "26.11.0.2611281"
			case "wrong-hash":
				h = strings.Repeat("b", 40)
			case "foreign-path":
				path = "/../index.html"
				index = path
			case "missing-index":
				path = "/app.js"
			}
			raw, _ := json.Marshal(map[string]any{"index": index, "appData": map[string]any{"nelvi": map[string]string{"version": v}}, "hashTable": map[string]string{path: h}})
			e := verifyFrontendSW(raw, meta, func(string) ([]byte, error) { return body, nil })
			if (e == nil) != (scenario == "ok") {
				t.Fatal(scenario, e)
			}
		})
	}
}
func TestManagedRuntimeRejectsForeignImageContract(t *testing.T) {
	for _, label := range []string{serviceRuntimeContract, "foreign"} {
		raw := fmt.Sprintf(`[{"Id":"sha256:%s","Os":"linux","Architecture":"arm64","Config":{"Labels":{"org.nelvi.runtime-contract":%q}}}]`, strings.Repeat("a", 64), label)
		_, e := inspectServiceRuntimeWith(context.Background(), func(context.Context, ...string) (string, error) { return raw, nil }, "")
		if (e == nil) != (label == serviceRuntimeContract) {
			t.Fatal(label, e)
		}
	}
}

func TestPlanServiceRuntimeRejectsHistoricalLaunchProof(t *testing.T) {
	home := t.TempDir()
	j := DurableJournal{InstanceID: "sample", EngineID: "daemon-a"}
	testJSON(t, filepath.Join(home, "instances", j.InstanceID, "deployment", "launch.json"), map[string]any{"schema": "nelvi.host-launch/v1", "instance": j.InstanceID, "engine": "dind", "daemonId": j.EngineID, "mode": "workspace", "serviceRuntimeImageId": "sha256:" + strings.Repeat("a", 64)})
	x := LiveUpdate{Registry: instances.Registry{Home: home}}
	if err := x.planServiceRuntime(context.Background(), &j, engine.Snapshot{}, Manifest{RuntimeLauncher: runtimeLauncherV2}); err == nil || err.Error() != "OBSOLETE_RUNTIME_LAUNCHER_UNSUPPORTED" {
		t.Fatal(err)
	}
}
func TestPrepareRuntimeLauncherRejectsHistoricalRelease(t *testing.T) {
	meta := Manifest{Version: deploymentTestVersion, RuntimeContract: serviceRuntimeContract}
	_, err := PrepareRuntimeLauncher(context.Background(), instances.Registry{}, engine.Client{InnerContainer: "nelvi-dind-sample"}, "sample", deploymentTestVersion, meta, "services", "")
	if err == nil || err.Error() != "MANAGED_SERVICE_RUNTIME_RELEASE_REQUIRED" {
		t.Fatal(err)
	}
}
