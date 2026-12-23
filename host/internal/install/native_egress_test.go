package install

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDinDInstallUsesSameManagedOverlay(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(`#!/bin/sh
set -eu
printf '%s\n' "$*"
cat
`), 0700); err != nil {
		t.Fatal(err)
	}
	r := dindRunner{context: "selected", outer: "nelvi-dind-test"}
	plain, err := r.compose(context.Background(), "test", "26.11.0.26112613", "fixture", false, "up", "-d", "--no-build")
	if err != nil || strings.Contains(plain, " -f -") || strings.Contains(plain, "NELVI_NATIVE_EGRESS_MANAGED") || !strings.Contains(plain, "-w /opt/nelvi/host/shared/releases/26.11.0.26112613/deployment") || !strings.Contains(plain, "-f /opt/nelvi/host/shared/releases/26.11.0.26112613/deployment/compose.yml") {
		t.Fatal(plain, err)
	}
	r.egressGID = 65532
	r.egressDaemon = "inner-daemon"
	managed, err := r.compose(context.Background(), "test", "26.11.0.26112613", "fixture", true, "up", "-d", "--no-build")
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"--context selected exec -i", "-f - --profile compose up -d --no-build", `NELVI_NATIVE_EGRESS_MANAGED: "true"`, `NELVI_SERVICE_CONTROLLER_DOCKER_DAEMON_ID: "inner-daemon"`, `NELVI_SERVICE_CONTROLLER_REQUIRE_DAEMON_ID: "true"`, `group_add: ["65532"]`, `read_only: true`, `create_host_path: false`} {
		if !strings.Contains(managed, part) {
			t.Fatalf("missing %q: %s", part, managed)
		}
	}
	r.egressDaemon = ""
	if _, err := r.compose(context.Background(), "test", "26.11.0.26112613", "fixture", true, "up"); err == nil {
		t.Fatal("managed installation without daemon pin accepted")
	}
}

func TestSharedInstallLaunchEvidenceIsReplacedAtomically(t *testing.T) {
	path := filepath.Join(t.TempDir(), "launch.json")
	if err := persistInstallLaunch(path, map[string]any{"phase": "installing", "maintenanceId": "maintenance-123"}); err != nil {
		t.Fatal(err)
	}
	if err := persistInstallLaunch(path, map[string]any{"phase": "running", "maintenanceId": "maintenance-123"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(raw), `"phase": "running"`) || !strings.Contains(string(raw), "maintenance-123") {
		t.Fatal(string(raw), err)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("invalid launch evidence permissions", err)
	}
}
