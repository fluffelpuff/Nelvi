package update

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"nelvi.host/internal/engine"
	"nelvi.host/internal/instances"
)

func TestSharedDinDReleasePointers(t *testing.T) {
	const instance = "sample"
	const release = "26.12.0.2612101-dev"
	env, err := DinDRuntimeEnvironment(instance, release)
	if err != nil {
		t.Fatal(err)
	}
	const want = "NELVI_ENGINE_RELEASE_DIR=\"/opt/nelvi/host/shared/releases/26.12.0.2612101-dev\"\nNELVI_ENGINE_SHARED_RELEASES_DIR=\"/opt/nelvi/host/shared/releases\"\nNELVI_ENGINE_INSTANCE_DIR=\"/opt/nelvi/host/instances/sample\"\n"
	if env != want {
		t.Fatalf("unexpected runtime environment: %s", env)
	}
	if _, err := DinDRuntimeEnvironment("../foreign", release); err == nil {
		t.Fatal("foreign path accepted")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("POINTER_FIXTURE", dir)
	script := `#!/bin/sh
set -eu
[ "$1" = exec ] && [ "$2" = nelvi-dind-sample ] || exit 99
case "$3:$4" in
 cat:/opt/nelvi/host/instances/sample/runtime/active-release) cat "$POINTER_FIXTURE/active-release";;
 readlink:/opt/nelvi/host/instances/sample/runtime/live-frontend) cat "$POINTER_FIXTURE/live-frontend";;
 cat:/opt/nelvi/host/instances/sample/runtime/runtime-host.env) cat "$POINTER_FIXTURE/runtime-host.env";;
 *) exit 98;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	testWrite(t, filepath.Join(dir, "active-release"), []byte(release+"\n"))
	testWrite(t, filepath.Join(dir, "live-frontend"), []byte("/nelvi/releases/"+release+"/frontend\n"))
	testWrite(t, filepath.Join(dir, "runtime-host.env"), []byte(env))
	cli := engine.Client{InnerContainer: "nelvi-dind-sample"}
	if err := VerifyDinDReleasePointers(context.Background(), cli, instance, release); err != nil {
		t.Fatal(err)
	}
	// The release pointer alone must not hide an incorrect instance mount.
	testWrite(t, filepath.Join(dir, "runtime-host.env"), []byte(strings.Replace(env, "/instances/sample", "/instances/foreign", 1)))
	if err := VerifyDinDReleasePointers(context.Background(), cli, instance, release); err == nil || err.Error() != "DIND_RUNTIME_RELEASE_PATH_NOT_SWITCHED" {
		t.Fatalf("wrong mount not rejected: %v", err)
	}
	if err := VerifyDinDReleasePointers(context.Background(), engine.Client{InnerContainer: "nelvi-dind-foreign"}, instance, release); err == nil {
		t.Fatal("foreign carrier accepted")
	}
}

func TestSharedDinDRuntimePublication(t *testing.T) {
	const instance = "sample"
	const first = "26.12.0.2612101-dev"
	const target = "26.12.0.2612102-dev"
	const remote = "/opt/nelvi/host/instances/sample/runtime"
	ctx := context.Background()
	reg := instances.Registry{Home: t.TempDir()}
	base := filepath.Join(reg.Home, "instances", instance)
	local := filepath.Join(base, "runtime")
	if err := os.MkdirAll(local, 0700); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	fixture := filepath.Join(bin, "runtime")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("POINTER_FIXTURE", fixture)
	script := `#!/bin/sh
set -eu
remote=/opt/nelvi/host/instances/sample/runtime
case "$1" in
 cp)
  case "$3" in nelvi-dind-sample:"$remote"/*) ;; *) exit 91;; esac
  name=${3##*/}
  cp "$2" "$POINTER_FIXTURE/$name"
  printf '%s\n' "$name" >> "$POINTER_FIXTURE/order"
  ;;
 exec)
  [ "$2" = nelvi-dind-sample ] || exit 92
  shift 2
  case "$1" in
   sh) [ "$2" = -ec ] && [ "$4" = nelvi-runtime-init ] && [ "$5" = "$remote" ] || exit 93
       /bin/sh -ec "$3" "$4" "$POINTER_FIXTURE" "$6" ;;
   cat|readlink) [ "${2%/*}" = "$remote" ] || exit 94
       "$1" "$POINTER_FIXTURE/${2##*/}" ;;
   ln) [ "$2" = -sfn ] && [ "$4" = "$remote/live-frontend" ] || exit 95
       ln -sfn "$3" "$POINTER_FIXTURE/live-frontend"
       printf '%s\n' live-frontend >> "$POINTER_FIXTURE/order" ;;
   *) exit 96;;
  esac ;;
 *) exit 97;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	cli := engine.Client{InnerContainer: "nelvi-dind-" + instance}
	writeRegistry := func(status, selected string, active *string) {
		t.Helper()
		raw, err := json.Marshal(instances.Instance{Schema: "nelvi.host-instance/v1", ID: instance, Engine: "dind", Status: status, SelectedRelease: selected, ActiveRelease: active})
		if err != nil {
			t.Fatal(err)
		}
		testWrite(t, filepath.Join(base, "config", "instance.json"), raw)
	}
	writeLocal := func(release string) {
		t.Helper()
		testWrite(t, filepath.Join(local, "active-release"), []byte(release+"\n"))
		testWrite(t, filepath.Join(local, "nexa-location.conf"), []byte("worker-"+release))
		testWrite(t, filepath.Join(local, "host-plan.json"), []byte(`{"release": "`+release+`"}`))
		if err := os.Remove(filepath.Join(local, "live-frontend")); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := os.Symlink("/nelvi/releases/"+release+"/frontend", filepath.Join(local, "live-frontend")); err != nil {
			t.Fatal(err)
		}
	}
	verify := func(release string, wantOrder []string) {
		t.Helper()
		if err := VerifyDinDReleasePointers(ctx, cli, instance, release); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"nexa-location.conf", "host-plan.json"} {
			got, err := os.ReadFile(filepath.Join(fixture, name))
			if err != nil {
				t.Fatal(err)
			}
			want, err := os.ReadFile(filepath.Join(local, name))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(want) {
				t.Fatalf("%s not transferred", name)
			}
		}
		raw, err := os.ReadFile(filepath.Join(fixture, "order"))
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(strings.Fields(string(raw)), wantOrder) {
			t.Fatalf("unexpected publication order: %s", raw)
		}
		if err = os.Remove(filepath.Join(fixture, "order")); err != nil {
			t.Fatal(err)
		}
	}
	order := []string{"nexa-location.conf", "host-plan.json", "runtime-host.env", "live-frontend", "active-release"}
	retryOrder := []string{"nexa-location.conf", "host-plan.json", "runtime-host.env", "active-release"}
	writeRegistry("prepared", first, nil)
	writeLocal(first)
	if err := InitializeDinDRuntime(ctx, reg, cli, instance, first); err != nil {
		t.Fatal(err)
	}
	verify(first, order)
	if st, err := os.Stat(fixture); err != nil || st.Mode().Perm() != 0755 {
		t.Fatalf("runtime directory not traversable by unprivileged services: %v", err)
	}
	if err := InitializeDinDRuntime(ctx, reg, cli, instance, first); err != nil {
		t.Fatal(err)
	}
	verify(first, retryOrder)

	old := first
	writeRegistry("running", first, &old)
	if err := InitializeDinDRuntime(ctx, reg, cli, instance, first); err == nil {
		t.Fatal("initialization allowed on running instance")
	}
	writeLocal(target)
	j := DurableJournal{InstanceID: instance, SourceRelease: first, TargetRelease: target}
	if err := syncDinDRuntime(ctx, reg, cli, j); err != nil {
		t.Fatal(err)
	}
	verify(target, order)
	if err := syncDinDRuntime(ctx, reg, cli, j); err != nil {
		t.Fatal(err)
	}
	verify(target, retryOrder)
	// Same-version reconfiguration uses the same publication path and link.
	j.SourceRelease = target
	if err := syncDinDRuntime(ctx, reg, cli, j); err != nil {
		t.Fatal(err)
	}
	verify(target, retryOrder)

	// A foreign frontend pointer must not trigger any file writes.
	if err := os.Remove(filepath.Join(fixture, "live-frontend")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/foreign/frontend", filepath.Join(fixture, "live-frontend")); err != nil {
		t.Fatal(err)
	}
	if err := syncDinDRuntime(ctx, reg, cli, j); err == nil {
		t.Fatal("foreign pointer accepted")
	}
	if _, err := os.Stat(filepath.Join(fixture, "order")); !os.IsNotExist(err) {
		t.Fatal("unexpected writes after foreign pointer")
	}
	if err := os.Remove(filepath.Join(fixture, "live-frontend")); err != nil {
		t.Fatal(err)
	}
	if err := syncDinDRuntime(ctx, reg, cli, j); err == nil {
		t.Fatal("update recreated missing pointer")
	}
	if _, err := os.Stat(filepath.Join(fixture, "order")); !os.IsNotExist(err) {
		t.Fatal("unexpected writes after missing pointer")
	}
}
