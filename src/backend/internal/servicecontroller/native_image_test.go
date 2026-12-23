package servicecontroller

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"nelvi/internal/nar"
	"nelvi/internal/runtimeprovider"
)

const nativeTestRef = "registry.example.org/apps/editor@sha256:" + "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

func installedTestSession() runtimeprovider.Session {
	s := fixtureSession()
	s.AppID = "org.example.editor"
	s.Native = &runtimeprovider.NativeAppBinding{BundleID: "org.example.editor", ArtifactSHA256: strings.Repeat("c", 64), AppInstanceID: "app-1", WindowID: "win-1", WindowType: "main", AuthSessionSHA256: strings.Repeat("d", 64), Spec: nar.NativeAppSpec{Image: nativeTestRef, CPUMilli: 750, MemoryMiB: 768, PIDs: 128, Network: "none", Persistence: "none"}}
	return s
}

type installedRunner struct {
	nativeRunner
	image                                 nativeImageInspection
	missing, badMount, lostCreateResponse bool
	startupPhase                          string
	profileName                           string
	profileLabels                         map[string]string
	profileReserved, badProfileDriver     bool
}

func (f *installedRunner) Run(ctx context.Context, dir string, a ...string) ([]byte, error) {
	if len(a) == 4 && a[0] == "exec" && a[2] == "/usr/local/bin/nelvi-native-rfb" && a[3] == "--probe" {
		f.calls = append(f.calls, a)
		phase := f.startupPhase
		if phase == "" {
			phase = "ready"
		}
		return []byte(phase + "\n"), nil
	}
	if a[0] == "ps" && strings.Contains(strings.Join(a, " "), "{{.Names}}") {
		if f.n == nil {
			return nil, nil
		}
		return []byte(strings.TrimPrefix(f.n.Name, "/")), nil
	}
	if len(a) > 1 && a[0] == "container" && a[1] == "stats" {
		return []byte(`{"CPUPerc":"0.25%","MemUsage":"32MiB / 768MiB","MemPerc":"4.17%","PIDs":"8"}`), nil
	}
	if a[0] == "volume" {
		f.calls = append(f.calls, a)
		if a[1] == "create" {
			if f.profileName == "" {
				f.profileName = a[3]
				f.profileLabels = map[string]string{}
				for i := 4; i+1 < len(a); i += 2 {
					p := strings.SplitN(a[i+1], "=", 2)
					f.profileLabels[p[0]] = p[1]
				}
			}
			return []byte(f.profileName), nil
		}
		if a[1] == "inspect" {
			if a[2] == "--format" {
				return json.Marshal(f.profileLabels)
			}
			driver := "local"
			if f.badProfileDriver {
				driver = "remote"
			}
			return json.Marshal([]map[string]any{{"Name": f.profileName, "Driver": driver, "Scope": "local", "Labels": f.profileLabels}})
		}
		return nil, errors.New("unexpected volume operation")
	}
	if a[0] == "ps" && strings.Contains(strings.Join(a, " "), "volume=") {
		f.calls = append(f.calls, a)
		if f.profileReserved || f.n != nil {
			return []byte(testServiceContainerID), nil
		}
		return nil, nil
	}
	if len(a) > 1 && a[0] == "image" && a[1] == "inspect" {
		f.calls = append(f.calls, a)
		if f.missing {
			return nil, errors.New("not present")
		}
		return json.Marshal([]nativeImageInspection{f.image})
	}
	raw, err := f.nativeRunner.Run(ctx, dir, a...)
	if a[0] == "create" && err == nil {
		f.n.HostConfig.Memory = 768 << 20
		f.n.HostConfig.MemorySwap = 768 << 20
		f.n.HostConfig.NanoCpus = 750000000
		f.n.HostConfig.PidsLimit = 128
		f.n.HostConfig.ShmSize = 128 << 20
		if name := f.n.Config.Labels[nativeProfileLabel]; name != "" {
			m, _ := json.Marshal(map[string]any{"Type": "volume", "Source": name, "Target": nativeProfilePath})
			f.n.HostConfig.Mounts = []json.RawMessage{m}
			f.n.Config.Env = []string{"NELVI_NATIVE_PROFILE=1"}
			f.n.Mounts = []nativeMountInspection{{Type: "volume", Destination: nativeProfilePath, Name: name, Driver: "local", RW: true}}
		}
		if f.badMount {
			f.n.Mounts = append(f.n.Mounts, nativeMountInspection{Type: "bind", Destination: "/host"})
		}
		if f.lostCreateResponse {
			return nil, errors.New("lost create response")
		}
	}
	return raw, err
}
func TestInstalledNativeReconcilesLostCreateResponse(t *testing.T) {
	c, f := installedTestController(t)
	f.lostCreateResponse = true
	if _, err := c.NativeFixtureCreate(context.Background(), installedTestSession()); err == nil || f.n != nil {
		t.Fatal("ambiguous create not reconciled")
	}
}
func installedTestController(t *testing.T) (*DockerController, *installedRunner) {
	t.Helper()
	c := NewDockerController(Config{ExpectedDaemonID: "engine", RequireExpectedDaemon: true, CoreInstanceID: "instance", TempDir: t.TempDir(), NativeImageApprovals: map[string]string{nativeTestRef: fixtureImage}})
	f := &installedRunner{}
	f.image.ID = fixtureImage
	f.image.RepoDigests = []string{nativeTestRef}
	f.image.OS = "linux"
	f.image.Architecture = "arm64"
	f.image.Config.Labels = map[string]string{componentLabel: nativeBaseComponent}
	f.image.Config.User = "65532:65532"
	f.image.Config.Entrypoint = []string{"/usr/local/bin/nelvi-native-start"}
	c.runner = f
	return c, f
}
func TestInstalledNativeOfflineLifecycle(t *testing.T) {
	c, f := installedTestController(t)
	ctx := context.Background()
	s := installedTestSession()
	r, err := c.NativeFixtureCreate(ctx, s)
	if err != nil || r.State != runtimeprovider.SessionStarting {
		t.Fatalf("create: %+v %v", r, err)
	}
	ready, err := c.NativeFixtureAction(ctx, s.ID, runtimeprovider.ActionRequest{Action: runtimeprovider.NativeStartupStatusAction, NativeSession: &s})
	if err != nil || ready.State != runtimeprovider.SessionRunning {
		t.Fatalf("readiness: %+v %v", ready, err)
	}
	var command []string
	for _, call := range f.calls {
		if call[0] == "create" {
			command = call
		}
	}
	if len(command) == 0 || command[len(command)-1] != fixtureImage {
		t.Fatal("not launched by approved image ID")
	}
	joined := strings.Join(command, " ")
	for _, want := range []string{"--pull=never", "--network none", "--read-only", "--cpus 0.750", "--memory 768m", "--memory-swap 768m", "--pids-limit 128", "--no-healthcheck", "--ipc private", "--cgroupns private"} {
		if !strings.Contains(joined, want) {
			t.Fatal("missing " + want)
		}
	}
	if f.n.Config.Labels[serviceIDLabel] != s.AppID || f.n.Config.Labels[nativeArtifactLabel] != s.Native.ArtifactSHA256 {
		t.Fatal("binding lost")
	}
	if _, err = c.NativeFixtureAction(ctx, s.ID, runtimeprovider.ActionRequest{Action: "resize", Payload: map[string]any{"width": 1024, "height": 768}}); err != nil {
		t.Fatal(err)
	}
	f.n.HostConfig.MemorySwap = 0
	if _, _, err = c.reserveNativeStream(ctx, s.ID); err == nil {
		t.Fatal("unsafe configuration accepted")
	}
	f.n.HostConfig.MemorySwap = 768 << 20
	id, release, err := c.reserveNativeStream(ctx, s.ID)
	if err != nil || id != f.n.ID {
		t.Fatal("stream rejected", err)
	}
	release()
	if _, err = c.NativeFixtureAction(ctx, s.ID, runtimeprovider.ActionRequest{Action: "terminate"}); err != nil || f.n != nil {
		t.Fatal("termination failed", err)
	}
}
func TestInstalledNativeRejectsUnapprovedOrUnsafeImage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*DockerController, *installedRunner, *runtimeprovider.Session)
	}{
		{"no approval", func(c *DockerController, _ *installedRunner, _ *runtimeprovider.Session) {
			c.cfg.NativeImageApprovals = nil
		}},
		{"wrong image ID", func(_ *DockerController, f *installedRunner, _ *runtimeprovider.Session) {
			f.image.ID = "sha256:" + strings.Repeat("e", 64)
		}},
		{"wrong digest", func(_ *DockerController, f *installedRunner, _ *runtimeprovider.Session) { f.image.RepoDigests = nil }},
		{"missing image", func(_ *DockerController, f *installedRunner, _ *runtimeprovider.Session) { f.missing = true }},
		{"wrong OS", func(_ *DockerController, f *installedRunner, _ *runtimeprovider.Session) { f.image.OS = "windows" }},
		{"image volumes", func(_ *DockerController, f *installedRunner, _ *runtimeprovider.Session) {
			f.image.Config.Volumes = map[string]any{"/data": nil}
		}},
		{"wrong entrypoint", func(_ *DockerController, f *installedRunner, _ *runtimeprovider.Session) {
			f.image.Config.Entrypoint = []string{"/bin/sh"}
		}},
		{"internet", func(_ *DockerController, _ *installedRunner, s *runtimeprovider.Session) {
			s.Native.Spec.Network = "public-internet"
		}},
		{"wrong daemon", func(c *DockerController, _ *installedRunner, _ *runtimeprovider.Session) {
			c.cfg.ExpectedDaemonID = "other"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, f := installedTestController(t)
			s := installedTestSession()
			tc.change(c, f, &s)
			if _, err := c.NativeFixtureCreate(context.Background(), s); err == nil {
				t.Fatal("unsafe request accepted")
			}
			for _, a := range f.calls {
				if a[0] == "create" || a[0] == "start" || a[0] == "pull" {
					t.Fatal("unsafe operation", a)
				}
			}
		})
	}
}
func TestInstalledNativeRejectsUnexpectedMountBeforeStart(t *testing.T) {
	c, f := installedTestController(t)
	f.badMount = true
	if _, err := c.NativeFixtureCreate(context.Background(), installedTestSession()); err == nil || f.n != nil {
		t.Fatal("unexpected mount not rejected and cleaned")
	}
	for _, a := range f.calls {
		if a[0] == "start" {
			t.Fatal("unsafe container started")
		}
	}
}
func TestNativeImageApprovals(t *testing.T) {
	raw, _ := json.Marshal(map[string]string{nativeTestRef: fixtureImage})
	p, err := ParseNativeImageApprovals(string(raw))
	if err != nil || p[nativeTestRef] != fixtureImage {
		t.Fatal(err)
	}
	for _, v := range []string{`{}`, `[]`, `{"registry.example.org/app:latest":"` + fixtureImage + `"}`, `{"` + nativeTestRef + `":"latest"}`} {
		if _, err = ParseNativeImageApprovals(v); err == nil {
			t.Fatal("invalid approvals accepted")
		}
	}
}

func TestInstalledNativeProfileLifecycle(t *testing.T) {
	c, f := installedTestController(t)
	s := installedTestSession()
	s.Native.Spec.Persistence = "user-profile"
	ctx := context.Background()
	if _, err := c.NativeFixtureCreate(ctx, s); err != nil {
		t.Fatal(err)
	}
	name := c.nativeProfileName(s.OrganizationID, s.UserID, s.AppID)
	if f.profileName != name || f.n.Config.Labels[nativeProfileLabel] != name {
		t.Fatal("profile not bound")
	}
	if c.nativeProfileName("other", s.UserID, s.AppID) == name || c.nativeProfileName(s.OrganizationID, "other", s.AppID) == name || c.nativeProfileName(s.OrganizationID, s.UserID, "other") == name {
		t.Fatal("profile not isolated")
	}
	s2 := s
	s2.ID = "session-1123456789abcdef01234567"
	// Fake runner models existing writer via the volume filter; test helper directly
	// since its name lookup simulates one container only.
	if _, err := c.prepareNativeProfile(ctx, s.OrganizationID, s.UserID, s.AppID); err == nil {
		t.Fatal("second writer accepted")
	}
	f.n.Mounts[0].RW = false
	if _, _, err := c.reserveNativeStream(ctx, s.ID); err == nil {
		t.Fatal("invalid mount admitted")
	}
	c.cfg.NativeImageApprovals = nil
	if _, err := c.NativeFixtureAction(ctx, s.ID, runtimeprovider.ActionRequest{Action: "terminate"}); err != nil || f.n != nil {
		t.Fatal("cleanup after revocation failed", err)
	}
	if f.profileName != name {
		t.Fatal("profile removed")
	}
	c.cfg.NativeImageApprovals = map[string]string{nativeTestRef: fixtureImage}
	if _, err := c.NativeFixtureCreate(ctx, s2); err != nil {
		t.Fatal("profile reopen", err)
	}
	if f.n.Config.Labels[nativeProfileLabel] != name {
		t.Fatal("new session lost profile identity")
	}
	for _, a := range f.calls {
		if a[0] == "volume" && a[1] == "rm" {
			t.Fatal("volume deleted")
		}
	}
}

func TestInstalledNativeProfileRejectsForeignVolumeAndWriter(t *testing.T) {
	for _, mode := range []string{"writer", "foreign", "driver"} {
		t.Run(mode, func(t *testing.T) {
			c, f := installedTestController(t)
			s := installedTestSession()
			s.Native.Spec.Persistence = "user-profile"
			switch mode {
			case "writer":
				f.profileReserved = true
			case "foreign":
				f.profileName = c.nativeProfileName(s.OrganizationID, s.UserID, s.AppID)
				f.profileLabels = map[string]string{userIDLabel: "other"}
			case "driver":
				f.badProfileDriver = true
			}
			if _, err := c.NativeFixtureCreate(context.Background(), s); err == nil {
				t.Fatal("unsafe profile accepted")
			}
			for _, a := range f.calls {
				if a[0] == "create" || a[0] == "start" {
					t.Fatal("unsafe launch", a)
				}
			}
		})
	}
}

func TestInstalledNativeResourceObservationAndInventory(t *testing.T) {
	c, f := installedTestController(t)
	ctx := context.Background()
	s := installedTestSession()
	if _, e := c.NativeFixtureCreate(ctx, s); e != nil {
		t.Fatal(e)
	}
	reply, e := c.NativeFixtureAction(ctx, s.ID, runtimeprovider.ActionRequest{Action: runtimeprovider.NativeResourceMetricsAction})
	if e != nil || reply.ResourceObservation == nil || !reply.ResourceObservation.Available || reply.ResourceObservation.Metrics == nil || reply.ResourceObservation.Metrics.PIDs != "8" {
		t.Fatalf("observation: %+v %v", reply, e)
	}
	rows, e := c.NativeInventory(ctx)
	if e != nil || len(rows) != 1 || rows[0].SessionID != s.ID || rows[0].ArtifactSHA256 != s.Native.ArtifactSHA256 {
		t.Fatalf("inventory: %+v %v", rows, e)
	}
	f.n.Config.Labels[coreInstanceLabel] = "other-instance"
	if _, e = c.NativeInventory(ctx); e == nil {
		t.Fatal("foreign container accepted")
	}
}
