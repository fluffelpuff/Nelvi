package install

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nelvi.host/internal/instances"
)

func TestDinDOnlyEnvironment(t *testing.T) {
	raw, err := installEnv(DinDOptions{Instance: "sample", Release: "26.11.0.2611272"}, instances.SystemConfiguration{Organization: "Sample", PublicOrigin: "https://example.test", Distribution: "nelvi"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"NELVI_CONTAINER_ENGINE=dind", "NELVI_FRONTEND_BIND=0.0.0.0", "NELVI_HTTP_PORT=8080", "NELVI_COMPOSE_HTTP_PORT=4300"} {
		if !strings.Contains(string(raw), want+"\n") {
			t.Fatal(want)
		}
	}
}
func TestNoOuterFallback(t *testing.T) {
	r := dindRunner{}
	if _, err := r.inner(context.Background(), time.Second, "info"); err == nil || err.Error() != "DIND_CONTAINER_REQUIRED" {
		t.Fatal(err)
	}
	if _, err := r.compose(context.Background(), "sample", "26.11.0.2611272", "auth", false, "up"); err == nil || err.Error() != "DIND_CONTAINER_REQUIRED" {
		t.Fatal(err)
	}
}

func TestInstallActivationLockAndDurablePendingRecord(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "deployment")
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	unlock, e := lockInstallActivation(base)
	if e != nil {
		t.Fatal(e)
	}
	if second, e := lockInstallActivation(base); e == nil {
		second()
		unlock()
		t.Fatal("concurrent activation allowed")
	}
	path := filepath.Join(dir, "launch.json")
	if e = persistInstallLaunch(path, map[string]any{"phase": "installing", "nativeV2Topology": map[string]any{"staged": true, "active": false}}); e != nil {
		t.Fatal(e)
	}
	unlock()
	again, e := lockInstallActivation(base)
	if e != nil {
		t.Fatal(e)
	}
	defer again()
	raw, e := os.ReadFile(path)
	if e != nil || !strings.Contains(string(raw), `"phase": "installing"`) || !strings.Contains(string(raw), `"active": false`) {
		t.Fatal(string(raw), e)
	}
}

func TestInstallEnvironmentUsesResolvedConfiguration(t *testing.T) {
	config := instances.SystemConfiguration{Organization: "Sample", Edition: "enterprise", AdminWorkspace: true, PublicOrigin: "https://example.test", Distribution: "nelvi", ComposeEnabled: true, TerminalRuntimeDisabled: true}
	raw, err := installEnv(DinDOptions{Instance: "sample", Release: "26.11.0.2611272"}, config)
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range config.DeploymentEnvironment() {
		if !strings.Contains(string(raw), key+"="+value+"\n") {
			t.Fatalf("missing configuration %s", key)
		}
	}
}

func TestInstallComposeConfigSeparatesDiagnostics(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(`#!/bin/sh
case "$*" in
  *"config --services")
    printf '%s\n' 'compose warning' >&2
    printf '%s\n' 'nelvi-core' 'nelvi-file-service'
    ;;
  *"config --format json")
    printf '%s\n' 'compose warning' >&2
    printf '%s\n' '{"services":{"nelvi-core":{"image":"nelvi-core:runtime"}},"volumes":{"data":{"name":"nelvi-sample_data"}}}'
    ;;
  *"config --invalid")
    printf '%s\n' 'private-config-value' 'partial configuration' >&2
    printf '%s\n' 'private-config-value'
    exit 1
    ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	r := dindRunner{outer: "nelvi-dind-sample"}
	inst := instances.Instance{ID: "sample", SelectedRelease: "26.12.0.2612143", DockerProject: "nelvi-sample", Configuration: &instances.SystemConfiguration{}}
	selected, err := r.compose(context.Background(), inst.ID, inst.SelectedRelease, "auth", false, "config", "--services")
	if err != nil || selected != "nelvi-core\nnelvi-file-service" {
		t.Fatalf("invalid selected service list: %q, %v", selected, err)
	}
	definition, err := readInstallProjectDefinition(context.Background(), r, inst, "auth")
	if err != nil || definition.Services["nelvi-core"].Image != "nelvi-core:runtime" || definition.Volumes["data"].Name != "nelvi-sample_data" {
		t.Fatalf("invalid project definition: %+v, %v", definition, err)
	}
	raw, err := r.compose(context.Background(), inst.ID, inst.SelectedRelease, "auth", false, "config", "--invalid")
	if raw != "" || err == nil || !strings.Contains(err.Error(), "DOCKER_exec_FAILED") || strings.Contains(err.Error(), "private-config-value") {
		t.Fatalf("failed config exposed output or did not fail: %q, %v", raw, err)
	}
}

func TestInstallDockerOutputSeparatesDiagnostics(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(`#!/bin/sh
case "$*" in
  *"version --format"*)
    printf '%s\n' 'docker warning' >&2
    printf '%s\n' 'amd64'
    ;;
  *"ps -aq"*)
    printf '%s\n' 'docker warning' >&2
    ;;
  *"ps -q"*)
    printf '%s\n' 'docker warning' >&2
    printf '%s\n' 'controller-id'
    ;;
  *"volume inspect"*)
    printf '%s\n' 'docker warning' >&2
    printf '%s\n' '[{"Name":"owned-volume"}]'
    ;;
  *"start"*)
    printf '%s\n' 'failed to start' >&2
    exit 1
    ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	r := dindRunner{outer: "nelvi-dind-sample"}
	ctx := context.Background()
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"version", "--format", "{{.Server.Arch}}"}, "amd64"},
		{[]string{"ps", "-aq"}, ""},
		{[]string{"volume", "inspect", "owned-volume"}, `[{"Name":"owned-volume"}]`},
	} {
		got, err := r.run(ctx, time.Second, tc.args...)
		if err != nil || got != tc.want {
			t.Fatalf("%v: got %q, %v; want %q", tc.args, got, err, tc.want)
		}
	}
	got, err := r.inner(ctx, time.Second, "ps", "-q")
	if err != nil || got != "controller-id" {
		t.Fatalf("invalid controller identity: %q, %v", got, err)
	}
	got, err = r.run(ctx, time.Second, "start", "container-id")
	if got != "" || err == nil || !strings.Contains(err.Error(), "failed to start") {
		t.Fatalf("missing failure diagnostic: %q, %v", got, err)
	}
}
