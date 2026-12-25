package update

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"nelvi.host/internal/engine"
	"nelvi.host/internal/instances"
)

func nativeInstallPreparationFixture(t *testing.T, disabled bool) (instances.Registry, instances.Instance, map[string]string, func()) {
	t.Helper()
	reg := instances.Registry{Home: t.TempDir()}
	const id = "testhost"
	const release = "26.12.0.2612131"
	launch := map[string]string{"schema": "nelvi.host-launch/v1", "instance": id, "release": release, "daemonId": "test-daemon", "phase": "installing", "installStep": "project", "installOperation": strings.Repeat("a", 64)}
	write := func(path string) error {
		raw, err := json.Marshal(launch)
		if err != nil {
			return err
		}
		return os.WriteFile(path, raw, 0600)
	}
	inst, err := reg.PrepareInstallation(id, release, "nelvi-"+id, "MAIN", instances.SystemConfiguration{
		Organization: "Test", Edition: "basic", PublicOrigin: "http://localhost:8080", Distribution: "nelvi", WorkspacePort: 8080, NativeRuntimeDisabled: disabled,
	}, func(stage, _ string) error { return write(filepath.Join(stage, "deployment", "launch.json")) })
	if err != nil {
		t.Fatal(err)
	}
	base, err := reg.Dir(id)
	if err != nil {
		t.Fatal(err)
	}
	return reg, inst, launch, func() {
		t.Helper()
		if err := write(filepath.Join(base, "deployment", "launch.json")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestInstallNativeCandidatePreparationUsesProjectStage(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		reg, inst, launch, persist := nativeInstallPreparationFixture(t, disabled)
		check := func(operation, daemon, release string, want string) {
			t.Helper()
			// With confirmation deliberately absent, admission must pass the launch
			// check and then stop before inspecting or mutating Docker.
			_, err := prepareNativeV2Candidates(context.Background(), reg, engine.Client{InnerContainer: "nelvi-dind-" + inst.ID}, inst, "", release, "amd64", daemon, false, false, operation)
			if err == nil || err.Error() != want {
				t.Fatalf("disabled=%t stage=%s: got %v, want %s", disabled, launch["installStep"], err, want)
			}
		}
		check(launch["installOperation"], launch["daemonId"], inst.SelectedRelease, "NATIVE_V2_CANDIDATE_ARGUMENTS_INVALID")
		check(strings.Repeat("b", 64), launch["daemonId"], inst.SelectedRelease, "NATIVE_V2_INSTALL_OPERATION_UNVERIFIED")
		check(launch["installOperation"], "other-daemon", inst.SelectedRelease, "NATIVE_V2_INSTALL_OPERATION_UNVERIFIED")
		check(launch["installOperation"], launch["daemonId"], "26.12.0.2612132", "NATIVE_V2_INSTALL_OPERATION_UNVERIFIED")
		for _, step := range []string{"carrier", "prepare", "compose", "native", "controller", "complete"} {
			launch["installStep"] = step
			persist()
			check(launch["installOperation"], launch["daemonId"], inst.SelectedRelease, "NATIVE_V2_INSTALL_OPERATION_UNVERIFIED")
		}
	}
}

func TestInstallNativeImagePreparationUsesProjectStage(t *testing.T) {
	reg, inst, launch, persist := nativeInstallPreparationFixture(t, false)
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	// Verify the real ownership and inner-daemon checks, using a read-only
	// Docker fixture. An empty inventory authorizes a new preparation receipt.
	fake := `#!/bin/sh
case "$*" in
 'inspect nelvi-dind-testhost')
   printf '%s\n' '[{"Id":"carrier-id","Name":"/nelvi-dind-testhost","Config":{"Labels":{"org.nelvi.dind":"true","org.nelvi.managed":"true","org.nelvi.instance":"testhost"}},"HostConfig":{"Privileged":true,"CgroupnsMode":"private","NetworkMode":"bridge","RestartPolicy":{"Name":"unless-stopped"}},"State":{"Running":true},"Mounts":[{"Type":"volume","Name":"nelvi-dind-testhost-engine-data","Destination":"/var/lib/docker","RW":true},{"Type":"volume","Name":"nelvi-dind-testhost-installation-data","Destination":"/opt/nelvi","RW":true}]}]';;
 'exec nelvi-dind-testhost docker info --format {{.ID}}') printf '%s\n' test-daemon;;
 'exec nelvi-dind-testhost docker image ls --all --no-trunc --format {{.Repository}}:{{.Tag}}|{{.ID}}') exit 0;;
 *) exit 99;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	cli := engine.Client{InnerContainer: "nelvi-dind-" + inst.ID}
	p := preparationImage{Instance: inst.ID, Scope: "inner", Daemon: launch["daemonId"], Repo: "nelvi-native-gateway-system", Release: inst.SelectedRelease, Architecture: "amd64", SourceSHA256: strings.Repeat("b", 64), Artifact: true}
	got, err := recordPreparationImage(context.Background(), reg, cli, p)
	if err != nil || !got.Staged || got.Nonce == "" {
		t.Fatalf("native image preparation was not authorized: %+v %v", got, err)
	}
	dir, err := nativePreparationDir(reg, inst.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "image-"+got.Nonce+".json")); err != nil {
		t.Fatal(err)
	}
	// The project stage must not become a general permission to build other
	// images; the prior preparation-stage and authority checks stay intact.
	nonNative := preparationImage{Instance: inst.ID, Scope: "inner", Daemon: p.Daemon, Release: p.Release, LauncherTag: ControllerRuntimeTag}
	if _, err := recordPreparationImage(context.Background(), reg, cli, nonNative); err == nil || err.Error() != "IMAGE_PREPARATION_INSTALL_INNER_CHANGED" {
		t.Fatalf("unrelated image admitted in project stage: %v", err)
	}
	launch["installStep"] = "compose"
	persist()
	if _, err := recordPreparationImage(context.Background(), reg, cli, p); err == nil || err.Error() != "IMAGE_PREPARATION_INSTALL_INNER_CHANGED" {
		t.Fatalf("native candidate build admitted before project stage: %v", err)
	}
	launch["installStep"] = "project"
	launch["daemonId"] = "other-daemon"
	persist()
	if _, err := recordPreparationImage(context.Background(), reg, cli, p); err == nil || err.Error() != "IMAGE_PREPARATION_INSTALL_INNER_CHANGED" {
		t.Fatalf("foreign daemon admitted: %v", err)
	}
}

func TestInstallNativeAliasOwnershipBeforeTopologyPublication(t *testing.T) {
	reg, inst, launch, persist := nativeInstallPreparationFixture(t, false)
	proof := NativeV2Candidates{Instance: inst.ID, DaemonID: launch["daemonId"], Release: inst.SelectedRelease, Architecture: "amd64", Images: []NativeV2Candidate{{Component: "native-runtime-system", Tag: "nelvi-native-runtime-system:dev-amd64-" + launch["installOperation"][:24], SourceSHA256: strings.Repeat("b", 64), ImageID: "sha256:" + strings.Repeat("c", 64)}}}
	pending, committed, err := installNativePreparationOwner(reg, proof)
	if err != nil || !pending || committed {
		t.Fatalf("interrupted project preparation lost ownership: %t %t %v", pending, committed, err)
	}
	launch["installOperation"] = strings.Repeat("d", 64)
	persist()
	pending, committed, err = installNativePreparationOwner(reg, proof)
	if err != nil || pending || committed {
		t.Fatalf("foreign operation claimed alias: %t %t %v", pending, committed, err)
	}
}

func TestDisabledInstallTopologyWithoutImageProofs(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("runs Linux shell tools")
	}
	reg, inst, launch, persist := nativeInstallPreparationFixture(t, true)
	launch["engine"], launch["project"], launch["dindContainer"] = "dind", inst.DockerProject, "nelvi-dind-testhost"
	persist()
	root, bin := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "src"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"VERSION", "src/VERSION"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte(inst.SelectedRelease+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FIXTURES", bin)
	write := func(name string, v any) {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(bin, name+".json"), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	plan := nativeV2MountPlan(inst.ID)
	mounts := []engine.Mount{{Type: "bind", Source: "/opt/nelvi/host/shared/releases", Destination: "/nelvi/releases"}, {Type: "bind", Source: "/opt/nelvi/host/instances/testhost/runtime", Destination: "/nelvi/instance/runtime"}}
	controllerMounts := []engine.Mount{}
	for _, m := range plan.specs() {
		controllerMounts = append(controllerMounts, engine.Mount{Type: "volume", Name: m.name, Source: m.source(), Destination: m.target})
	}
	for i, c := range []struct {
		component, service, image string
		mounts                    []engine.Mount
	}{{"core", "nelvi-core", "nelvi-core-host-runtime:bookworm-v2", mounts}, {"frontend", "nelvi-frontend", "nelvi-frontend-host-runtime:nginx-1.27-v1", mounts}, {"service-controller", "nelvi-service-controller", ControllerRuntimeTag, controllerMounts}} {
		id := strings.Repeat(string(rune('1'+i)), 12)
		write(id, []any{map[string]any{"Id": id, "Name": "/" + c.service, "Image": "sha256:" + strings.Repeat("a", 64), "Config": map[string]any{"Image": c.image, "Labels": map[string]string{"org.nelvi.instance": inst.ID, "org.nelvi.managed": "true", "org.nelvi.component": c.component, "com.docker.compose.project": inst.DockerProject, "com.docker.compose.service": c.service}}, "State": map[string]any{"Running": true}, "Mounts": c.mounts}})
	}
	for name, component := range map[string]string{"nelvi-native-runtime-v2-testhost": "native-runtime-system", plan.ControlVolume: "native-runtime-control", plan.GatewayVolume: "native-gateway-control"} {
		write(name, []nativeV2StageVolume{{Name: name, Driver: "local", Scope: "local", Mountpoint: "/var/lib/docker/volumes/" + name + "/_data", Labels: nativeV2VolumeLabels(inst.ID, component)}})
	}
	fake := `#!/bin/sh
set -eu
case "$*" in
 'inspect nelvi-dind-testhost') echo '[{"Id":"carrier-id","Name":"/nelvi-dind-testhost","Config":{"Labels":{"org.nelvi.dind":"true","org.nelvi.managed":"true","org.nelvi.instance":"testhost"}},"HostConfig":{"Privileged":true,"CgroupnsMode":"private","NetworkMode":"bridge","RestartPolicy":{"Name":"unless-stopped"}},"State":{"Running":true},"Mounts":[{"Type":"volume","Name":"nelvi-dind-testhost-engine-data","Destination":"/var/lib/docker","RW":true},{"Type":"volume","Name":"nelvi-dind-testhost-installation-data","Destination":"/opt/nelvi","RW":true}]}]'; exit 0;;
 'exec nelvi-dind-testhost sh -ec '*)
   if [ "$7" = /var/lib/docker/volumes/nelvi-native-runtime-v2-testhost/_data ]; then
     # Execute the real directory contract against a local fixture. Emulate
     # DinD's root ownership while preserving actual modes and directory contents.
     sh -ec 'stat() { case "$2" in %u:%g) echo 0:0;; %u:%g:%a) printf "0:0:%s\n" "$(command stat -c %a "$3")";; *) command stat "$@";; esac; }
'"$5" sh "$FIXTURES/runtime-data" "$8" "$9" "${10}"
   fi
   exit 0;;
esac
[ "$1" = exec ] && [ "$2" = nelvi-dind-testhost ] && [ "$3" = docker ] || exit 98
shift 3
case "$*" in
 'info --format {{.ID}}') echo test-daemon;;
 'info --format {{.DockerRootDir}}') echo /var/lib/docker;;
 'ps -a --filter label=com.docker.compose.project=nelvi-testhost --format {{.ID}}') printf '%s\n' 111111111111 222222222222 333333333333;;
 'ps -a --no-trunc --filter volume=nelvi-native-runtime-v2-testhost --format {{.ID}}') if [ -f "$FIXTURES/foreign-consumer" ]; then echo foreign; fi;;
 'ps -a --no-trunc --filter volume=nelvi-native-'*) echo 333333333333;;
 'ps -a --no-trunc --filter label='*|'ps -a --no-trunc --filter name='*) exit 0;;
 'volume ls --filter name=nelvi-native-runtime-v2-testhost --format {{.Name}}') if [ -f "$FIXTURES/runtime-created" ]; then echo nelvi-native-runtime-v2-testhost; fi;;
 'volume ls --filter name='*) echo "${4#name=}";;
 'volume create '*) for a in "$@"; do :; done; [ "$a" = nelvi-native-runtime-v2-testhost ]; touch "$FIXTURES/runtime-created"; mkdir -m 755 "$FIXTURES/runtime-data"; echo "$a";;
 'volume inspect '*) cat "$FIXTURES/$3.json";;
 'inspect '*) cat "$FIXTURES/$2.json";;
 *) echo "unexpected docker: $*" >&2; exit 99;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	cli, err := (engine.Client{InnerContainer: "nelvi-dind-testhost"}).ForInstallation(inst)
	if err != nil {
		t.Fatal(err)
	}
	topo, err := PrepareNativeV2Topology(context.Background(), reg, cli, inst, root, inst.SelectedRelease, "amd64", launch["daemonId"], true, launch["installOperation"])
	if err != nil {
		t.Fatal(err)
	}
	if !topo.Disabled || topo.Active || topo.Staged || len(topo.Candidates.Images) != 0 || topo.RuntimeContainer != "" || topo.GatewayContainer != "" {
		t.Fatalf("unexpected disabled topology: %+v", topo)
	}
	if _, err := os.Stat(filepath.Join(bin, "runtime-created")); err != nil {
		t.Fatal(err)
	}
	// Reproduce interruption after Docker created the volume but before its
	// directory was initialized. Resume must finish the same owned volume.
	runtimeDir := filepath.Join(bin, "runtime-data")
	if err := os.Chmod(runtimeDir, 0755); err != nil {
		t.Fatal(err)
	}
	prepare := func() error {
		_, err := PrepareNativeV2Topology(context.Background(), reg, cli, inst, root, inst.SelectedRelease, "amd64", launch["daemonId"], true, launch["installOperation"])
		return err
	}
	assertMode := func(want os.FileMode) {
		t.Helper()
		st, err := os.Stat(runtimeDir)
		if err != nil || st.Mode().Perm() != want {
			t.Fatalf("runtime volume mode: want %o, got %v (%v)", want, st, err)
		}
	}
	if err := prepare(); err != nil {
		t.Fatalf("interrupted volume creation cannot resume: %v", err)
	}
	assertMode(0700)
	data := filepath.Join(runtimeDir, "existing-data")
	if err := os.WriteFile(data, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	// Already initialized volumes must not be reinitialized, even with data.
	if err := prepare(); err != nil {
		t.Fatal(err)
	}
	assertMode(0700)
	if err := os.Chmod(runtimeDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := prepare(); err == nil || !strings.Contains(err.Error(), "P11_VOLUME_DIRECTORY_INVALID") {
		t.Fatalf("nonempty uninitialized volume accepted: %v", err)
	}
	assertMode(0755)
	if raw, err := os.ReadFile(data); err != nil || string(raw) != "preserve" {
		t.Fatalf("existing data changed: %q, %v", raw, err)
	}
	if err := os.Remove(data); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(bin, "foreign-consumer")
	if err := os.WriteFile(foreign, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := prepare(); err == nil || err.Error() != "P11_VOLUME_CONSUMER_CONFLICT" {
		t.Fatalf("foreign consumer accepted: %v", err)
	}
	assertMode(0755)
	if err := os.Remove(foreign); err != nil {
		t.Fatal(err)
	}
	target := runtimeDir + "-target"
	if err := os.Rename(runtimeDir, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, runtimeDir); err != nil {
		t.Fatal(err)
	}
	if err := prepare(); err == nil || !strings.Contains(err.Error(), "P11_VOLUME_DIRECTORY_INVALID") {
		t.Fatalf("symlink accepted: %v", err)
	}
	assertMode(0755)
	if err := os.Remove(runtimeDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(target, runtimeDir); err != nil {
		t.Fatal(err)
	}
	if err := prepare(); err != nil {
		t.Fatal(err)
	}
	assertMode(0700)
	p := nativeV2PlanFor(topo)
	if err := p.validate(inst.ID, launch["daemonId"]); err != nil {
		t.Fatal(err)
	}
	if err := verifyNativeV2MountWriters(func(args ...string) (string, error) { return cli.Run(context.Background(), args...) }, p); err != nil {
		t.Fatal(err)
	}
	// The completed disabled install has no pinned base image. A same-release
	// activation must reach the verified image builder rather than inspect a
	// non-existent tag; foreign launch identities still fail closed.
	doc := map[string]any{}
	for k, v := range launch {
		doc[k] = v
	}
	doc["phase"], doc["installStep"], doc["nativeRuntimeDisabled"], doc["nativeV2Topology"] = "running", "complete", true, topo
	base, err := reg.Dir(inst.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeLaunch := func() {
		t.Helper()
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(base, "deployment", "launch.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeLaunch()
	inst.ActiveRelease = &inst.SelectedRelease
	inst.Status = "running"
	_, err = PrepareDeploymentNativeBase(context.Background(), reg, cli, inst, "", inst.SelectedRelease, "amd64")
	if err == nil || err.Error() != "NATIVE_RUNTIME_SOURCE_NOT_VERIFIED" {
		t.Fatalf("same-release first image build not reached: %v", err)
	}
	doc["daemonId"] = "foreign-daemon"
	writeLaunch()
	_, err = PrepareDeploymentNativeBase(context.Background(), reg, cli, inst, "", inst.SelectedRelease, "amd64")
	if err == nil || err.Error() != "NATIVE_RUNTIME_LAUNCH_DAEMON_CHANGED" {
		t.Fatalf("foreign launch accepted: %v", err)
	}
	topo.Disabled = false
	if nativeV2PlanFor(topo).validate(inst.ID, launch["daemonId"]) == nil {
		t.Fatal("enabled topology accepted missing images")
	}
}
