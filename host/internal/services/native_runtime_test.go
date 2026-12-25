package services

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/instances"
	"nelvi.host/internal/services/native-runtime/sandbox"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNativeBuildContextDeterministic(t *testing.T) {
	a, s, e := nativeBuildContext()
	if e != nil {
		t.Fatal(e)
	}
	b, u, e := nativeBuildContext()
	if e != nil || s != u || string(a) != string(b) || !fullNativeID.MatchString(s) {
		t.Fatal("unstable build context", e)
	}
}
func TestNativeVolumeOwnership(t *testing.T) {
	v := nativeVolume{Name: "v", Driver: "local", Scope: "local", Labels: nativeLabels("testhost")}
	if e := verifyNativeVolume(v, "v", "testhost"); e != nil {
		t.Fatal(e)
	}
	if verifyNativeVolume(v, "v", "foreign") == nil {
		t.Fatal("foreign volume accepted")
	}
	v.Options = map[string]string{"device": "/host"}
	if verifyNativeVolume(v, "v", "testhost") == nil {
		t.Fatal("external backing accepted")
	}
}
func nativeContainerFixture() nativeInspect {
	var v nativeInspect
	v.ID = strings.Repeat("a", 64)
	v.Image = "sha256:" + strings.Repeat("b", 64)
	v.Name = "/v"
	v.Config.Image = v.Image
	v.Config.Labels = nativeLabels("testhost")
	v.Config.Labels["org.nelvi.native.p2-source"] = "source"
	v.Config.Entrypoint = []string{"/bin/bash", "/usr/local/bin/nelvi-native-system-start"}
	v.Config.Healthcheck.Test = []string{"CMD-SHELL", "test -f /run/nelvi-native-ready"}
	v.Mounts = []engine.Mount{{Type: "volume", Name: "v", Destination: nativeRoot, RW: true}}
	h := &v.HostConfig
	h.NetworkMode = "none"
	h.CgroupnsMode = "private"
	h.ReadonlyRootfs = true
	h.CapAdd = sandbox.ManagerCapabilities()
	h.IpcMode = "private"
	h.CapDrop = []string{"ALL"}
	h.SecurityOpt = engine.SeccompOptions(sandbox.ManagerSeccomp())
	h.DeviceCgroupRules = NativeRuntimeDeviceRules()
	h.Memory = 0
	h.NanoCpus = 0
	h.PidsLimit = -1
	h.RestartPolicy.Name = "no"
	h.Tmpfs = map[string]string{"/run": "rw,nosuid,nodev,noexec,mode=0700"}
	return v
}
func TestNativeContainerRejectsUnsafePolicy(t *testing.T) {
	verify := func(v nativeInspect) error { return verifyNativeContainer(v, "testhost", "v", "v", "source") }
	if e := verify(nativeContainerFixture()); e != nil {
		t.Fatal(e)
	}
	for name, change := range map[string]func(*nativeInspect){
		"foreign":               func(v *nativeInspect) { v.Config.Labels["org.nelvi.instance"] = "other" },
		"wrong source":          func(v *nativeInspect) { v.Config.Labels["org.nelvi.native.p2-source"] = "old" },
		"network":               func(v *nativeInspect) { v.HostConfig.NetworkMode = "host" },
		"privileged":            func(v *nativeInspect) { v.HostConfig.Privileged = true },
		"additional capability": func(v *nativeInspect) { v.HostConfig.CapAdd = append(v.HostConfig.CapAdd, "NET_ADMIN") },
		"missing capability":    func(v *nativeInspect) { v.HostConfig.CapAdd = v.HostConfig.CapAdd[1:] },
		"host PID":              func(v *nativeInspect) { v.HostConfig.PidMode = "host" },
		"host IPC":              func(v *nativeInspect) { v.HostConfig.IpcMode = "host" },
		"host userns":           func(v *nativeInspect) { v.HostConfig.UsernsMode = "host" },
		"extra device rule":     func(v *nativeInspect) { v.HostConfig.DeviceCgroupRules = []string{"a *:* rwm"} },
		"unconfined": func(v *nativeInspect) {
			v.HostConfig.SecurityOpt = append(v.HostConfig.SecurityOpt, "seccomp=unconfined")
		},
		"socket": func(v *nativeInspect) {
			v.Mounts = append(v.Mounts, engine.Mount{Type: "bind", Source: "/var/run/docker.sock", Destination: "/var/run/docker.sock"})
		},
		"wrong volume": func(v *nativeInspect) { v.Mounts[0].Name = "other" },
		"entrypoint":   func(v *nativeInspect) { v.Config.Entrypoint = []string{"/bin/sh"} },
		"capped pids":  func(v *nativeInspect) { v.HostConfig.PidsLimit = 128 },
	} {
		t.Run(name, func(t *testing.T) {
			v := nativeContainerFixture()
			change(&v)
			if verify(v) == nil {
				t.Fatal("unsafe runtime accepted")
			}
		})
	}
}
func TestNativePreparationRequiresConfirmation(t *testing.T) {
	for _, x := range []struct {
		confirm bool
		daemon  string
	}{{false, "daemon"}, {true, ""}} {
		_, e := PrepareNative(context.Background(), instances.Registry{}, engine.Client{}, instances.Instance{ID: "testhost"}, x.daemon, x.confirm)
		if e == nil || !strings.Contains(e.Error(), "P2_REQUIRES") {
			t.Fatal(e)
		}
	}
}

func TestNativeBuildContextIncludesManager(t *testing.T) {
	archive, _, err := nativeBuildContext()
	if err != nil {
		t.Fatal(err)
	}
	reader := tar.NewReader(bytes.NewReader(archive))
	files := map[string]string{}
	for {
		h, e := reader.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		b, e := io.ReadAll(reader)
		if e != nil {
			t.Fatal(e)
		}
		files[h.Name] = string(b)
	}
	for _, name := range []string{"common/geometry.go", "common/buffer.go", "common/identity.go", "common/wire.go", "nga/software.go", "nga/fallback.go", "ngs/wire.go", "ngs/frame.go", "ngs/session.go", "nms/playback.go", "nwc/ngs_linux.go", "nwc/shm.go", "nwc/pipeline.go", "nwc/wire_linux.go", "nwc/arguments.go", "nwc/protocol.go", "nwc/dispatcher_linux.go", "nwc/shm_pool.go", "nwc/toplevel.go", "nwc/core_linux.go", "nwc/listener_linux.go", "manager/main_linux.go", "sandbox/config.go", "sandbox/resources.go", "sandbox/runtime_linux.go", "sandbox/storage_linux.go", "sandbox/manager_linux.go", "sandbox/apk_revision.go", "sandbox/apk_resolution_linux.go", "sandbox/profile_linux.go", "sandbox/private_mount_linux.go", "sandbox/apk_cache_linux.go", "sandbox/apk_verify_linux.go", "sandbox/apk_install_linux.go", "sandbox/apk_workspace_linux.go", "sandbox/apk_worker_linux.go", "sandbox/apk_diagnostic_linux.go", "sandbox/apk_worker_diagnostic_linux.go", "sandbox/apk_publish_linux.go", "sandbox/session_ledger_linux.go", "sandbox/session_linux.go", "sandbox/network_linux.go", "sandbox/guest_network_linux.go", "sandbox/graphics_linux.go", "sandbox/provider_identity.go", "sandbox/provider_linux.go", "sandbox/provider_control_linux.go", "sandbox/provider_install_linux.go", "sandbox/diagnostics_linux.go", "relay/main_linux.go", "relay/network_linux.go", "sandbox/gateway_relay_linux.go", "graphics/start.sh", "graphics/sway.conf", "graphics/wayvnc.conf"} {
		if files[name] == "" {
			t.Fatal("missing " + name)
		}
	}
	if !strings.Contains(files["Dockerfile"], "COPY graphics/start.sh graphics/sway.conf graphics/wayvnc.conf /opt/nelvi-graphics/") || !strings.Contains(files["Dockerfile"], "RUN chmod 0444 /opt/nelvi-graphics/start.sh /opt/nelvi-graphics/sway.conf /opt/nelvi-graphics/wayvnc.conf") || !strings.Contains(files["Dockerfile"], "chmod 0555 /opt/nelvi-graphics && chmod 0755 /opt") || !strings.Contains(files["Dockerfile"], "RUN chmod 0555 /usr/local/bin/nelvi-native-relay") || !strings.Contains(files["Dockerfile"], "COPY --from=apk-worker / /opt/nelvi-apk-worker/") || !strings.Contains(files["Dockerfile"], "go build -trimpath -o /out/nelvi-native-manager") || !strings.Contains(files["Dockerfile"], "go build -trimpath -o /out/nelvi-native-relay") || !strings.Contains(files["entrypoint.sh"], "exec /usr/local/bin/nelvi-native-manager") {
		t.Fatal("incomplete manager image context")
	}
}

func TestNativeRuntimeStagedCandidate(t *testing.T) {
	imageEnv := []string{"PATH=/usr/bin:/bin"}
	v := nativeContainerFixture()
	v.State.Status = "created"
	v.Config.Env = imageEnv
	v.Mounts = append(v.Mounts, engine.Mount{Type: "volume", Name: "control", Destination: "/run/nelvi-native-control", RW: true})
	verify := func(v nativeInspect) error {
		raw, e := json.Marshal([]nativeInspect{v})
		if e != nil {
			return e
		}
		_, e = VerifyNativeRuntimeCandidate(string(raw), "testhost", "v", "v", "source", "sha256:"+strings.Repeat("b", 64), "control", imageEnv)
		return e
	}
	if e := verify(v); e != nil {
		t.Fatal(e)
	}
	for name, change := range map[string]func(*nativeInspect){
		"started":           func(v *nativeInspect) { v.State.Status = "exited" },
		"missing control":   func(v *nativeInspect) { v.Mounts = v.Mounts[:1] },
		"read-only control": func(v *nativeInspect) { v.Mounts[1].RW = false },
		"extra mount": func(v *nativeInspect) {
			v.Mounts = append(v.Mounts, engine.Mount{Type: "bind", Source: "/var/run/docker.sock", Destination: "/var/run/docker.sock"})
		},
		"additional group": func(v *nativeInspect) { v.HostConfig.GroupAdd = []string{"0"} },
		"override env":     func(v *nativeInspect) { v.Config.Env = []string{"LD_PRELOAD=evil"} },
		"wrong image":      func(v *nativeInspect) { v.Image = "sha256:" + strings.Repeat("c", 64); v.Config.Image = v.Image },
	} {
		t.Run(name, func(t *testing.T) {
			copy := v
			copy.Mounts = append([]engine.Mount(nil), v.Mounts...)
			change(&copy)
			if verify(copy) == nil {
				t.Fatal("invalid candidate accepted")
			}
		})
	}
	args := NativeRuntimeCandidateArgs("testhost", "v", "v", "source", v.Image, "control")
	if args[0] != "create" || args[len(args)-1] != v.Image || !strings.Contains(strings.Join(args, " "), "source=control,target=/run/nelvi-native-control,volume-nocopy") {
		t.Fatal("wrong stage arguments")
	}
}

func TestRetiringNativeSeccompDoesNotAuthorizeStart(t *testing.T) {
	v := nativeContainerFixture()
	v.State.Status = "created"
	v.Config.Env = []string{"PATH=/bin"}
	v.Mounts = append(v.Mounts, engine.Mount{Type: "volume", Name: "control", Destination: "/run/nelvi-native-control", RW: true})
	v.HostConfig.SecurityOpt = []string{"no-new-privileges=true"}
	check := func(retiring bool) error {
		raw, _ := json.Marshal([]nativeInspect{v})
		verify := VerifyNativeRuntimeCandidate
		if retiring {
			verify = VerifyRetiringNativeRuntimeCandidate
		}
		_, e := verify(string(raw), "testhost", "v", "v", "source", v.Image, "control", v.Config.Env)
		return e
	}
	if check(false) == nil || check(true) != nil {
		t.Fatal("retirement/default policy boundary")
	}
	v.HostConfig.SecurityOpt = append(v.HostConfig.SecurityOpt, "seccomp=unconfined")
	if check(true) == nil {
		t.Fatal("unconfined old candidate accepted")
	}
	v.HostConfig.SecurityOpt = []string{"no-new-privileges=true"}
	v.State.Status = "running"
	v.State.Running = true
	if check(true) == nil {
		t.Fatal("running old candidate accepted")
	}
}

// Exercise the actual embedded startup functions with fixture mountinfo and a
// simulated mount syscall. This does not claim Linux namespace acceptance.
func TestNativeRuntimePrivateMountStartup(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("runs Linux shell tools")
	}
	raw, err := nativeAssets.ReadFile("native-runtime/entrypoint.sh")
	if err != nil {
		t.Fatal(err)
	}
	script := string(raw)
	start, end := strings.Index(script, "mount_proof() {"), strings.Index(script, "rm -f /run/nelvi-native-ready")
	normalize, overlay, manager := strings.Index(script, `private_mount "$root" rw ||`), strings.Index(script, "mount -t overlay"), strings.Index(script, "exec /usr/local/bin/nelvi-native-manager")
	if start < 0 || end <= start || normalize <= end || overlay <= normalize || manager <= overlay || !strings.Contains(script, `[[ "$path" != /run/nelvi-native-gateway ]] || mode=ro`) || !strings.Contains(script, `private_mount "$path" "$mode" ||`) {
		t.Fatal("startup order or coordination contract invalid")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash unavailable")
	}
	functions := strings.ReplaceAll(script[start:end], "</proc/self/mountinfo", `<"$MOUNTINFO_TEST"`)
	for _, tc := range []struct {
		name, mode, before, after string
		ok, attempt               bool
	}{
		{"slave volume", "rw", "rw,relatime master:17", "rw,relatime", true, true},
		{"shared slave volume", "rw", "rw,relatime shared:7 master:17", "rw,relatime", true, true},
		{"already private", "rw", "rw,relatime", "rw,relatime", true, true},
		{"readonly gateway", "ro", "ro,relatime master:17", "ro,relatime", true, true},
		{"retained propagation", "rw", "rw,relatime master:17", "rw,relatime master:17", false, true},
		{"readonly changed", "ro", "ro,relatime master:17", "rw,relatime", false, true},
		{"VFS flags changed", "rw", "rw,nosuid,relatime master:17", "rw,relatime", false, true},
		{"wrong initial mode", "rw", "ro,relatime master:17", "rw,relatime", false, false},
		{"missing", "rw", "", "rw,relatime", false, false},
		{"stacked", "rw", "rw,relatime master:17|stacked", "rw,relatime", false, false},
		{"nested", "rw", "rw,relatime master:17|nested", "rw,relatime", false, false},
		{"changed mount id", "rw", "rw,relatime master:17", "rw,relatime|newid", false, true},
		{"new nested mount", "rw", "rw,relatime master:17", "rw,relatime|nested", false, true},
		{"overlay root", "rw", "rw,relatime master:17|overlay", "rw,relatime", false, false},
		{"failed mount", "rw", "rw,relatime master:17", "rw,relatime|failed", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			root := filepath.Join(d, "volume")
			if err := os.Mkdir(root, 0700); err != nil {
				t.Fatal(err)
			}
			fixture := func(spec string) string {
				if spec == "" {
					return ""
				}
				opts, kind, _ := strings.Cut(spec, "|")
				id, fs := "281", "ext4"
				if kind == "newid" {
					id = "282"
				}
				if kind == "overlay" {
					fs = "overlay"
				}
				line := id + " 266 254:1 /docker/volumes/test/_data " + root + " " + opts + " - " + fs + " /dev/vda1 rw,discard\n"
				if kind == "stacked" {
					line += strings.Replace(line, "281", "282", 1)
				}
				if kind == "nested" {
					line += "282 281 254:1 /child " + root + "/child rw,relatime - ext4 /dev/vda1 rw,discard\n"
				}
				return line
			}
			mountinfo, after, called := filepath.Join(d, "mountinfo"), filepath.Join(d, "after"), filepath.Join(d, "called")
			for path, data := range map[string]string{mountinfo: fixture(tc.before), after: fixture(tc.after)} {
				if e := os.WriteFile(path, []byte(data), 0600); e != nil {
					t.Fatal(e)
				}
			}
			cmd := exec.Command(bash, "-c", `set -euo pipefail
`+functions+`
mount() {
    [[ "$#" == 2 && "$1" == --make-private && "$2" == "$ROOT_TEST" ]] || return 1
    : > "$CALLED_TEST"
    [[ "$FAIL_TEST" != yes ]] || return 1
    cp "$AFTER_TEST" "$MOUNTINFO_TEST"
}
private_mount "$ROOT_TEST" "$MODE_TEST"
`)
			fail := "no"
			if strings.HasSuffix(tc.after, "|failed") {
				fail = "yes"
			}
			cmd.Env = append(os.Environ(), "ROOT_TEST="+root, "MODE_TEST="+tc.mode, "MOUNTINFO_TEST="+mountinfo, "AFTER_TEST="+after, "CALLED_TEST="+called, "FAIL_TEST="+fail)
			out, e := cmd.CombinedOutput()
			if (e == nil) != tc.ok {
				t.Fatalf("unexpected result %v: %s", e, out)
			}
			_, e = os.Stat(called)
			if (e == nil) != tc.attempt {
				t.Fatal("unexpected mount attempt", e)
			}
		})
	}
}

// Compile precisely the tar bytes sent to Docker, not the full checkout.
// Mirror the manager-build Dockerfile module and COPY layout on both targets.
func TestNativeBuildContextCompilesLinuxTargets(t *testing.T) {
	archive, _, err := NativeBuildContext()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module nelvi.host\n\ngo 1.27.4\n"), 0600); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "internal/services/native-runtime")
	files := make(map[string]bool)
	reader := tar.NewReader(bytes.NewReader(archive))
	for {
		h, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if !filepath.IsLocal(h.Name) || h.Typeflag != tar.TypeReg || files[h.Name] || (strings.HasSuffix(h.Name, "_test.go") && !nativeBuildProbe(h.Name)) {
			t.Fatalf("invalid build entry %q", h.Name)
		}
		files[h.Name] = true
		data, err := io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Join(source, h.Name)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
		original, err := os.ReadFile(filepath.Join("native-runtime", h.Name))
		if err != nil || !bytes.Equal(original, data) {
			t.Fatalf("source mismatch: %s (%v)", h.Name, err)
		}
	}
	for _, pkg := range []string{"common", "manager", "sandbox", "relay"} {
		paths, err := filepath.Glob(filepath.Join("native-runtime", pkg, "*.go"))
		if err != nil || len(paths) == 0 {
			t.Fatalf("missing package %s: %v", pkg, err)
		}
		for _, name := range paths {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			if !files[pkg+"/"+filepath.Base(name)] {
				t.Fatalf("production source omitted: %s", name)
			}
		}
	}
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			for _, pkg := range []string{"manager", "relay"} {
				out := filepath.Join(root, "nelvi-native-"+pkg+"-"+arch)
				cmd := exec.Command("go", "build", "-trimpath", "-o", out, "./internal/services/native-runtime/"+pkg)
				cmd.Dir = root
				cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+arch, "CGO_ENABLED=0", "GOWORK=off", "GOFLAGS=", "GOPROXY=off", "GOTOOLCHAIN=local")
				if raw, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%s/%s: %v\n%s", arch, pkg, err, raw)
				}
				if st, err := os.Stat(out); err != nil || st.Size() == 0 {
					t.Fatalf("missing executable %s: %v", out, err)
				}
			}
		})
	}
}

// Invoked by tools/test-native-apk-worker.sh only with actual, private Docker
// inspect evidence. Reuse the production verifier rather than duplicating
// the manager's capability, Seccomp, mount and resource contracts in Bash.
func TestNativeAPKWorkerProductionProfile(t *testing.T) {
	file := os.Getenv("NELVI_APK_OCI_PROFILE_EVIDENCE")
	if file == "" {
		t.Skip("requires live production Docker inspect evidence")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal("invalid platform evidence")
	}
	if err = verifyAPKWorkerProductionProfile(raw); err != nil {
		t.Fatal(err)
	}
}

type apkPlatformEvidence struct {
	Instance, Container, Version string
	Runtime, Image               json.RawMessage
}
type apkPlatformImage struct {
	ID     string `json:"Id"`
	Config struct {
		Env    []string
		Labels map[string]string
	}
}

func verifyAPKWorkerProductionProfile(raw []byte) error {
	var evidence apkPlatformEvidence
	if json.Unmarshal(raw, &evidence) != nil {
		return errors.New("invalid platform evidence")
	}
	var images []apkPlatformImage
	if json.Unmarshal(evidence.Image, &images) != nil || len(images) != 1 {
		return errors.New("invalid inspected image")
	}
	_, source, err := NativeBuildContext()
	if err != nil {
		return err
	}
	im := images[0]
	if im.Config.Labels["org.nelvi.native.v2-source"] != source || im.Config.Labels["org.nelvi.native.p2-source"] != source || im.Config.Labels["org.nelvi.version"] != evidence.Version {
		return errors.New("image is not the selected production source/release")
	}
	id := evidence.Instance
	name := "nelvi-native-runtime-v2-" + id
	got, err := VerifyNativeRuntimeWriter(string(evidence.Runtime), id, name, name, source, im.ID, "nelvi-native-control-v2-"+id, im.Config.Env, "nelvi-native-gateway-v2-"+id)
	if err != nil || got != evidence.Container {
		return errors.Join(errors.New("production runtime policy/identity mismatch"), err)
	}
	var rows []nativeInspect
	if json.Unmarshal(evidence.Runtime, &rows) != nil || len(rows) != 1 || !rows[0].State.Running || rows[0].State.Status != "running" || rows[0].State.Health.Status != "healthy" {
		return errors.New("runtime is not healthy")
	}
	return nil
}

func TestNativeAPKWorkerProductionProfileEvidence(t *testing.T) {
	_, source, err := NativeBuildContext()
	if err != nil {
		t.Fatal(err)
	}
	const id = "testhost"
	name := "nelvi-native-runtime-v2-" + id
	fixture := func() (nativeInspect, apkPlatformImage) {
		v := nativeContainerFixture()
		v.Name = "/" + name
		v.Config.Labels["org.nelvi.native.p2-source"] = source
		v.Config.Env = []string{"PATH=/usr/bin:/bin"}
		v.Mounts[0].Name = name
		v.Mounts = append(v.Mounts, engine.Mount{Type: "volume", Name: "nelvi-native-control-v2-" + id, Destination: "/run/nelvi-native-control", RW: true}, engine.Mount{Type: "volume", Name: "nelvi-native-gateway-v2-" + id, Destination: "/run/nelvi-native-gateway", RW: false})
		v.State.Running = true
		v.State.Status = "running"
		v.State.Health.Status = "healthy"
		v.HostConfig.RestartPolicy.Name = "unless-stopped"
		im := apkPlatformImage{ID: v.Image}
		im.Config.Env = v.Config.Env
		im.Config.Labels = map[string]string{"org.nelvi.native.p2-source": source, "org.nelvi.native.v2-source": source, "org.nelvi.version": "test-release"}
		return v, im
	}
	encode := func(v nativeInspect, im apkPlatformImage) []byte {
		r, _ := json.Marshal([]nativeInspect{v})
		i, _ := json.Marshal([]apkPlatformImage{im})
		b, _ := json.Marshal(apkPlatformEvidence{Instance: id, Container: v.ID, Version: "test-release", Runtime: r, Image: i})
		return b
	}
	v, im := fixture()
	if err = verifyAPKWorkerProductionProfile(encode(v, im)); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*nativeInspect, *apkPlatformImage){
		func(v *nativeInspect, im *apkPlatformImage) { v.HostConfig.Privileged = true },
		func(v *nativeInspect, im *apkPlatformImage) {
			v.HostConfig.SecurityOpt = []string{"seccomp=unconfined"}
		},
		func(v *nativeInspect, im *apkPlatformImage) {
			im.Config.Labels["org.nelvi.native.v2-source"] = strings.Repeat("f", 64)
		},
		func(v *nativeInspect, im *apkPlatformImage) { v.State.Health.Status = "unhealthy" },
		func(v *nativeInspect, im *apkPlatformImage) { v.Mounts[2].RW = true },
	} {
		v, im = fixture()
		change(&v, &im)
		if verifyAPKWorkerProductionProfile(encode(v, im)) == nil {
			t.Fatal("unsafe production profile accepted")
		}
	}
}

func TestPreDiskQuotaRetirementDoesNotAdmitOldWriter(t *testing.T) {
	v := nativeContainerFixture()
	v.HostConfig.Memory, v.HostConfig.NanoCpus, v.HostConfig.PidsLimit = 512<<20, 1000000000, 128
	v.State.Status = "running"
	v.State.Running = true
	v.HostConfig.RestartPolicy.Name = "unless-stopped"
	v.Mounts = append(v.Mounts, engine.Mount{Type: "volume", Name: "control", Destination: "/run/nelvi-native-control", RW: true})
	v.HostConfig.SecurityOpt = engine.SeccompOptions(sandbox.ManagerPreDiskQuotaSeccomp())
	v.HostConfig.DeviceCgroupRules = nil
	raw, _ := json.Marshal([]nativeInspect{v})
	if _, e := VerifyNativeRuntimeWriter(string(raw), "testhost", "v", "v", "source", v.Image, "control", v.Config.Env); e == nil {
		t.Fatal("old writer admitted as current")
	}
	if got, e := VerifyPreDiskQuotaNativeRuntimeRetirement(string(raw), "testhost", "v", "v", "source", v.Image, "control", v.Config.Env, true); e != nil || got != v.ID {
		t.Fatal(got, e)
	}
	v.HostConfig.Privileged = true
	raw, _ = json.Marshal([]nativeInspect{v})
	if _, e := VerifyPreDiskQuotaNativeRuntimeRetirement(string(raw), "testhost", "v", "v", "source", v.Image, "control", v.Config.Env, true); e == nil {
		t.Fatal("retired unsafe writer")
	}
}

func TestRuntimeParentResourceContract(t *testing.T) {
	v := nativeContainerFixture()
	if !runtimeParentResourcesUncapped(v) {
		t.Fatal("new parent policy rejected")
	}
	for _, change := range []func(*nativeInspect){func(v *nativeInspect) { v.HostConfig.Memory = 512 << 20 }, func(v *nativeInspect) { v.HostConfig.NanoCpus = 1000000000 }, func(v *nativeInspect) { v.HostConfig.PidsLimit = 128 }, func(v *nativeInspect) { v.HostConfig.CPUQuota = 50000 }, func(v *nativeInspect) { v.HostConfig.CpusetCpus = "0" }} {
		c := v
		change(&c)
		if runtimeParentResourcesUncapped(c) {
			t.Fatal("capped parent accepted")
		}
	}
	args := NativeRuntimeCandidateArgs("testhost", "v", "v", "source", v.Image, "control")
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "--memory ") || strings.Contains(joined, "--cpus ") || !strings.Contains(joined, "--pids-limit -1") {
		t.Fatal(args)
	}
	v.State.Status = "exited"
	v.HostConfig.RestartPolicy.Name = "unless-stopped"
	v.Config.Env = []string{"PATH=/bin"}
	v.Mounts = append(v.Mounts, engine.Mount{Type: "volume", Name: "control", Destination: "/run/nelvi-native-control", RW: true})
	v.HostConfig.Memory = 512 << 20
	v.HostConfig.NanoCpus = 1000000000
	v.HostConfig.PidsLimit = 128
	raw, _ := json.Marshal([]nativeInspect{v})
	if _, e := VerifyNativeRuntimeWriter(string(raw), "testhost", "v", "v", "source", v.Image, "control", v.Config.Env); e == nil {
		t.Fatal("old writer admitted as current")
	}
	if _, e := VerifyPreResourceNativeRuntimeRetirement(string(raw), "testhost", "v", "v", "source", v.Image, "control", v.Config.Env, true); e != nil {
		t.Fatal(e)
	}
	v.HostConfig.PidsLimit = 129
	raw, _ = json.Marshal([]nativeInspect{v})
	if _, e := VerifyPreResourceNativeRuntimeRetirement(string(raw), "testhost", "v", "v", "source", v.Image, "control", v.Config.Env, true); e == nil {
		t.Fatal("unexpected prior cap accepted")
	}
}

func TestPreDiskQuotaNativeRuntimeRelease(t *testing.T) {
	for _, release := range []string{"26.11.0.2611284", "26.11.0.26112813", "26.11.0.2611291", "26.11.0.26112912", "26.11.0.2611306", "26.12.0.2612011", "26.12.0.2612015"} {
		if !PreDiskQuotaNativeRuntimeRelease(release) {
			t.Fatalf("pre-quota release not recognized: %s", release)
		}
	}
	for _, release := range []string{"26.11.0.2611283", "26.11.0.26112814", "26.11.0.2611290", "26.11.0.2611307", "26.12.0.2612016", "26.12.0.26120120", "26.12.0.2612022", "26.12.0.26120101", "26.12.0.261201+1", "invalid"} {
		if PreDiskQuotaNativeRuntimeRelease(release) {
			t.Fatalf("unexpected pre-quota release: %s", release)
		}
	}
}

func TestNativeRuntimePolicyMismatchNamesFields(t *testing.T) {
	v := nativeContainerFixture()
	v.HostConfig.Memory = 512 << 20
	v.HostConfig.DeviceCgroupRules = nil
	v.HostConfig.SecurityOpt = engine.SeccompOptions(sandbox.ManagerPreDiskQuotaSeccomp())
	err := verifyNativeContainer(v, "testhost", "v", "v", "source")
	if err == nil || !strings.Contains(err.Error(), "devices,seccomp,parent-resources") {
		t.Fatalf("missing policy diagnostics: %v", err)
	}
}

func TestNativeCodecBuildContext(t *testing.T) {
	a, _, err := nativeBuildContext()
	if err != nil {
		t.Fatal(err)
	}
	r := tar.NewReader(bytes.NewReader(a))
	files := map[string]string{}
	for {
		h, e := r.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		raw, e := io.ReadAll(r)
		if e != nil {
			t.Fatal(e)
		}
		files[h.Name] = string(raw)
	}
	if strings.Contains(files["nms/opus_cgo_linux.go"], "#include <opus/opus.h>") {
		t.Fatal("Opus include must match its pkg-config Cflags")
	}
	for path, fragments := range map[string][]string{
		"graphics/build-codecs.sh":       {"--enable-static --disable-shared", "sha256sum -c", "libvpx.a", "libopus.a", "diff --version", "NWC_CODEC_BUILD_DIFFUTILS_REQUIRED"},
		"graphics/build-nwc.sh":          {"PKG_CONFIG_PATH=/build/nelvi-codecs", "readelf -d", "NWC_CODEC_STATIC_LINK_PASS", "NWC_BUILD_PROBE_NOT_EXECUTED", "NWC_BUILD_PROBE_%s_FAILED", "NWC_BUILD_PROBES_FAILED:%s", "[ -z \"$failed_probes\" ] || exit 1", "--variable=pcfiledir", "--modversion", "nelvi_xkb nelvi_gtk_test nelvi_nga nelvi_opus nelvi_vp8", "--- PASS: $name ("},
		"Dockerfile":                     {"FROM alpine:3.22 AS nwc-smoke", "COPY graphics/build-codecs.sh", "perl diffutils xz", "FROM alpine:3.22 AS nwc-codecs", "FROM nwc-codecs AS nwc-build", "--no-new-privs", "--self-test", "COPY --from=nwc-smoke /out/nelvi-nwc"},
		"nwc/gtk_probe_linux_test.go":    {"func TestManagedGTKCompatibility("},
		"nwc/keyboard_xkb_linux_test.go": {"func TestRealXKBLayoutsAndModifiers("},
		"nms/opus_cgo_linux_test.go":     {"func TestRealOpusEncoder("},
		"nms/opus_cgo_linux.go":          {"#cgo pkg-config: opus", "#include <opus.h>"},
		"ngs/motion_cgo_linux_test.go":   {"func TestRealVP8Encoder("},
		"nwc-runtime/main_linux.go":      {"smokeManagedBootstrap()", "common.NWCRegister", "common.NWCLaunch", "ProbeMotionEncoder()", "ProbeOpusEncoder()"},
	} {
		for _, fragment := range fragments {
			if !strings.Contains(files[path], fragment) {
				t.Fatal(path, fragment)
			}
		}
	}
}

func TestNativeRuntimeArtifactMountPolicy(t *testing.T) {
	for _, scenario := range []string{"valid", "missing", "writable", "foreign", "extra", "duplicate"} {
		t.Run(scenario, func(t *testing.T) {
			v := nativeContainerFixture()
			v.Mounts = append(v.Mounts, nativeRuntimeArtifactMounts("testhost", "")...)
			switch scenario {
			case "missing":
				v.Mounts = v.Mounts[:len(v.Mounts)-1]
			case "writable":
				v.Mounts[1].RW = true
			case "foreign":
				v.Mounts[1].Source = "/foreign"
			case "extra":
				v.Mounts = append(v.Mounts, engine.Mount{Type: "bind", Source: "/etc", Destination: "/foreign"})
			case "duplicate":
				v.Mounts = append(v.Mounts, v.Mounts[1])
			}
			err := verifyNativeContainerArtifactPolicy(v, "testhost", "v", "v", "source", false, nativeRuntimeArtifactMounts("testhost", ""))
			if (err == nil) != (scenario == "valid") {
				t.Fatal(scenario, err)
			}
		})
	}
}
