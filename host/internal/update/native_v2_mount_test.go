package update

import (
	"context"
	"encoding/json"
	"fmt"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/instances"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mountJournalFixture(t *testing.T) (JournalStore, DurableJournal) {
	store, j := createJournalFixture(t)
	p := nativeV2JournalProof(j)
	j.NativeV2Candidates = &p
	j.ControllerImageID = "sha256:" + strings.Repeat("a", 64)
	j.ControllerSource = t.TempDir()
	j.NativeEgressMount = true
	j.NativeEgressGID = 65532
	m := nativeV2MountPlan(j.InstanceID)
	j.NativeV2Mounts = &m
	return store, j
}

func TestNativeV2MountJournal(t *testing.T) {
	store, j := mountJournalFixture(t)
	if err := store.Create(j); err != nil {
		t.Fatal(err)
	}
	got, err := store.Read()
	if err != nil || got.NativeV2Mounts == nil || *got.NativeV2Mounts != *j.NativeV2Mounts {
		t.Fatal("mount proof lost", err)
	}
	got, err = store.RecordEvidence(j.OperationID, j.EngineID, BuiltVerified, []byte("fixture verification"))
	if err != nil || got.NativeV2Mounts == nil || *got.NativeV2Mounts != *j.NativeV2Mounts {
		t.Fatal("mount proof lost across phase", err)
	}
	for _, mutate := range []func(*DurableJournal){
		func(j *DurableJournal) { j.NativeV2Mounts.ControlVolume = "foreign" },
		func(j *DurableJournal) { j.NativeV2Candidates = nil },
		func(j *DurableJournal) { j.VolumeIDs[j.NativeV2Mounts.specs()[0].key()] = "foreign" },
		func(j *DurableJournal) { j.NativeV2Mounts.Staged = &NativeV2Topology{Active: true} },
	} {
		store, j := mountJournalFixture(t)
		mutate(&j)
		if store.Create(j) == nil {
			t.Fatal("invalid mount plan accepted")
		}
	}
}

func TestNativeV2MountOverlay(t *testing.T) {
	p := nativeV2MountPlan("sample")
	base, err := NativeEgressOverlay(65532, "daemon-a")
	if err != nil {
		t.Fatal(err)
	}
	out, err := NativeV2ControllerOverlay(base, "sample", "daemon-a", p)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range p.specs() {
		if !strings.Contains(out, "target: "+m.target+"\n        read_only: true\n        volume:\n          nocopy: true") || !strings.Contains(out, "external: true\n    name: "+m.name) {
			t.Fatal(out)
		}
	}
	if !strings.HasPrefix(out, base) || strings.Count(out, "nocopy: true") != 2 || strings.Count(out, "external: true") != 2 {
		t.Fatal(out)
	}
	if _, err = NativeV2ControllerOverlay(base, "foreign", "daemon-a", p); err == nil {
		t.Fatal("foreign instance accepted")
	}
}

func TestNativeV2PinnedMountCutover(t *testing.T) {
	_, j := mountJournalFixture(t)
	old := engine.Snapshot{Containers: []engine.ContainerEvidence{{Service: "nelvi-service-controller", ID: "old", Mounts: []engine.Mount{{Type: "volume", Name: "state", Source: "/state", Destination: "/data", RW: true}, {Type: "bind", Source: nativeEgressDir, Destination: nativeEgressDir}}}}}
	j.DockerContainerIDs, j.VolumeIDs = containerIdentity(old)
	j.Phase = FilesActivated
	j.PendingStep = ControllerActivated
	if err := checkPinnedInventory(j, old); err != nil {
		t.Fatal(err)
	}
	next := old
	next.Containers = append([]engine.ContainerEvidence(nil), old.Containers...)
	c := &next.Containers[0]
	c.ID = "new"
	c.Image = ControllerRuntimeTag
	c.ImageID = j.ControllerImageID
	c.Mounts = append([]engine.Mount(nil), c.Mounts...)
	for _, m := range j.NativeV2Mounts.specs() {
		c.Mounts = append(c.Mounts, engine.Mount{Type: "volume", Name: m.name, Source: m.source(), Destination: m.target})
	}
	c.Mounts = appendControllerReleaseMounts(j, c.Mounts)
	if err := checkPinnedInventory(j, next); err != nil {
		t.Fatal(err)
	}
	j.PendingStep = ""
	if checkPinnedInventory(j, next) == nil {
		t.Fatal("early replacement accepted")
	}
	j.Phase = ControllerActivated
	if err := checkPinnedInventory(j, next); err != nil {
		t.Fatal(err)
	}
	if checkPinnedInventory(j, old) == nil {
		t.Fatal("old controller accepted")
	}
	full := append([]engine.Mount(nil), c.Mounts...)
	for _, mutate := range []func(){
		func() { c.Mounts = c.Mounts[:3] }, func() { c.Mounts[2].RW = true }, func() { c.Mounts[2].Name = "foreign" }, func() { c.Mounts[3].Source = "/foreign" }, func() { c.Mounts[0].Source = "/foreign" }, func() { c.Mounts = append(c.Mounts, engine.Mount{Type: "bind", Source: "/x", Destination: "/extra"}) },
	} {
		c.Mounts = append([]engine.Mount(nil), full...)
		mutate()
		if checkPinnedInventory(j, next) == nil {
			t.Fatal("invalid mount change accepted")
		}
	}
	c.Mounts = full
	j.NativeV2Mounts = nil
	if checkPinnedInventory(j, next) == nil {
		t.Fatal("old journal accepts unapproved mounts")
	}
}

func TestNativeV2VolumeExactConsumers(t *testing.T) {
	m := nativeV2MountPlan("sample").specs()[0]
	for _, tc := range []struct {
		name, actual           string
		exists, create, wantOK bool
		users                  []string
	}{
		{"existing exact", "writer\ncontroller", true, false, true, []string{"controller", "writer"}},
		{"extra consumer", "writer\ncontroller\nforeign", true, false, false, []string{"writer", "controller"}},
		{"missing writer", "controller", true, false, false, []string{"writer", "controller"}},
		{"fresh", "", false, true, true, nil},
		{"recovery missing", "", false, false, false, nil},
		{"missing with reader", "", false, true, false, []string{"controller"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			created, checked := false, false
			run := func(args ...string) (string, error) {
				switch strings.Join(args[:2], " ") {
				case "volume ls":
					if tc.exists {
						return m.name, nil
					}
					return "", nil
				case "volume create":
					created = true
					return m.name, nil
				case "volume inspect":
					raw, _ := json.Marshal([]nativeV2StageVolume{{Name: m.name, Driver: "local", Scope: "local", Mountpoint: m.source(), Labels: nativeV2VolumeLabels("sample", m.component)}})
					return string(raw), nil
				case "ps -a":
					return tc.actual, nil
				}
				return "", fmt.Errorf("unexpected command %v", args)
			}
			err := ensureNativeV2Volume(run, func(dir string, fresh, empty bool) error {
				checked = true
				if dir != m.source() || fresh == tc.exists || !empty {
					t.Fatal("directory evidence mismatch")
				}
				return nil
			}, "sample", m.name, m.component, tc.users, true, tc.create)
			if (err == nil) != tc.wantOK || checked != tc.wantOK || created != (tc.wantOK && !tc.exists) {
				t.Fatal(err, created, checked)
			}
		})
	}
}

func TestActiveNativeV2OverlayPinsSelectedWriters(t *testing.T) {
	_, j, target := reconciliationFixture(t)
	p := *j.NativeV2Mounts
	p.Staged = &target
	base, e := NativeEgressOverlay(j.NativeEgressGID, j.EngineID)
	if e != nil {
		t.Fatal(e)
	}
	out, e := NativeV2ControllerOverlay(base, j.InstanceID, j.EngineID, p)
	if e != nil {
		t.Fatal(e)
	}
	for key, value := range map[string]string{"NELVI_NATIVE_V2_RUNTIME_CONTAINER": target.RuntimeContainer, "NELVI_NATIVE_V2_GATEWAY_CONTAINER": target.GatewayContainer, "NELVI_NATIVE_V2_RUNTIME_IMAGE": target.Candidates.Images[0].ImageID, "NELVI_NATIVE_V2_GATEWAY_IMAGE": target.Candidates.Images[1].ImageID} {
		if !strings.Contains(out, fmt.Sprintf("%s: %q", key, value)) {
			t.Fatal("missing selected identity", key)
		}
	}
	target.GatewayReader = false
	if _, e = NativeV2ControllerOverlay(base, j.InstanceID, j.EngineID, p); e == nil {
		t.Fatal("incomplete gateway topology accepted")
	}
}

func TestSharedDeploymentControllerOverlay(t *testing.T) {
	const id, daemon = "sample", "daemon-a"
	baseID := "sha256:" + strings.Repeat("a", 64)
	plan := nativeV2MountPlan(id)
	for _, disabled := range []bool{false, true} {
		out, err := DeploymentControllerOverlay(id, daemon, 65532, true, baseID, &plan, disabled)
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"NELVI_NATIVE_EGRESS_MANAGED", "NELVI_NATIVE_IMAGE_PROVIDER"} {
			if !strings.Contains(out, fmt.Sprintf("%s: %q", key, fmt.Sprint(!disabled))) {
				t.Fatalf("incorrect selection: %s", out)
			}
		}
		if strings.Contains(out, baseID) == disabled || strings.Count(out, "nocopy: true") != 2 || strings.Count(out, "external: true") != 2 {
			t.Fatalf("incorrect provider or private volume configuration: %s", out)
		}
	}
	if _, err := DeploymentControllerOverlay("foreign", daemon, 65532, true, baseID, &plan, false); err == nil {
		t.Fatal("foreign mount plan accepted")
	}
	if out, err := DeploymentControllerOverlay(id, daemon, 0, false, "", nil, false); err != nil || out != "" {
		t.Fatalf("unexpected overlay without a provider: %q, %v", out, err)
	}
}

func TestUpdateRejectsHistoricalNativeTopology(t *testing.T) {
	reg := instances.Registry{Home: t.TempDir()}
	base, err := reg.Dir("sample")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(base, "deployment"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(base, "deployment", "launch.json")
	for _, raw := range []string{
		`{"schema":"nelvi.host-launch/v1","instance":"sample","daemonId":"daemon-a"}`,
		`{"schema":"nelvi.host-launch/v1","instance":"sample","daemonId":"daemon-a","nativeV2Topology":{"active":false}}`,
	} {
		if err = os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		x := LiveUpdate{Registry: reg}
		_, err = x.planNativeV2Mounts(context.Background(), instances.Instance{ID: "sample"}, engine.Snapshot{DaemonID: "daemon-a"})
		if err == nil || err.Error() != "NATIVE_RUNTIME_SOURCE_TOPOLOGY_UNSUPPORTED" {
			t.Fatalf("obsolete topology: %v", err)
		}
		if got, e := os.ReadFile(path); e != nil || string(got) != raw {
			t.Fatal("legacy launch changed", e)
		}
	}
}

// A project-stage install can be interrupted after one or both stopped Native
// writers have been created, before its topology is recorded in launch.json.
// Controller mount identities must still be verified, but a controller-only
// consumer proof cannot describe the already staged writers.
func TestInstallNativeMountVerificationAfterInterruptedStaging(t *testing.T) {
	_, j, topology := reconciliationFixture(t)
	topology.Active = false
	plan := nativeV2MountPlan(j.InstanceID)
	controller := engine.ContainerEvidence{Service: "nelvi-service-controller", ID: strings.Repeat("5", 64)}
	for _, m := range plan.specs() {
		controller.Mounts = append(controller.Mounts, engine.Mount{Type: "volume", Name: m.name, Source: m.source(), Destination: m.target})
	}
	if err := VerifyNativeV2InstalledMountIdentities(j.InstanceID, j.EngineID, plan, controller); err != nil {
		t.Fatal(err)
	}
	bad := controller
	bad.Mounts = append([]engine.Mount(nil), controller.Mounts...)
	bad.Mounts[0].RW = true
	if err := VerifyNativeV2InstalledMountIdentities(j.InstanceID, j.EngineID, plan, bad); err == nil {
		t.Fatal("writable controller mount admitted before staging")
	}
	bad.Mounts = bad.Mounts[1:]
	if err := VerifyNativeV2InstalledMountIdentities(j.InstanceID, j.EngineID, plan, bad); err == nil {
		t.Fatal("missing controller mount admitted before staging")
	}
	components := map[string]string{topology.RuntimeVolume: "native-runtime-system", topology.ControlVolume: "native-runtime-control", topology.GatewayVolume: "native-gateway-control"}
	consumers := map[string]string{topology.RuntimeVolume: topology.RuntimeContainer, topology.ControlVolume: controller.ID + "\n" + topology.RuntimeContainer, topology.GatewayVolume: controller.ID + "\n" + topology.RuntimeContainer + "\n" + topology.GatewayContainer}
	run := func(args ...string) (string, error) {
		switch strings.Join(args[:2], " ") {
		case "volume ls":
			return strings.TrimPrefix(args[3], "name="), nil
		case "volume inspect":
			name := args[2]
			raw, err := json.Marshal([]nativeV2StageVolume{{Name: name, Driver: "local", Scope: "local", Mountpoint: "/var/lib/docker/volumes/" + name + "/_data", Labels: nativeV2VolumeLabels(j.InstanceID, components[name])}})
			return string(raw), err
		case "ps -a":
			return consumers[strings.TrimPrefix(args[4], "volume=")], nil
		default:
			return "", fmt.Errorf("unexpected or mutating command: %v", args)
		}
	}
	directory := func(_ string, fresh, _ bool) error {
		if fresh {
			t.Fatal("existing storage must not be reinitialized")
		}
		return nil
	}
	if err := verifyNativeV2VolumeConsumers(run, directory, j.InstanceID, plan, controller, false); err == nil || err.Error() != "P11_VOLUME_CONSUMER_CONFLICT" {
		t.Fatalf("old pre-staging consumer check did not reproduce the interruption: %v", err)
	}
	plan.Staged = &topology
	if err := VerifyNativeV2InstalledMountIdentities(j.InstanceID, j.EngineID, plan, controller); err != nil {
		t.Fatal(err)
	}
	if err := verifyNativeV2VolumeConsumers(run, directory, j.InstanceID, plan, controller, false); err != nil {
		t.Fatalf("verified stopped candidates must be accepted after staging: %v", err)
	}
	consumers[topology.GatewayVolume] += "\nforeign"
	if err := verifyNativeV2VolumeConsumers(run, directory, j.InstanceID, plan, controller, false); err == nil || err.Error() != "P11_VOLUME_CONSUMER_CONFLICT" {
		t.Fatalf("foreign consumer must still be rejected: %v", err)
	}
}
