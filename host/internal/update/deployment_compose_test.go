package update

import (
	"context"
	"io"
	"reflect"
	"testing"

	"nelvi.host/internal/engine"
)

func TestDeploymentComposeCommand(t *testing.T) {
	cli := engine.Client{Context: "selected", InnerContainer: "nelvi-dind-test", WorkDir: t.TempDir()}
	base := DeploymentComposeOptions{Instance: "test", Project: "nelvi-test", Release: "26.12.0.2612103-dev", Authorization: "fixture"}
	root := "/opt/nelvi/host/shared/releases/" + base.Release + "/deployment"
	instance := "/opt/nelvi/host/instances/test"
	for _, tc := range []struct {
		name, overlay, controller, frontend string
		profile                             bool
		operation                           []string
	}{
		{name: "first-install", overlay: "services: {}\n", profile: true, operation: []string{"up", "--no-start", "--no-build", "--no-recreate"}},
		{name: "controller-update", overlay: "services: {}\n", controller: ControllerRuntimeTag, operation: []string{"up", "-d", "--no-deps", "--no-build", "--pull", "never", "nelvi-service-controller"}},
		{name: "component-reconfigure", frontend: "frontend-fixture", operation: []string{"up", "--no-start", "--no-deps", "--no-build", "--pull", "never", "nelvi-compose"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := base
			o.Overlay, o.ControllerImage, o.FrontendImage, o.ComposeEnabled = tc.overlay, tc.controller, tc.frontend, tc.profile
			cmd, err := DeploymentComposeCommand(context.Background(), cli, o, tc.operation...)
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"docker", "--context", "selected", "exec"}
			if tc.overlay != "" {
				want = append(want, "-i")
			}
			want = append(want, "-w", root, "-e", "NELVI_INSTANCE_ID=test", "-e", "NELVI_VERSION="+base.Release, "-e", "NELVI_BUILD_AUTHORIZATION=fixture", "-e", "NELVI_FRONTEND_BIND=0.0.0.0", "-e", "NELVI_COMPOSE_BIND=0.0.0.0")
			if tc.controller != "" {
				want = append(want, "-e", "NELVI_SERVICE_CONTROLLER_IMAGE="+tc.controller)
			}
			if tc.frontend != "" {
				want = append(want, "-e", "NELVI_FRONTEND_RUNTIME_IMAGE="+tc.frontend)
			}
			want = append(want, cli.InnerContainer, "docker", "compose", "--project-name", base.Project, "--env-file", instance+"/config/deployment.env", "--env-file", instance+"/runtime/runtime-host.env", "-f", root+"/compose.yml", "-f", root+"/compose.host-runtime.yml")
			if tc.overlay != "" {
				want = append(want, "-f", "-")
				raw, err := io.ReadAll(cmd.Stdin)
				if err != nil || string(raw) != tc.overlay {
					t.Fatalf("overlay: %q, %v", raw, err)
				}
			} else if cmd.Stdin != nil {
				t.Fatal("unexpected stdin")
			}
			if tc.profile {
				want = append(want, "--profile", "compose")
			}
			want = append(want, tc.operation...)
			if !reflect.DeepEqual(cmd.Args, want) || cmd.Dir != cli.WorkDir {
				t.Fatalf("unexpected invocation: %v", cmd.Args)
			}
		})
	}
	for _, inner := range []string{"", "nelvi-dind-other"} {
		foreign := cli
		foreign.InnerContainer = inner
		if _, err := DeploymentComposeCommand(context.Background(), foreign, base, "up"); err == nil {
			t.Fatal("foreign or absent inner engine accepted")
		}
	}
	base.Release = "../foreign"
	if _, err := DeploymentComposeCommand(context.Background(), cli, base, "up"); err == nil {
		t.Fatal("invalid release accepted")
	}
}
