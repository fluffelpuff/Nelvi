package services

import (
	"context"
	"encoding/json"
	"nelvi.host/internal/engine"
	"strings"
	"testing"
)

func TestNativeOCIProbeResult(t *testing.T) {
	for _, row := range []struct {
		exit, log string
		valid     bool
	}{
		{"0", probePass, true},
		{"1", probePass, false},
		{"0", "P2_STORAGE_PASS", false},
		{"0", probePass + "\n" + probePass, false},
		{"0", probePass + "\nP4_APK_OCI_SELF_TEST_FAILED: P4_WORKER_CREATE", false},
		{"1", "P4_APK_OCI_SELF_TEST_FAILED: secret /private/path P4_WORKER_DIAG_MOUNT_SETNS_EINVAL", false},
	} {
		err := verifyOCIProbeResult(row.exit, row.log)
		if (err == nil) != row.valid {
			t.Fatalf("exit %s log %q: %v", row.exit, row.log, err)
		}
		if err != nil && strings.Contains(err.Error(), "/private/path") {
			t.Fatal("private diagnostic leaked")
		}
	}
}
func TestNativeOCIProbeRejectsUnboundImageOrVersion(t *testing.T) {
	run := func(context.Context, ...string) (string, error) {
		t.Fatal("invalid request reached Docker")
		return "", nil
	}
	id := "sha256:" + strings.Repeat("a", 64)
	source := strings.Repeat("b", 64)
	for _, v := range [][4]string{{"", id, source, NativeExecutionEngine}, {"d", "tag", source, NativeExecutionEngine}, {"d", id, "bad", NativeExecutionEngine}, {"d", id, source, "latest"}} {
		if probeNativeOCI(context.Background(), run, v[0], v[1], v[2], v[3]) == nil {
			t.Fatal("accepted unbound request")
		}
	}
}

func TestNativeOCIProbeLifecycle(t *testing.T) {
	for _, mode := range []string{"pass", "direct-pass", "oci-failure", "unreleased-quota", "unsafe-policy", "cleanup-failure", "wrong-version"} {
		t.Run(mode, func(t *testing.T) {
			v := nativeContainerFixture()
			source := strings.Repeat("d", 64)
			v.Config.Env = []string{"PATH=/usr/bin:/bin"}
			command, pass := probeMode, probePass
			if mode == "direct-pass" {
				command, pass = directProbeMode, directProbePass
			}
			v.Config.Cmd = []string{command}
			v.State.Status = "created"
			var owner, volume string
			var created, started, removed, volumeRemoved bool
			encode := func(x any) (string, error) { b, e := json.Marshal(x); return string(b), e }
			run := func(_ context.Context, a ...string) (string, error) {
				switch a[0] {
				case "info":
					return "daemon", nil
				case "image":
					version := NativeExecutionEngine
					if mode == "wrong-version" {
						version = "retired-engine"
					}
					return encode([]any{map[string]any{"Id": v.Image, "Config": map[string]any{"Labels": map[string]string{"org.nelvi.component": nativeComponent, "org.nelvi.native.runtime-contract": nativeContract, "org.nelvi.native.p2-source": source, "org.nelvi.native.execution-engine": version}, "Env": v.Config.Env, "Entrypoint": v.Config.Entrypoint}}})
				case "volume":
					switch a[1] {
					case "create":
						for i, s := range a {
							if s == "--name" {
								volume = a[i+1]
							}
							if strings.HasPrefix(s, "org.nelvi.native.oci-probe=") {
								owner = strings.TrimPrefix(s, "org.nelvi.native.oci-probe=")
							}
						}
						if owner == "" || volume != "nelvi-"+owner {
							t.Fatal("bad volume ownership")
						}
						v.Name = "/" + volume
						v.Mounts = []engine.Mount{{Type: "volume", Name: volume, Destination: nativeRoot, RW: true}}
						v.Config.Labels = nativeLabels(owner)
						v.Config.Labels["org.nelvi.native.p2-source"] = source
						v.Config.Labels["org.nelvi.native.oci-probe"] = owner
						return volume, nil
					case "inspect":
						l := nativeLabels(owner)
						l["org.nelvi.native.oci-probe"] = owner
						return encode([]nativeVolume{{Name: volume, Driver: "local", Scope: "local", Labels: l}})
					case "rm":
						if a[2] != volume || (created && !removed) {
							t.Fatal("unsafe volume cleanup")
						}
						volumeRemoved = true
						return volume, nil
					}
				case "create":
					created = true
					if a[len(a)-2] != v.Image || a[len(a)-1] != command || !strings.Contains(strings.Join(a, " "), "source="+volume+",target="+nativeRoot+",volume-nocopy") {
						t.Fatal("probe create drift")
					}
					if mode == "unsafe-policy" {
						v.HostConfig.Privileged = true
					}
					return v.ID, nil
				case "inspect":
					return encode([]nativeInspect{v})
				case "start":
					started = true
					v.State.Status = "running"
					v.State.Running = true
					return v.ID, nil
				case "wait":
					v.State.Status = "exited"
					v.State.Running = false
					if mode == "oci-failure" {
						v.State.ExitCode = 1
						return "1", nil
					}
					return "0", nil
				case "logs":
					if mode == "oci-failure" {
						return "P4_APK_DISK_WORKSPACE_RELEASED\nP4_APK_OCI_SELF_TEST_FAILED: P4_WORKER_CREATE P4_WORKER_DIAG_MOUNT_SETNS_EINVAL", nil
					}
					if command == probeMode && mode != "unreleased-quota" {
						return "P4_APK_DISK_WORKSPACE_RELEASED\n" + pass, nil
					}
					return pass, nil
				case "rm":
					if a[1] != v.ID || v.State.Running {
						t.Fatal("unsafe container cleanup")
					}
					if mode == "cleanup-failure" {
						return "", context.DeadlineExceeded
					}
					removed = true
					return v.ID, nil
				}
				t.Fatalf("unexpected operation %q", a)
				return "", nil
			}
			err := probeNativeExecution(context.Background(), run, "daemon", v.Image, source, NativeExecutionEngine, command)
			if (err == nil) != (mode == "pass" || mode == "direct-pass") {
				t.Fatalf("unexpected outcome %v", err)
			}
			if mode == "pass" || mode == "direct-pass" || mode == "oci-failure" {
				if !started || !removed || !volumeRemoved {
					t.Fatal("missing scoped cleanup")
				}
			}
			if mode == "unsafe-policy" && started {
				t.Fatal("unsafe container started")
			}
			if mode == "wrong-version" && (created || started || owner != "") {
				t.Fatal("wrong image accepted")
			}
			if mode == "cleanup-failure" && volumeRemoved {
				t.Fatal("volume removed without container cleanup")
			}
			if mode == "unreleased-quota" && (removed || volumeRemoved) {
				t.Fatal("unreleased quota storage removed")
			}
			if mode == "oci-failure" && !strings.Contains(err.Error(), "P4_WORKER_DIAG_MOUNT_SETNS_EINVAL") {
				t.Fatal("lost failure code")
			}
		})
	}
}

func TestDirectProbeResultCannotAuthorizeOCI(t *testing.T) {
	for _, row := range []struct {
		mode, exit, output string
		valid              bool
	}{
		{directProbeMode, "0", directProbePass, true},
		{probeMode, "0", directProbePass, false},
		{directProbeMode, "0", probePass, false},
		{directProbeMode, "1", directProbePass, false},
		{directProbeMode, "0", directProbePass + "\nNATIVE_DIRECT_SELF_TEST_FAILED:", false},
		{directProbeMode, "0", directProbePass + "\n" + directProbePass, false},
		{directProbeMode, "1", "NATIVE_DIRECT_SELF_TEST_FAILED: NATIVE_DIRECT_CLONE /private/path", false},
		{"unknown", "0", directProbePass, false},
	} {
		err := verifyNativeProbeResult(row.mode, row.exit, row.output)
		if (err == nil) != row.valid || (err != nil && strings.Contains(err.Error(), "/private/path")) {
			t.Fatalf("mode %s: %v", row.mode, err)
		}
	}
}
