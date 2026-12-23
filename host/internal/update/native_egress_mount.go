package update

import (
	"context"
	"errors"
	"fmt"
	"nelvi.host/internal/engine"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
)

// Mount the stable parent, not the socket or the private directory, which the
// managed service replaces on restart. Never ask Docker to create the source.
const nativeEgressDir = "/run/nelvi-native-egress"
const nativeEgressMountKey = "nelvi-service-controller:" + nativeEgressDir
const nativeEgressMountIdentity = "bind||" + nativeEgressDir + "|false"
const nativeEgressOverlayTemplate = `services:
  nelvi-service-controller:
    environment:
      NELVI_NATIVE_EGRESS_MANAGED: "true"
      NELVI_NATIVE_EGRESS_CORE_URL: http://nelvi-core:8080
      NELVI_SERVICE_CONTROLLER_DOCKER_DAEMON_ID: "%s"
      NELVI_SERVICE_CONTROLLER_REQUIRE_DAEMON_ID: "true"
      NELVI_SERVICE_TOKEN: ${NELVI_SERVICE_TOKEN:?set NELVI_SERVICE_TOKEN}
      NELVI_NATIVE_IMAGE_APPROVALS: ${NELVI_NATIVE_IMAGE_APPROVALS:-}
    group_add: ["%d"]
    volumes:
      - type: bind
        source: /run/nelvi-native-egress
        target: /run/nelvi-native-egress
        read_only: true
        bind:
          create_host_path: false
`

func expectedEgressMount(m engine.Mount) bool {
	return expectedEgressMountAt(m, nativeEgressDir)
}
func expectedEgressMountAt(m engine.Mount, source string) bool {
	return m.Type == "bind" && m.Name == "" && m.Source == source && m.Destination == nativeEgressDir && !m.RW
}

// Every owned DinD instance has its own guard and stable read-only mount.
const dinDEgressGID uint32 = 65532

func planNativeEgressMount(ctx context.Context, cli engine.Client, mounts map[string]string) (bool, error) {
	if !strings.HasPrefix(cli.InnerContainer, "nelvi-dind-") {
		return false, errors.New("DIND_REQUIRES_INNER_ENGINE")
	}
	if old, exists := mounts[nativeEgressMountKey]; exists && old != nativeEgressMountIdentity {
		return false, errors.New("NATIVE_EGRESS_EXISTING_MOUNT_CHANGED")
	}
	return true, nil
}

func LocalNativeEgressEngine(ctx context.Context, cli engine.Client) (bool, error) {
	if runtime.GOOS != "linux" {
		return false, nil
	}
	// A host-local path must not be handed to a remote Docker context.
	endpoint := os.Getenv("DOCKER_HOST")
	if cli.Context != "" || endpoint == "" || os.Getenv("DOCKER_CONTEXT") != "" {
		name := cli.Context
		if name == "" {
			name = os.Getenv("DOCKER_CONTEXT")
		}
		args := []string{"context", "inspect", "--format", "{{.Endpoints.docker.Host}}"}
		if name != "" {
			args = append(args, name)
		}
		value, err := exec.CommandContext(ctx, "docker", args...).Output()
		if err != nil {
			return false, err
		}
		endpoint = strings.TrimSpace(string(value))
	}
	return endpoint == "unix:///var/run/docker.sock" || endpoint == "unix:///run/docker.sock", nil
}

func controllerMountCutover(j DurableJournal) (allowed, required bool) {
	phase := j.Phase
	switch phase {
	case ControllerActivated, CoreStarting, FrontendStarting, HandoverReady, CoreCompleted, Committed:
		return true, true
	case FilesActivated:
		return j.PendingStep == ControllerActivated, false
	default:
		return false, false
	}
}

// Fixed non-root transport group in the owned DinD image.
func nativeEgressGroup() (uint32, error) { return dinDEgressGID, nil }

var nativeEgressDaemonID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:_-]{4,249}$`)

func NativeEgressOverlay(gid uint32, daemonID string) (string, error) {
	if gid == 0 || gid > 999999999 || !nativeEgressDaemonID.MatchString(daemonID) {
		return "", errors.New("INVALID_NATIVE_EGRESS_OVERLAY_IDENTITY")
	}
	return fmt.Sprintf(nativeEgressOverlayTemplate, daemonID, gid), nil
}

// The installation image owns its guard directory and socket group.
func PlanNativeEgressInstall(ctx context.Context, cli engine.Client) (uint32, error) {
	return dinDEgressGID, nil
}
