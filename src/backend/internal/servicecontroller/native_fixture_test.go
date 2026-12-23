package servicecontroller

import (
	"context"
	"encoding/json"
	"errors"
	"nelvi/internal/runtimeprovider"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const fixtureID = "session-0123456789abcdef01234567"
const fixtureImage = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

type nativeRunner struct {
	n                     *nativeInspection
	calls                 [][]string
	failStart, failResize bool
	count                 int
}

func (f *nativeRunner) Run(_ context.Context, _ string, a ...string) ([]byte, error) {
	f.calls = append(f.calls, a)
	switch a[0] {
	case "version":
		return []byte("28.0.1"), nil
	case "info":
		return []byte("engine|/var/lib/docker"), nil
	case "ps":
		if strings.Contains(strings.Join(a, " "), "name=") {
			if f.n == nil {
				return nil, nil
			}
			return []byte(f.n.ID), nil
		}
		return []byte(strings.Repeat(testServiceContainerID+"\n", f.count)), nil
	case "image":
		return []byte(`[{"Id":"` + fixtureImage + `","Config":{"Labels":{"org.nelvi.component":"native-runtime-fixture"}}}]`), nil
	case "create":
		n := &nativeInspection{ID: testServiceContainerID, Image: a[len(a)-1]}
		n.Config.Labels = map[string]string{}
		for i, v := range a {
			if i+1 >= len(a) {
				break
			}
			switch v {
			case "--name":
				n.Name = "/" + a[i+1]
			case "--label":
				p := strings.SplitN(a[i+1], "=", 2)
				n.Config.Labels[p[0]] = p[1]
			case "--user":
				n.Config.User = a[i+1]
			case "--network":
				n.HostConfig.NetworkMode = a[i+1]
			case "--read-only":
				n.HostConfig.ReadonlyRootfs = true
			case "--cap-drop":
				n.HostConfig.CapDrop = []string{a[i+1]}
			case "--security-opt":
				n.HostConfig.SecurityOpt = []string{a[i+1]}
			case "--entrypoint":
				n.Config.Entrypoint = []string{a[i+1]}
			case "--ipc":
				n.HostConfig.IpcMode = a[i+1]
			case "--cgroupns":
				n.HostConfig.CgroupnsMode = a[i+1]
			case "--tmpfs":
				p := strings.SplitN(a[i+1], ":", 2)
				n.HostConfig.Tmpfs = map[string]string{p[0]: p[1]}
			}
		}
		n.HostConfig.Memory = 1 << 30
		n.HostConfig.NanoCpus = 1000000000
		n.HostConfig.PidsLimit = 256
		f.n = n
		return []byte(n.ID), nil
	case "container":
		return json.Marshal([]*nativeInspection{f.n})
	case "start":
		if f.failStart {
			return nil, errors.New("failed start")
		}
		f.n.State.Running = true
		return nil, nil
	case "exec":
		if a[2] == "/usr/bin/test" {
			return nil, nil
		}
		if f.failResize {
			return []byte("800x600"), nil
		}
		return []byte(a[3] + "x" + a[4] + "\n"), nil
	case "pause":
		f.n.State.Paused = true
		return nil, nil
	case "unpause":
		f.n.State.Paused = false
		return nil, nil
	case "rm":
		f.n = nil
		return nil, nil
	}
	return nil, errors.New("unexpected docker operation")
}
func nativeTestController(t *testing.T) (*DockerController, *nativeRunner) {
	t.Helper()
	c := NewDockerController(Config{ExpectedDaemonID: "engine", RequireExpectedDaemon: true, NativeFixtureImageID: fixtureImage, CoreInstanceID: "instance", TempDir: t.TempDir()})
	f := &nativeRunner{}
	c.runner = f
	return c, f
}
func fixtureSession() runtimeprovider.Session {
	return runtimeprovider.Session{ID: fixtureID, RuntimeKind: "native-linux", AppID: nativeFixtureApp, State: runtimeprovider.SessionPending, OrganizationID: "org-1", UserID: "user-1", ProviderID: "provider-1"}
}
func TestNativeFixtureLifecycle(t *testing.T) {
	c, f := nativeTestController(t)
	ctx := context.Background()
	r, e := c.NativeFixtureCreate(ctx, fixtureSession())
	if e != nil || r.State != runtimeprovider.SessionRunning {
		t.Fatalf("create: %+v %v", r, e)
	}
	for _, call := range f.calls {
		if call[0] == "create" {
			cmd := strings.Join(call, " ")
			for _, want := range []string{"--pull=never", "--network none", "--read-only", "--cap-drop ALL", "--memory 1g", "--pids-limit 256", "--cpus 1"} {
				if !strings.Contains(cmd, want) {
					t.Fatal("missing " + want)
				}
			}
			for _, bad := range []string{"--privileged", "--publish", "--volume", "--device", "--mount"} {
				if strings.Contains(cmd, bad) {
					t.Fatal("unexpected " + bad)
				}
			}
		}
	}
	size := map[string]any{"width": 1280, "height": 720}
	resize := runtimeprovider.ActionRequest{Action: "resize", Payload: size}
	if _, e = c.NativeFixtureAction(ctx, fixtureID, resize); e != nil {
		t.Fatal(e)
	}
	f.failResize = true
	if _, e = c.NativeFixtureAction(ctx, fixtureID, resize); e == nil {
		t.Fatal("incorrect geometry accepted")
	}
	f.failResize = false
	for _, a := range []struct{ verb, state string }{{"suspend", runtimeprovider.SessionSuspended}, {"start", runtimeprovider.SessionRunning}, {"terminate", runtimeprovider.SessionTerminated}, {"terminate", runtimeprovider.SessionTerminated}} {
		r, e = c.NativeFixtureAction(ctx, fixtureID, runtimeprovider.ActionRequest{Action: a.verb})
		if e != nil || r.State != a.state {
			t.Fatalf("%s: %+v %v", a.verb, r, e)
		}
	}
	if f.n != nil {
		t.Fatal("container still exists")
	}
}
func TestNativeFixtureRejectsUnsafeInputsAndForeignIdentity(t *testing.T) {
	c, f := nativeTestController(t)
	ctx := context.Background()
	s := fixtureSession()
	s.AppID = "arbitrary/image"
	if _, e := c.NativeFixtureCreate(ctx, s); e == nil || len(f.calls) != 0 {
		t.Fatal("untrusted app accepted")
	}
	c.cfg.NativeFixtureImageID = ""
	if _, e := c.NativeFixtureCreate(ctx, fixtureSession()); e == nil || len(f.calls) != 0 {
		t.Fatal("disabled fixture accepted")
	}
	c.cfg.NativeFixtureImageID = fixtureImage
	f.count = 4
	if _, e := c.NativeFixtureCreate(ctx, fixtureSession()); e == nil {
		t.Fatal("quota bypassed")
	}
	f.count = 0
	if _, e := c.NativeFixtureCreate(ctx, fixtureSession()); e != nil {
		t.Fatal(e)
	}
	f.n.Config.Labels[coreInstanceLabel] = "foreign"
	if _, e := c.NativeFixtureAction(ctx, fixtureID, runtimeprovider.ActionRequest{Action: "terminate"}); e == nil || f.n == nil {
		t.Fatal("foreign container modified")
	}
}
func TestNativeFixtureFailedStartCleanup(t *testing.T) {
	c, f := nativeTestController(t)
	f.failStart = true
	if _, e := c.NativeFixtureCreate(context.Background(), fixtureSession()); e == nil || f.n != nil {
		t.Fatal("failed start not cleaned")
	}
}
func TestNativeFixtureControllerHTTP(t *testing.T) {
	c, _ := nativeTestController(t)
	token := strings.Repeat("s", 32)
	h, e := NewHTTPHandler(c, HTTPConfig{Token: token})
	if e != nil {
		t.Fatal(e)
	}
	server := httptest.NewServer(h)
	defer server.Close()
	resp, e := http.Post(server.URL+"/v1/native-fixture", "application/json", strings.NewReader("{}"))
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatal(resp.StatusCode)
	}
	client, e := NewClient(server.URL, token, nil)
	if e != nil {
		t.Fatal(e)
	}
	if r, e := client.NativeFixtureCreate(context.Background(), fixtureSession()); e != nil || r.State != runtimeprovider.SessionRunning {
		t.Fatalf("%+v %v", r, e)
	}
	if r, e := client.NativeFixtureAction(context.Background(), fixtureID, runtimeprovider.ActionRequest{Action: "attach"}); e != nil || r.State != runtimeprovider.SessionRunning || r.Attachment["transport"] != "rfb-websocket" {
		t.Fatalf("attach contract: %+v %v", r, e)
	}
	if _, e = client.NativeFixtureAction(context.Background(), fixtureID, runtimeprovider.ActionRequest{Action: "terminate"}); e != nil {
		t.Fatal(e)
	}
}

func TestNativeStreamLease(t *testing.T) {
	c, f := nativeTestController(t)
	if _, err := c.NativeFixtureCreate(context.Background(), fixtureSession()); err != nil {
		t.Fatal(err)
	}
	id, release, err := c.reserveNativeStream(context.Background(), fixtureID)
	if err != nil || id != f.n.ID {
		t.Fatalf("%s %v", id, err)
	}
	if _, _, err := c.reserveNativeStream(context.Background(), fixtureID); err == nil {
		t.Fatal("duplicate viewer allowed")
	}
	release()
	_, release, err = c.reserveNativeStream(context.Background(), fixtureID)
	if err != nil {
		t.Fatal(err)
	}
	release()
	f.n.State.Paused = true
	if _, _, err = c.reserveNativeStream(context.Background(), fixtureID); err == nil {
		t.Fatal("paused session allowed")
	}
	f.n.State.Paused = false
	f.n.Config.Labels[coreInstanceLabel] = "foreign"
	if _, _, err = c.reserveNativeStream(context.Background(), fixtureID); err == nil {
		t.Fatal("foreign session allowed")
	}
}

func TestNativeStatusObservesContainerWithoutChangingIt(t *testing.T) {
	c, f := nativeTestController(t)
	ctx := context.Background()
	if _, err := c.NativeFixtureCreate(ctx, fixtureSession()); err != nil {
		t.Fatal(err)
	}
	req := runtimeprovider.ActionRequest{Action: runtimeprovider.NativeSessionStatusAction}
	for _, tc := range []struct {
		running, paused bool
		state           string
	}{{true, false, runtimeprovider.SessionRunning}, {true, true, runtimeprovider.SessionSuspended}, {false, false, runtimeprovider.SessionFailed}} {
		f.n.State.Running, f.n.State.Paused = tc.running, tc.paused
		got, err := c.NativeFixtureAction(ctx, fixtureID, req)
		if err != nil || got.State != tc.state || f.n.State.Running != tc.running || f.n.State.Paused != tc.paused {
			t.Fatalf("%+v %v", got, err)
		}
	}
	f.n = nil
	got, err := c.NativeFixtureAction(ctx, fixtureID, req)
	if err != nil || got.State != runtimeprovider.SessionTerminated {
		t.Fatalf("%+v %v", got, err)
	}
}
