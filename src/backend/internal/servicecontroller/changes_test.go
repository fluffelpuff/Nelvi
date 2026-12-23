package servicecontroller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

type eventFakeRunner struct {
	fakeRunner
	line string
	args []string
}

func (r *eventFakeRunner) NextEvents(_ context.Context, _ time.Duration, args ...string) (string, error) {
	r.args = args
	return r.line, nil
}

func TestWaitForChangeCursorContract(t *testing.T) {
	runner := &eventFakeRunner{}
	controller := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, runner)
	first, err := controller.WaitForChange(context.Background(), "")
	if err != nil || !first.Changed || first.Cursor == "" || runner.args != nil {
		t.Fatalf("first call must request a full listing without waiting: %#v %v", first, err)
	}
	quiet, err := controller.WaitForChange(context.Background(), "5000000001")
	if err != nil || quiet.Changed || quiet.Cursor != "5000000001" {
		t.Fatalf("quiet period must keep the cursor: %#v %v", quiet, err)
	}
	if !slices.Contains(runner.args, "5.000000001") || !slices.Contains(runner.args, "event=disconnect") {
		t.Fatalf("unexpected event arguments: %v", runner.args)
	}
	runner.line = "6000000000"
	changed, err := controller.WaitForChange(context.Background(), "5000000001")
	if err != nil || !changed.Changed || changed.Cursor != "6000000001" {
		t.Fatalf("event must advance the cursor: %#v %v", changed, err)
	}
	if _, err := controller.WaitForChange(context.Background(), "--since=0"); err == nil {
		t.Fatal("invalid cursor accepted")
	}
}

func TestExecRunnerNextEvents(t *testing.T) {
	dir := t.TempDir()
	stream := func(script string, ctx context.Context) (string, error) {
		binary := filepath.Join(dir, "docker")
		if err := os.WriteFile(binary, []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		return execRunner{binary: binary, configDir: filepath.Join(dir, "config")}.NextEvents(ctx, 100*time.Millisecond, "events")
	}
	if last, err := stream("echo 1; echo 2; exec sleep 30", context.Background()); err != nil || last != "2" {
		t.Fatalf("burst was not collected: %q %v", last, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if last, err := stream("exec sleep 30", ctx); err != nil || last != "" {
		t.Fatalf("quiet stream must end with the context: %q %v", last, err)
	}
	if _, err := stream("echo no daemon >&2; exit 1", context.Background()); err == nil {
		t.Fatal("broken event stream was reported as quiet")
	}
}

func TestChangesRouteRequiresControllerToken(t *testing.T) {
	token := "0123456789abcdef0123456789abcdef"
	handler, err := NewHTTPHandler(NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, &eventFakeRunner{}), HTTPConfig{Token: token})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	response, err := http.Get(server.URL + "/v1/service-changes")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated change request returned %d", response.StatusCode)
	}
	client, err := NewClient(server.URL, token, nil)
	if err != nil {
		t.Fatal(err)
	}
	if notice, err := client.WaitForChange(context.Background(), ""); err != nil || !notice.Changed {
		t.Fatalf("authorized change request failed: %#v %v", notice, err)
	}
}
