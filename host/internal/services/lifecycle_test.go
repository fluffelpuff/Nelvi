package services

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

// This test Docker subprocess implements only the commands that the real
// lifecycle sends. It never uses or requires a real Docker daemon.
func TestLifecycleDockerHelper(t *testing.T) {
	if os.Getenv("NELVI_LIFECYCLE_TEST_HELPER") != "1" {
		return
	}
	args := os.Args
	for i, a := range args {
		if a == "--" {
			args = args[i+1:]
			break
		}
	}
	if len(args) > 2 && args[0] == "--context" {
		args = args[2:]
	}
	if len(args) > 3 && args[0] == "exec" && args[1] == "nelvi-dind-testhost" && args[2] == "docker" {
		args = args[3:]
	} else {
		os.Exit(14)
	}
	root := os.Getenv("NELVI_TEST_DOCKER_STATE")
	fatal := func(format string, arg ...any) { _, _ = fmt.Fprintf(os.Stderr, format, arg...); os.Exit(13) }
	if len(args) == 0 {
		fatal("missing command")
	}
	daemon := "test-docker-daemon-0001"
	if args[0] == "info" {
		fmt.Println(daemon)
		os.Exit(0)
	}
	if args[0] == "ps" {
		fmt.Println(strings.Repeat("a", 64))
		fmt.Println(strings.Repeat("b", 64))
		os.Exit(0)
	}
	get := func(id string) engine.Container {
		var c engine.Container
		raw, err := os.ReadFile(filepath.Join(root, id+".json"))
		if err != nil {
			fatal("missing container: %v", err)
		}
		if err := json.Unmarshal(raw, &c); err != nil {
			fatal("decode: %v", err)
		}
		return c
	}
	if args[0] == "inspect" && len(args) == 2 {
		c := get(args[1])
		raw, _ := json.Marshal([]engine.Container{c})
		fmt.Println(string(raw))
		os.Exit(0)
	}
	if (args[0] == "stop" || args[0] == "start") && len(args) >= 2 {
		id := args[len(args)-1]
		c := get(id)
		if args[0] == "start" {
			c.State.Running = true
		} else {
			c.State.Running = false
		}
		raw, _ := json.Marshal(c)
		if err := os.WriteFile(filepath.Join(root, id+".json"), raw, 0600); err != nil {
			fatal("save: %v", err)
		}
		log, err := os.OpenFile(filepath.Join(root, "effects.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			fatal("open log: %v", err)
		}
		_, _ = fmt.Fprintln(log, args[0], id)
		_ = log.Close()
		if os.Getenv("NELVI_FAIL_ONCE_AFTER_EFFECT") == args[0] {
			marker := filepath.Join(root, "failed-once")
			if _, err := os.Stat(marker); os.IsNotExist(err) {
				_ = os.WriteFile(marker, []byte("1"), 0600)
				os.Exit(29)
			}
		}
		os.Exit(0)
	}
	fatal("unexpected docker arguments: %v", args)
}

func fixture(t *testing.T) (instances.Registry, engine.Client, string, string) {
	t.Helper()
	home := filepath.Join(t.TempDir(), "nelvi")
	reg := instances.Registry{Home: home}
	inst, err := reg.Prepare("testhost", "dind")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := reg.Dir(inst.ID)
	if err != nil {
		t.Fatal(err)
	}
	version := "26.11.0.26112021"
	rec := map[string]any{"schema": "nelvi.host-instance/v1", "id": inst.ID, "engine": "dind", "status": "running", "activeRelease": version}
	b, _ := json.Marshal(rec)
	if err := os.WriteFile(filepath.Join(dir, "config", "instance.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	launch := map[string]any{"schema": "nelvi.host-launch/v1", "instance": inst.ID, "engine": "dind", "daemonId": "test-docker-daemon-0001", "phase": "running", "dindContainer": "nelvi-dind-testhost"}
	b, _ = json.Marshal(launch)
	if err := os.WriteFile(filepath.Join(dir, "deployment", "launch.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	for _, row := range []struct{ component, service, id, image string }{
		{"core", "nelvi-core", strings.Repeat("a", 64), "nelvi-core-host-runtime:bookworm-v1"},
		{"frontend", "nelvi-frontend", strings.Repeat("b", 64), "nelvi-frontend-host-runtime:nginx-1.27-v1"},
	} {
		c := engine.Container{ID: row.id}
		c.Config.Image = row.image
		c.Config.Labels = map[string]string{"com.docker.compose.project": "nelvi-testhost", "com.docker.compose.service": row.service, "org.nelvi.component": row.component, "org.nelvi.instance": "testhost", "org.nelvi.managed": "true"}
		c.State.Running = true
		c.Mounts = []engine.Mount{
			{Type: "bind", Source: "/opt/nelvi/host/shared/releases", Destination: "/nelvi/releases", RW: false},
			{Type: "bind", Source: "/opt/nelvi/host/instances/testhost/runtime", Destination: "/nelvi/instance/runtime", RW: false},
		}
		b, _ := json.Marshal(c)
		if err := os.WriteFile(filepath.Join(state, row.id+".json"), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(t.TempDir(), "docker")
	script := "#!/bin/sh\nexec \"" + os.Args[0] + "\" -test.run=^TestLifecycleDockerHelper$ -- \"$@\"\n"
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(bin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("NELVI_LIFECYCLE_TEST_HELPER", "1")
	t.Setenv("NELVI_TEST_DOCKER_STATE", state)
	return reg, engine.Client{InnerContainer: "nelvi-dind-testhost"}, "testhost", state
}

func TestStartStopPreservesContainerIdentities(t *testing.T) {
	reg, cli, id, root := fixture(t)
	ctx := context.Background()
	before, err := cli.SnapshotProject(ctx, reg.Home, mustRead(t, reg, id))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Plan(ctx, reg, cli, id, "stop")
	if err != nil || len(plan.Blocked) > 0 {
		t.Fatalf("plan stop: %+v %v", plan, err)
	}
	if _, err := Apply(ctx, reg, cli, id, "stop", "wrong-daemon", true); err == nil {
		t.Fatal("wrong daemon accepted")
	}
	if _, err := os.Stat(filepath.Join(root, "effects.log")); !os.IsNotExist(err) {
		t.Fatal("changed Docker before daemon authorization")
	}
	result, err := Apply(ctx, reg, cli, id, "stop", plan.DaemonID, true)
	if err != nil || result.Phase != "verified" {
		t.Fatalf("stop: %+v %v", result, err)
	}
	after, err := cli.SnapshotProject(ctx, reg.Home, mustRead(t, reg, id))
	if err != nil {
		t.Fatal(err)
	}
	if err := before.SameIdentities(after); err != nil {
		t.Fatal(err)
	}
	for _, c := range after.Containers {
		if c.Running {
			t.Fatal("container not stopped", c.Service)
		}
	}
	result, err = Apply(ctx, reg, cli, id, "start", plan.DaemonID, true)
	if err != nil || result.Phase != "verified" {
		t.Fatalf("start: %+v %v", result, err)
	}
	final, err := cli.SnapshotProject(ctx, reg.Home, mustRead(t, reg, id))
	if err != nil {
		t.Fatal(err)
	}
	if err := before.SameIdentities(final); err != nil {
		t.Fatal(err)
	}
	for _, c := range final.Containers {
		if !c.Running {
			t.Fatal("container not started", c.Service)
		}
	}
	effects, err := os.ReadFile(filepath.Join(root, "effects.log"))
	if err != nil {
		t.Fatal(err)
	}
	expected := "stop " + strings.Repeat("b", 64) + "\nstop " + strings.Repeat("a", 64) + "\nstart " + strings.Repeat("a", 64) + "\nstart " + strings.Repeat("b", 64) + "\n"
	if string(effects) != expected {
		t.Fatalf("wrong order: %s", effects)
	}
}

func mustRead(t *testing.T, r instances.Registry, id string) instances.Instance {
	t.Helper()
	v, e := r.Read(id)
	if e != nil {
		t.Fatal(e)
	}
	return v
}

// A Docker error after the mutation is ambiguous. The original journal must
// remain and resume must observe the already-stopped container rather than
// issuing another stop to the same ID.
func TestResumeAfterDockerAppliedButResponseFailed(t *testing.T) {
	reg, cli, id, root := fixture(t)
	t.Setenv("NELVI_FAIL_ONCE_AFTER_EFFECT", "stop")
	plan, err := Plan(context.Background(), reg, cli, id, "stop")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(context.Background(), reg, cli, id, "stop", plan.DaemonID, true); err == nil {
		t.Fatal("fake Docker error swallowed")
	}
	lock := filepath.Join(reg.Home, "instances", id, "maintenance", "go-services.lock", "journal.json")
	if _, err := os.Stat(lock); err != nil {
		t.Fatalf("recovery journal not retained: %v", err)
	}
	if _, err := Resume(context.Background(), reg, cli, id, "WRONG-DAEMON", true); err == nil {
		t.Fatal("foreign daemon recovered transaction")
	}
	result, err := Resume(context.Background(), reg, cli, id, plan.DaemonID, true)
	if err != nil || result.Phase != "verified" {
		t.Fatalf("recovery failed %+v: %v", result, err)
	}
	actions, err := os.ReadFile(filepath.Join(root, "effects.log"))
	if err != nil {
		t.Fatal(err)
	}
	expected := "stop " + strings.Repeat("b", 64) + "\nstop " + strings.Repeat("a", 64) + "\n"
	if string(actions) != expected {
		t.Fatalf("operation replayed or wrong order: %q", string(actions))
	}
	if _, err := Resume(context.Background(), reg, cli, id, plan.DaemonID, true); err == nil {
		t.Fatal("replayed archived operation")
	}
}

func TestResumeDetectsChangedMountBeforeMutation(t *testing.T) {
	reg, cli, id, root := fixture(t)
	t.Setenv("NELVI_FAIL_ONCE_AFTER_EFFECT", "stop")
	plan, err := Plan(context.Background(), reg, cli, id, "stop")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(context.Background(), reg, cli, id, "stop", plan.DaemonID, true); err == nil {
		t.Fatal("injection did not interrupt")
	}
	idCore := strings.Repeat("a", 64)
	file := filepath.Join(root, idCore+".json")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var c engine.Container
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	c.Mounts[0].Source = "/foreign-release-store"
	b, _ := json.Marshal(c)
	if err := os.WriteFile(file, b, 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(root, "effects.log"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Resume(context.Background(), reg, cli, id, plan.DaemonID, true); err == nil {
		t.Fatal("changed mounts accepted")
	}
	after, _ := os.ReadFile(filepath.Join(root, "effects.log"))
	if string(before) != string(after) {
		t.Fatal("Docker modified despite changed mounts")
	}
}

func TestDinDRequiresExplicitInnerEngineAndPinnedDaemon(t *testing.T) {
	reg, _, id, _ := fixture(t)
	dir, err := reg.Dir(id)
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "config", "instance.json")
	raw, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var inst map[string]any
	if err := json.Unmarshal(raw, &inst); err != nil {
		t.Fatal(err)
	}
	inst["engine"] = "dind"
	raw, _ = json.Marshal(inst)
	if err := os.WriteFile(cfg, raw, 0600); err != nil {
		t.Fatal(err)
	}
	launch := filepath.Join(dir, "deployment", "launch.json")
	raw, err = os.ReadFile(launch)
	if err != nil {
		t.Fatal(err)
	}
	var rec map[string]any
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatal(err)
	}
	rec["engine"] = "dind"
	raw, _ = json.Marshal(rec)
	if err := os.WriteFile(launch, raw, 0600); err != nil {
		t.Fatal(err)
	}
	current, err := reg.Read(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (engine.Client{}).SnapshotProject(context.Background(), reg.Home, current); err == nil {
		t.Fatal("DinD silently used outer engine")
	}
	if _, err := (engine.Client{InnerContainer: "nelvi-dind-testhost"}).SnapshotProject(context.Background(), reg.Home, current); err != nil {
		t.Fatalf("explicit inner daemon rejected: %v", err)
	}
	rec["daemonId"] = "foreign-engine"
	raw, _ = json.Marshal(rec)
	if err := os.WriteFile(launch, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := (engine.Client{InnerContainer: "nelvi-dind-testhost"}).SnapshotProject(context.Background(), reg.Home, current); err == nil {
		t.Fatal("wrong DinD engine accepted")
	}
}
