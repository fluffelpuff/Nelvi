package update

import (
	"context"
	"errors"
	"os/exec"
	"strings"

	"nelvi.host/internal/engine"
)

// DeploymentComposeOptions contains only the operation-specific inputs to the
// shared managed Compose graph. Callers retain their own journal authority.
type DeploymentComposeOptions struct {
	Instance, Project, Release, Authorization string
	Overlay                                   string
	ComposeEnabled                            bool
	ControllerImage, FrontendImage            string
}

// DeploymentComposeCommand constructs the same inner-engine Compose invocation
// for first installation, recovery and update. The graph always comes from the
// verified release; the instance environment and runtime mounts never come
// from the host working directory. Callers own the timeout and error handling.
func DeploymentComposeCommand(ctx context.Context, cli engine.Client, o DeploymentComposeOptions, operation ...string) (*exec.Cmd, error) {
	if _, err := dindRuntimeDirectory(o.Instance, o.Release); err != nil {
		return nil, err
	}
	if cli.InnerContainer != "nelvi-dind-"+o.Instance {
		return nil, errors.New("DIND_REQUIRES_INNER_ENGINE")
	}
	root := dinDReleaseBase + "/" + o.Release + "/" + deploymentDir
	instance := "/opt/nelvi/host/instances/" + o.Instance
	args := []string{"exec"}
	if o.Overlay != "" {
		args = append(args, "-i")
	}
	args = append(args, "-w", root,
		"-e", "NELVI_INSTANCE_ID="+o.Instance,
		"-e", "NELVI_VERSION="+o.Release,
		"-e", "NELVI_BUILD_AUTHORIZATION="+o.Authorization,
		"-e", "NELVI_FRONTEND_BIND=0.0.0.0",
		"-e", "NELVI_COMPOSE_BIND=0.0.0.0")
	if o.ControllerImage != "" {
		args = append(args, "-e", "NELVI_SERVICE_CONTROLLER_IMAGE="+o.ControllerImage)
	}
	if o.FrontendImage != "" {
		args = append(args, "-e", "NELVI_FRONTEND_RUNTIME_IMAGE="+o.FrontendImage)
	}
	args = append(args, cli.InnerContainer, "docker", "compose", "--project-name", o.Project,
		"--env-file", instance+"/config/deployment.env", "--env-file", instance+"/runtime/runtime-host.env",
		"-f", root+"/compose.yml", "-f", root+"/compose.host-runtime.yml")
	if o.Overlay != "" {
		args = append(args, "-f", "-")
	}
	if o.ComposeEnabled {
		args = append(args, "--profile", "compose")
	}
	args = append(args, operation...)
	if cli.Context != "" {
		args = append([]string{"--context", cli.Context}, args...)
	}
	cmd := exec.CommandContext(ctx, "docker", args...)
	engine.InheritLifecycleLock(ctx, cmd)
	cmd.Dir = cli.WorkDir
	if o.Overlay != "" {
		cmd.Stdin = strings.NewReader(o.Overlay)
	}
	return cmd, nil
}
