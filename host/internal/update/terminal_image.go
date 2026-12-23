package update

import (
	"context"
	"encoding/json"
	"errors"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"path/filepath"
	"strings"
)

// A terminal runtime is a separately sandboxed, release-owned image. Its
// preparation uses the same verified inner build path as the controller.
// No browser operation can build it.
func inspectTerminalImage(ctx context.Context, cli engine.Client, target string) (string, error) {
	return inspectTerminalImageWith(ctx, cli.Run, target)
}
func inspectTerminalImageWith(ctx context.Context, run func(context.Context, ...string) (string, error), target string) (string, error) {
	if !releaseRe.MatchString(target) {
		return "", errors.New("INVALID_TERMINAL_RUNTIME_RELEASE")
	}
	out, err := run(ctx, "image", "inspect", "nelvi-terminal-runtime:"+target)
	if err != nil {
		return "", err
	}
	var images []struct {
		ID     string `json:"Id"`
		Config struct {
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
	}
	if err := json.Unmarshal([]byte(out), &images); err != nil || len(images) != 1 ||
		!dockerImageDigest.MatchString(images[0].ID) ||
		images[0].Config.Labels["org.nelvi.version"] != target ||
		images[0].Config.Labels["org.nelvi.component"] != "terminal-runtime" {
		return "", errors.New("TERMINAL_RUNTIME_IMAGE_VERSION_OR_IDENTITY_INVALID")
	}
	return images[0].ID, nil
}

func validSourceForTerminal(root, target string) bool {
	if !validControllerProof("sha256:"+strings.Repeat("0", 64), root, target) {
		return false
	}
	for _, p := range []string{"docker/terminal-runtime/Dockerfile", "docker/terminal-runtime/bashrc", "src/backend/go.mod", "src/backend/cmd/nelvi-terminal-agent/main.go"} {
		if _, err := hostpath.SafeFile(filepath.Join(root, p)); err != nil {
			return false
		}
	}
	return true
}

// PrepareTerminalImage is also invoked by first-install after its verified
// immutable deployment copy has been published inside the DinD daemon.
func PrepareTerminalImage(ctx context.Context, root, home, target, architecture string, cli engine.Client) (string, error) {
	if cli.InnerContainer == "" {
		return "", errors.New("DIND_REQUIRES_INNER_ENGINE")
	}
	if !validSourceForTerminal(root, target) || (architecture != "amd64" && architecture != "arm64") {
		return "", errors.New("TERMINAL_RUNTIME_SOURCE_NOT_VERIFIED")
	}
	if err := buildManagedReleaseImage(ctx, root, home, target, architecture, cli, "nelvi-terminal-runtime", "docker/terminal-runtime/Dockerfile", "TERMINAL_RUNTIME"); err != nil {
		return "", err
	}
	return inspectTerminalImage(ctx, cli, target)
}

// VerifyTerminalController checks the applied component selection on the owned
// controller, and confirms that disabling did not leave session containers.
func VerifyTerminalController(ctx context.Context, cli engine.Client, id, instance, release string, disabled bool) error {
	row, err := cli.Inspect(ctx, id)
	if err != nil {
		return err
	}
	if row.ID != id || !row.State.Running || cli.InnerContainer != "nelvi-dind-"+instance || row.Config.Labels["org.nelvi.instance"] != instance || row.Config.Labels["org.nelvi.managed"] != "true" || row.Config.Labels["org.nelvi.component"] != "service-controller" {
		return errors.New("TERMINAL_CONTROLLER_IDENTITY_MISMATCH")
	}
	count := 0
	for _, line := range row.Config.Env {
		k, v, ok := strings.Cut(line, "=")
		if ok && k == "NELVI_TERMINAL_RUNTIME_DISABLED" {
			count++
			if v != map[bool]string{true: "true", false: "false"}[disabled] {
				return errors.New("TERMINAL_CONTROLLER_CONFIGURATION_MISMATCH")
			}
		}
	}
	// An older enabled controller has no selection flag. Disabled always
	// requires an explicit positive proof, never an inferred absence.
	if count > 1 || (disabled && count != 1) {
		return errors.New("TERMINAL_CONTROLLER_CONFIGURATION_MISSING")
	}
	if !disabled {
		_, err = inspectTerminalImage(ctx, cli, release)
		return err
	}
	ids, err := cli.Run(ctx, "ps", "-aq", "--filter", "label=org.nelvi.managed=true", "--filter", "label=org.nelvi.instance="+instance, "--filter", "label=org.nelvi.component=terminal-session")
	if err != nil {
		return err
	}
	if strings.TrimSpace(ids) != "" {
		return errors.New("DISABLED_TERMINAL_SESSIONS_REMAIN")
	}
	return nil
}
