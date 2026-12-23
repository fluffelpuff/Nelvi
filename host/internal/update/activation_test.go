package update

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"nelvi.host/internal/engine"
)

func TestSharedDeploymentActivation(t *testing.T) {
	for _, first := range []bool{true, false} {
		t.Run(fmt.Sprintf("firstInstall=%t", first), func(t *testing.T) {
			dir := t.TempDir()
			names := []string{"postgres", "redis", "object-store", "object-store-init", "nelvi-service-controller", "nelvi-docker-read-proxy", "nelvi-file-service", "nelvi-core", "nelvi-metrics-agent", "nelvi-frontend"}
			ids := map[string]string{}
			for i, name := range names {
				ids[name] = fmt.Sprintf("%064x", i+1)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("ACTIVATION_DIR", dir)
			t.Setenv("INIT_ID", ids["object-store-init"])
			script := `#!/bin/sh
set -eu
[ "$1" = exec ] && [ "$2" = nelvi-dind-test ] && [ "$3" = docker ] || exit 99
shift 3
case "$1" in
 start) printf '%s\n' "$2" >> "$ACTIVATION_DIR/order"; touch "$ACTIVATION_DIR/$2";;
 inspect) state=created; running=false; health=''; exit_code=0; if [ -f "$ACTIVATION_DIR/$2" ]; then if [ "$2" = "$INIT_ID" ]; then state=exited; exit_code=${INIT_EXIT_CODE:-0}; else state=running; running=true; health=healthy; fi; fi
 printf '[{"Id":"%s","State":{"Status":"%s","Running":%s,"ExitCode":%s,"Health":{"Status":"%s"}}}]\n' "$2" "$state" "$running" "$exit_code" "$health";;
 exec) [ -f "$ACTIVATION_DIR/$2" ] && [ "$4" != '' ] || exit 98;;
 *) exit 97;;
esac
`
			if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			if !first {
				if err := os.WriteFile(filepath.Join(dir, ids["object-store-init"]), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			image := "sha256:" + strings.Repeat("a", 64)
			meta := Manifest{Version: "26.12.0.26120634", RuntimeContract: serviceRuntimeContract, RuntimeLauncher: runtimeLauncherV2, Services: serviceArtifacts(), Files: map[string]string{}}
			for _, artifact := range meta.Services {
				meta.Files[artifact.Executable] = strings.Repeat("b", 64)
			}
			observe := func(context.Context) (engine.Snapshot, error) {
				s := engine.Snapshot{DaemonID: "daemon-test", Project: "nelvi-test", Instance: "test"}
				for _, name := range names {
					_, err := os.Stat(filepath.Join(dir, ids[name]))
					s.Containers = append(s.Containers, engine.ContainerEvidence{ID: ids[name], Service: name, Running: err == nil && name != "object-store-init", Image: serviceTag(meta.RuntimeLauncher), ImageID: image})
				}
				return s, nil
			}
			cli := engine.Client{InnerContainer: "nelvi-dind-test"}
			ctx := context.Background()
			for i := 0; i < 2; i++ { // a second activation must not restart any service or initializer
				if err := ActivateDeploymentCore(ctx, cli, observe, meta, image, first); err != nil {
					t.Fatal(err)
				}
				if err := ActivateDeploymentWorkspace(ctx, cli, observe); err != nil {
					t.Fatal(err)
				}
			}
			snap, err := observe(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err := VerifyDeploymentStarted(ctx, cli, snap); err != nil {
				t.Fatal(err)
			}
			t.Setenv("INIT_EXIT_CODE", "1")
			if err := VerifyDeploymentStarted(ctx, cli, snap); err == nil {
				t.Fatal("failed initializer accepted")
			}
			t.Setenv("INIT_EXIT_CODE", "0")
			for i := range snap.Containers {
				c := &snap.Containers[i]
				if c.Service != "object-store-init" && c.Service != "nelvi-frontend" {
					continue
				}
				c.Running = !c.Running
				if err := VerifyDeploymentStarted(ctx, cli, snap); err == nil {
					t.Fatalf("invalid state accepted for %s", c.Service)
				}
				c.Running = !c.Running
			}
			raw, err := os.ReadFile(filepath.Join(dir, "order"))
			if err != nil {
				t.Fatal(err)
			}
			var expected []string
			for _, name := range names {
				if name != "object-store-init" || first {
					expected = append(expected, ids[name])
				}
			}
			if !reflect.DeepEqual(strings.Fields(string(raw)), expected) {
				t.Fatalf("unexpected activation order: %s", raw)
			}
		})
	}
}
