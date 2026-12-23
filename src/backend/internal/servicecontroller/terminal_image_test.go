package servicecontroller

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type terminalImageInspectRunner struct {
	imageJSON string
	missing   bool
	commands  [][]string
}

func (r *terminalImageInspectRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	r.commands = append(r.commands, append([]string{}, args...))
	if len(args) != 3 || args[0] != "image" || args[1] != "inspect" {
		return nil, errors.New("a terminal request must never build or pull an image")
	}
	if r.missing {
		return nil, errors.New("image not found")
	}
	return []byte(r.imageJSON), nil
}

func TestTerminalImagePrebuiltOnly(t *testing.T) {
	version := "26.11.0.2611236"
	image := "nelvi-terminal-runtime:" + version
	id := "sha256:" + strings.Repeat("a", 64)
	valid := `[ {"Id":"` + id + `","Config":{"Labels":{"org.nelvi.version":"` + version + `","org.nelvi.component":"terminal-runtime"}}} ]`
	for _, tt := range []struct {
		name    string
		payload string
		missing bool
		wantErr string
	}{
		{"prebuilt", valid, false, ""},
		{"missing", "", true, "TERMINAL_RUNTIME_IMAGE_NOT_PREPARED"},
		{"wrong-version", strings.ReplaceAll(valid, version, "26.11.0.2611235"), false, "TERMINAL_RUNTIME_IMAGE_IDENTITY_INVALID"},
		{"wrong-component", strings.ReplaceAll(valid, "terminal-runtime", "service-controller"), false, "TERMINAL_RUNTIME_IMAGE_IDENTITY_INVALID"},
		{"malformed", "garbage", false, "TERMINAL_RUNTIME_IMAGE_IDENTITY_INVALID"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runner := &terminalImageInspectRunner{imageJSON: tt.payload, missing: tt.missing}
			c := &DockerController{cfg: Config{TerminalImageVersion: version}, runner: runner}
			result, err := c.terminalImage(context.Background())
			if tt.wantErr == "" && (err != nil || result != image) {
				t.Fatalf("prebuilt image rejected: %q %v", result, err)
			}
			if tt.wantErr != "" && (err == nil || err.Error() != tt.wantErr) {
				t.Fatalf("unexpected failure: %v", err)
			}
			if len(runner.commands) != 1 || strings.Join(runner.commands[0], " ") != "image inspect "+image {
				t.Fatalf("terminal attempted runtime work outside inspect: %v", runner.commands)
			}
		})
	}
}
