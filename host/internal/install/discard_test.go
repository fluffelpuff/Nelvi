package install

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"nelvi.host/internal/instances"
)

// dockerStub answers the queries of the discard path from files in one
// directory and records every command that would remove something.
const dockerStub = `#!/bin/sh
d=$NELVI_DOCKER_STUB
case "$1 $2" in
"info --format") echo stub-daemon-id ;;
"ps -aq") cat "$d/carrier" 2>/dev/null || true ;;
"inspect --format") cat "$d/labels" ;;
"volume ls") cat "$d/volumes" 2>/dev/null || true ;;
"volume inspect") cat "$d/labels" ;;
"rm -f") echo "$*" >> "$d/removed"; rm -f "$d/carrier" ;;
"volume rm") echo "$*" >> "$d/removed" ;;
*) echo "unexpected docker $*" >&2; exit 1 ;;
esac
`

func stubDocker(t *testing.T) string {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(dockerStub), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("NELVI_DOCKER_STUB", dir)
	return dir
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func unfinished(t *testing.T, id, release, step string) (instances.Registry, string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	reg := instances.Registry{Home: home}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	config, _, err := resolveInstallationConfiguration(reg, DinDOptions{Instance: id, Organization: "Acme", Origin: "http://localhost:" + strconv.Itoa(port), Edition: "basic", NativeRuntimeDisabled: true})
	if err != nil {
		t.Fatal(err)
	}
	operation := strings.Repeat("a", 64)
	if _, err = reg.PrepareInstallation(id, release, "nelvi-"+id, "MAIN", config, func(stage, _ string) error {
		raw, _ := json.Marshal(map[string]any{"installOperation": operation, "outerDaemonId": "stub-daemon-id", "installStep": step})
		return os.WriteFile(filepath.Join(stage, "deployment", "launch.json"), raw, 0600)
	}); err != nil {
		t.Fatal(err)
	}
	return reg, `{"org.nelvi.instance":"` + id + `","org.nelvi.install-operation":"` + operation + `"}`
}

func TestDiscardRemovesOnlyOwnedUnfinishedResources(t *testing.T) {
	docker := stubDocker(t)
	reg, labels := unfinished(t, "half", "26.12.0.2612181", "project")
	write(t, filepath.Join(docker, "carrier"), strings.Repeat("c", 64))
	write(t, filepath.Join(docker, "volumes"), "nelvi-dind-half-engine-data\nnelvi-dind-half-installation-data\n")

	write(t, filepath.Join(docker, "labels"), `{"org.nelvi.instance":"half","org.nelvi.install-operation":"foreign"}`)
	if err := DiscardUnfinishedInstallation(context.Background(), reg, "half", ""); err == nil || !strings.Contains(err.Error(), "NOT_OWNED") {
		t.Fatalf("foreign resources accepted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(docker, "removed")); !os.IsNotExist(err) {
		t.Fatal("foreign resources removed")
	}

	write(t, filepath.Join(docker, "labels"), labels)
	if err := DiscardUnfinishedInstallation(context.Background(), reg, "half", ""); err != nil {
		t.Fatal(err)
	}
	removed, err := os.ReadFile(filepath.Join(docker, "removed"))
	if err != nil || strings.Count(string(removed), "\n") != 3 {
		t.Fatalf("expected carrier and both volumes: %q %v", removed, err)
	}
	if _, err := reg.Read("half"); !os.IsNotExist(err) {
		t.Fatalf("registry entry kept: %v", err)
	}
	if rows, err := reg.List(); err != nil || len(rows) != 0 {
		t.Fatalf("leftover registry entry: %v %v", rows, err)
	}
}

func TestDiscardRefusesCompletedInstance(t *testing.T) {
	stubDocker(t)
	reg, _ := unfinished(t, "done", "26.12.0.2612181", "complete")
	path := filepath.Join(reg.Home, "instances", "done", "config", "instance.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	completed := strings.Replace(string(raw), `"status": "prepared"`, `"status": "running"`, 1)
	write(t, path, strings.Replace(completed, `"activeRelease": null`, `"activeRelease": "26.12.0.2612181"`, 1))
	if inst, err := reg.Read("done"); err != nil || inst.Status != "running" {
		t.Fatalf("fixture: %+v %v", inst, err)
	}
	if err := DiscardUnfinishedInstallation(context.Background(), reg, "done", ""); err == nil || !strings.Contains(err.Error(), "INSTALL_NOT_UNFINISHED") {
		t.Fatalf("completed instance discarded: %v", err)
	}
}

func TestNewerPackageTakesOverUnfinishedInstallation(t *testing.T) {
	stubDocker(t)
	old, newer := "26.12.0.2612181", "26.12.0.2612215"
	for _, tc := range []struct {
		step, release string
		consent       bool
		refused       string
	}{
		{step: "prepare", release: newer},
		{step: "project", release: newer, refused: "may already hold data"},
		{step: "project", release: newer, consent: true},
		{step: "prepare", release: "26.12.0.2612101", refused: "INSTALL_UNFINISHED"},
	} {
		reg, _ := unfinished(t, "half", old, tc.step)
		err := replaceUnfinishedInstallation(context.Background(), reg, DinDOptions{Instance: "half", Release: tc.release, ReplaceUnfinished: tc.consent}, func(string) {})
		_, read := reg.Read("half")
		if tc.refused == "" {
			if err != nil || !os.IsNotExist(read) {
				t.Fatalf("%+v: not replaced: %v %v", tc, err, read)
			}
		} else if err == nil || !strings.Contains(err.Error(), tc.refused) || read != nil {
			t.Fatalf("%+v: expected refusal: %v %v", tc, err, read)
		}
	}
}

func TestPortsOfOtherInstancesStayReserved(t *testing.T) {
	reg, _ := unfinished(t, "first", "26.12.0.2612181", "prepare")
	inst, err := reg.Read("first")
	if err != nil {
		t.Fatal(err)
	}
	options := DinDOptions{Instance: "second", Organization: "Acme", Origin: inst.Configuration.PublicOrigin, Edition: "basic"}
	if _, _, err = resolveInstallationConfiguration(reg, options); err == nil || !strings.Contains(err.Error(), "HOST_PORT_RESERVED_BY_INSTANCE") {
		t.Fatalf("port of a stopped instance reused: %v", err)
	}
	options.Instance = "first"
	if _, _, err = resolveInstallationConfiguration(reg, options); err != nil {
		t.Fatal(err)
	}
}
