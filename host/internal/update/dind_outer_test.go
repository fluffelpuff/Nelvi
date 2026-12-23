package update

import (
	"nelvi.host/internal/engine"
	"reflect"
	"testing"
)

func testDinDOuter() dindOuter {
	var v dindOuter
	v.ID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	v.Name = "/nelvi-dind-legacy-nelvi-force-4"
	v.Config.Labels = map[string]string{
		"org.nelvi.dind":     "true",
		"org.nelvi.managed":  "true",
		"org.nelvi.instance": "legacy-nelvi-force-4",
	}
	v.Config.Entrypoint = []string{"dockerd"}
	v.HostConfig.Privileged = true
	v.HostConfig.CgroupnsMode = "private"
	v.HostConfig.NetworkMode = "default"
	v.HostConfig.RestartPolicy.Name = "unless-stopped"
	v.Mounts = []engine.Mount{
		{Type: "volume", Name: "nelvi-dind-legacy-nelvi-force-4-engine-data", Destination: "/var/lib/docker", RW: true},
		{Type: "volume", Name: "nelvi-dind-legacy-nelvi-force-4-installation-data", Destination: "/opt/nelvi", RW: true},
		{Type: "bind", Source: "/tmp/nelvi-config", Destination: "/opt/nelvi/host/instances/legacy-nelvi-force-4/config", RW: false},
	}
	v.HostConfig.PortBindings = map[string][]struct {
		HostIP   string `json:"HostIp"`
		HostPort string `json:"HostPort"`
	}{
		"8080/tcp": {{HostIP: "0.0.0.0", HostPort: "8080"}},
		"4300/tcp": {{HostIP: "127.0.0.1", HostPort: "4300"}},
	}
	return v
}

func TestDinDOuterIdentityAndPortSafety(t *testing.T) {
	old := testDinDOuter()
	if err := verifyDinDOuterIdentity(old, "legacy-nelvi-force-4"); err != nil {
		t.Fatal(err)
	}
	args, err := portArgs(old)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(args, []string{"--publish", "127.0.0.1:4300:4300/tcp", "--publish", "0.0.0.0:8080:8080/tcp"}) {
		t.Fatalf("unexpected ports: %v", args)
	}

	bad := old
	bad.Config.Labels = map[string]string{"org.nelvi.dind": "true", "org.nelvi.managed": "true", "org.nelvi.instance": "foreign"}
	if verifyDinDOuterIdentity(bad, "legacy-nelvi-force-4") == nil {
		t.Fatal("foreign instance accepted")
	}
	bad = old
	bad.Mounts = append(append([]engine.Mount{}, old.Mounts...), engine.Mount{Type: "bind", Source: "/var/run/docker.sock", Destination: "/var/run/docker.sock", RW: true})
	if verifyDinDOuterIdentity(bad, "legacy-nelvi-force-4") == nil {
		t.Fatal("Docker socket mount accepted")
	}
	bad = old
	bad.HostConfig.PortBindings = map[string][]struct {
		HostIP   string `json:"HostIp"`
		HostPort string `json:"HostPort"`
	}{
		"8080/tcp": {{HostIP: "0.0.0.0", HostPort: "8080"}},
		"2375/tcp": {{HostIP: "0.0.0.0", HostPort: "2375"}},
	}
	if _, err := portArgs(bad); err == nil {
		t.Fatal("Docker API port accepted")
	}
}

func TestDinDOuterReplacementPreservesKnownIdentity(t *testing.T) {
	old := testDinDOuter()
	j := DurableJournal{InstanceID: "legacy-nelvi-force-4", OperationID: "00000000-0000-4000-8000-000000000001", TargetRelease: "26.11.0.2611237"}
	args, err := outerRunArgs(j, old)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(args[0:9], []string{"run", "-d", "--privileged", "--cgroupns=private", "--restart=unless-stopped", "--name", "nelvi-dind-legacy-nelvi-force-4", "--volumes-from", "nelvi-dind-legacy-nelvi-force-4-before-00000000"}) {
		t.Fatalf("unexpected outer flags: %v", args[:9])
	}
	if args[len(args)-1] != "nelvi-dind-engine:26.11.0.2611237" {
		t.Fatal("wrong release image")
	}
	newer := old
	newer.ID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if !sameOuterConfig(old, newer) {
		t.Fatal("identical config rejected")
	}
	newer.Mounts = append([]engine.Mount{}, old.Mounts...)
	newer.Mounts[0].Source = "/unexpected-volume"
	if sameOuterConfig(old, newer) {
		t.Fatal("changed mount source accepted")
	}
}

func TestDinDOuterDockerDesktopBindAliasAfterReplacement(t *testing.T) {
	// Docker Desktop reports the same macOS bind as /Users on the original
	// container and /host_mnt/Users on its --volumes-from replacement. This
	// must not strand an already activated outer migration in pending state.
	old := testDinDOuter()
	old.Mounts[0].Source = "/var/lib/docker/volumes/nelvi-dind-legacy-nelvi-force-4-engine-data/_data"
	old.Mounts[1].Source = "/var/lib/docker/volumes/nelvi-dind-legacy-nelvi-force-4-installation-data/_data"
	old.Mounts[2].Source = "/Users/developer/Library/Application Support/Nelvi/instances/legacy-nelvi-force-4/config"
	newer := old
	newer.Mounts = append([]engine.Mount(nil), old.Mounts...)
	newer.Mounts[2].Source = "/host_mnt" + old.Mounts[2].Source
	if !sameOuterConfig(old, newer) || !sameOuterConfig(newer, old) {
		t.Fatal("Docker Desktop representation of same config bind rejected")
	}

	bad := newer
	bad.Mounts = append([]engine.Mount(nil), newer.Mounts...)
	bad.Mounts[2].Source = "/host_mnt/Users/other/Library/Application Support/Nelvi/instances/legacy-nelvi-force-4/config"
	if sameOuterConfig(old, bad) {
		t.Fatal("different host directory accepted")
	}
	bad.Mounts[2].Source = "/host_mnt/Users/developer/../other/Library/Application Support/Nelvi/instances/legacy-nelvi-force-4/config"
	if sameOuterConfig(old, bad) {
		t.Fatal("path traversal accepted")
	}
	bad = newer
	bad.Mounts = append([]engine.Mount(nil), newer.Mounts...)
	bad.Mounts[0].Source += "-changed"
	if sameOuterConfig(old, bad) {
		t.Fatal("changed Docker data volume accepted")
	}
	bad = newer
	bad.Mounts = append([]engine.Mount(nil), newer.Mounts...)
	bad.Mounts[1].Name += "-changed"
	if sameOuterConfig(old, bad) {
		t.Fatal("changed installation volume identity accepted")
	}
	bad = newer
	bad.Mounts = append([]engine.Mount(nil), newer.Mounts...)
	bad.Mounts[2].RW = true
	if sameOuterConfig(old, bad) {
		t.Fatal("read-only config bind became writable")
	}
	bad = newer
	bad.Mounts = append([]engine.Mount(nil), newer.Mounts...)
	bad.Mounts[2] = bad.Mounts[1]
	if sameOuterConfig(old, bad) {
		t.Fatal("duplicate or missing mount accepted")
	}
	bad = newer
	bad.HostConfig.PortBindings = map[string][]struct {
		HostIP   string `json:"HostIp"`
		HostPort string `json:"HostPort"`
	}{"8080/tcp": {{HostIP: "0.0.0.0", HostPort: "9999"}}}
	if sameOuterConfig(old, bad) {
		t.Fatal("changed port bindings accepted")
	}
}

func TestDinDPhaseSkipsWhenNoMigrationNeeded(t *testing.T) {
	old := DurableJournal{Phase: AppStopped}
	next, ok := nextJournalPhase(old)
	if !ok || next != FilesActivated {
		t.Fatal("no-op migration changed existing journal")
	}
	old.DinDImageID = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	next, ok = nextJournalPhase(old)
	if !ok || next != DinDOuterActivated {
		t.Fatal("mandatory migration phase was skipped")
	}
}

func TestDinDOuterGuardContract(t *testing.T) {
	old := testDinDOuter()
	if dinDHasManagedGuard(old) {
		t.Fatal("old image accepted")
	}
	old.Config.Entrypoint = []string{"/usr/local/bin/nelvi-dind-entrypoint.sh"}
	if dinDHasManagedGuard(old) {
		t.Fatal("missing contract accepted")
	}
	old.Config.Labels["org.nelvi.egress.contract"] = "dind-v1"
	if !dinDHasManagedGuard(old) {
		t.Fatal("managed guard rejected")
	}
}

func TestDinDCurrentCarrierContract(t *testing.T) {
	old := testDinDOuter()
	old.Config.Entrypoint = []string{"/usr/local/bin/nelvi-dind-entrypoint.sh"}
	old.Config.Labels["org.nelvi.egress.contract"] = "dind-v1"
	if dinDGuardMatchesRelease(old) {
		t.Fatal("obsolete carrier accepted")
	}
	old.Config.Labels[dinDUnmeteredEgressLabel] = dinDUnmeteredEgressValue
	if dinDGuardMatchesRelease(old) {
		t.Fatal("carrier without recovery contract accepted")
	}
	old.Config.Labels[dinDRecoveryLabel] = dinDRecoveryValue
	if !dinDGuardMatchesRelease(old) {
		t.Fatal("current carrier needlessly replaced")
	}
	delete(old.Config.Labels, dinDUnmeteredEgressLabel)
	if dinDGuardMatchesRelease(old) {
		t.Fatal("carrier without unmetered transport accepted")
	}
}
