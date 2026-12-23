package update

import (
	"context"
	"errors"
	"fmt"
	"nelvi.host/internal/engine"
	"strings"
	"time"
)

// The existing launch/journal plan pins the system writers, all their volume
// consumers and the inner daemon. Never infer a new writer from a name alone.
func nativeV2PlanFor(t NativeV2Topology) NativeV2MountPlan {
	return NativeV2MountPlan{ControlVolume: t.ControlVolume, GatewayVolume: t.GatewayVolume, Staged: &t}
}

func nativeV2WritersRunning(ctx context.Context, cli engine.Client, t *NativeV2Topology, running bool) (bool, error) {
	if t == nil {
		return true, nil
	}
	if t.Disabled {
		if running {
			return false, nil
		}
		err := verifyNativeV2MountWriters(func(args ...string) (string, error) { return cli.Run(ctx, args...) }, nativeV2PlanFor(*t))
		return err == nil, err
	}
	for _, id := range []string{t.RuntimeContainer, t.GatewayContainer} {
		row, err := cli.Inspect(ctx, id)
		if err != nil {
			return false, err
		}
		if row.ID != id {
			return false, errors.New("NATIVE_V2_WRITER_ID_CHANGED")
		}
		if row.State.Running != running {
			return false, nil
		}
		if running && (row.State.Status != "running" || row.State.Restarting || (id == t.RuntimeContainer && row.State.Health.Status != "healthy")) {
			return false, nil
		}
		if running {
			index := 0
			if id == t.GatewayContainer {
				index = 1
			}
			if artifact := t.Candidates.Images[index].ArtifactSHA256; artifact != "" {
				if err := verifyNativeWriterExecutable(ctx, cli, id, t.Candidates.Release, artifact, index == 0); err != nil {
					return false, err
				}
			}
		}
		if !running && row.State.Status != "created" && row.State.Status != "exited" {
			return false, nil
		}
	}
	return true, nil
}

// ActivateNativeV2Writers is shared by fresh install and journaled update.
// Caller has already verified the install identity or durable maintenance
// intent. Start gateway first, then manager; shutdown reverses that order.
func ActivateNativeV2Writers(ctx context.Context, cli engine.Client, t NativeV2Topology, controller engine.ContainerEvidence, start bool) error {
	return activateNativeV2Writers(ctx, cli, t, controller, start, false)
}

// ResumeInstallNativeWriters reuses the same idempotent transition after the
// install journal sealed writer activation. Only the controller replacement
// step may have no controller; no new writer or volume is ever adopted.
func ResumeInstallNativeWriters(ctx context.Context, cli engine.Client, t NativeV2Topology, controller engine.ContainerEvidence, allowMissing bool) error {
	return activateNativeV2Writers(ctx, cli, t, controller, true, allowMissing)
}

func activateNativeV2Writers(ctx context.Context, cli engine.Client, t NativeV2Topology, controller engine.ContainerEvidence, start, allowMissing bool) error {
	p := nativeV2PlanFor(t)
	if !t.Active || t.Disabled {
		return errors.New("NATIVE_V2_ACTIVATION_NOT_SELECTED")
	}
	if controller.ID == "" && (!allowMissing || !start) {
		return errors.New("NATIVE_V2_CONTROLLER_MISSING")
	}
	// Re-check the controller (or its journal-authorized absence) and exact
	// volume consumers before each transition, including recovery after a
	// stopped carrier. A stopped writer is not evidence of a changed identity.
	check := func() error {
		if controller.ID == "" {
			rows, e := cli.Project(ctx, "nelvi-"+t.Candidates.Instance)
			if e != nil {
				return e
			}
			for _, row := range rows {
				if row.Config.Labels["com.docker.compose.service"] == "nelvi-service-controller" || row.Config.Labels["org.nelvi.component"] == "service-controller" {
					return errors.New("NATIVE_V2_CONTROLLER_CHANGED")
				}
			}
			return verifyNativeV2ControllerVolumes(ctx, cli, t.Candidates.Instance, t.Candidates.DaemonID, p, controller, false)
		}
		actual, e := cli.Inspect(ctx, controller.ID)
		if e != nil || actual.ID != controller.ID || actual.Config.Labels["org.nelvi.instance"] != t.Candidates.Instance || actual.Config.Labels["org.nelvi.component"] != "service-controller" || actual.Config.Labels["org.nelvi.managed"] != "true" || actual.Config.Labels["com.docker.compose.service"] != "nelvi-service-controller" || actual.Image != controller.ImageID || actual.Config.Image != controller.Image {
			return errors.New("NATIVE_V2_CONTROLLER_CHANGED")
		}
		controller.Mounts = actual.Mounts
		return verifyNativeV2InstalledMounts(ctx, cli, t.Candidates.Instance, t.Candidates.DaemonID, p, controller)
	}
	order := []string{t.RuntimeContainer, t.GatewayContainer}
	if start {
		order[0], order[1] = order[1], order[0]
	}
	for _, id := range order {
		if err := check(); err != nil {
			return err
		}
		row, err := cli.Inspect(ctx, id)
		if err != nil || row.ID != id {
			return errors.New("NATIVE_V2_WRITER_CHANGED")
		}
		if row.State.Running != start {
			args := []string{"start", id}
			if !start {
				args = []string{"stop", "--time", "45", id}
			}
			op := cli
			op.Timeout = 90 * time.Second
			if _, err = op.Run(ctx, args...); err != nil {
				return fmt.Errorf("NATIVE_V2_WRITER_TRANSITION: %w", err)
			}
		}
		if start {
			index := 0
			if id == t.GatewayContainer {
				index = 1
			}
			artifact := t.Candidates.Images[index].ArtifactSHA256
			if err := waitNativeV2Writer(ctx, cli, id, id == t.RuntimeContainer, t.Candidates.Release, artifact); err != nil {
				return err
			}
		}
		if err := check(); err != nil {
			return err
		}
		row, err = cli.Inspect(ctx, id)
		if err != nil || row.ID != id || row.State.Running != start || (start && (row.State.Status != "running" || row.State.Restarting || (id == t.RuntimeContainer && row.State.Health.Status != "healthy"))) || (!start && row.State.Status != "created" && row.State.Status != "exited") {
			return errors.New("NATIVE_V2_WRITER_TRANSITION_UNVERIFIED")
		}
	}
	return nil
}

func verifyNativeGatewayExecutable(ctx context.Context, cli engine.Client, id, release, digest string) error {
	_, err := cli.Run(ctx, "exec", id, "/usr/local/bin/nelvi-native-gateway-start", "verify", release, digest)
	if err != nil {
		return fmt.Errorf("NATIVE_GATEWAY_RELEASE_EXECUTABLE_UNVERIFIED: %w", err)
	}
	return nil
}

func verifyNativeWriterExecutable(ctx context.Context, cli engine.Client, id, release, digest string, manager bool) error {
	if !manager {
		return verifyNativeGatewayExecutable(ctx, cli, id, release, digest)
	}
	_, err := cli.Run(ctx, "exec", id, "/bin/bash", "/usr/local/bin/nelvi-native-system-start", "verify", release, digest)
	if err != nil {
		return fmt.Errorf("NATIVE_RUNTIME_RELEASE_EXECUTABLES_UNVERIFIED: %w", err)
	}
	return nil
}

// Container start is not application readiness. The manager publishes its
// existing health marker only after delegation, ledger and provider control.
// Never mistake Docker's restarting state for a successful activation.
func waitNativeV2Writer(ctx context.Context, cli engine.Client, id string, manager bool, release, artifact string) error {
	deadline := time.NewTimer(90 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		row, e := cli.Inspect(ctx, id)
		if e != nil || row.ID != id {
			return errors.New("NATIVE_V2_WRITER_ID_CHANGED")
		}
		if row.State.Restarting || row.State.Status == "restarting" || !row.State.Running {
			if manager {
				if logs, e := nativeV2WriterLogs(ctx, cli, id); e == nil {
					if nativeV2CgroupRepairable(row, logs) {
						return errors.New("NATIVE_V2_MANAGER_CGROUP_MOUNT_BUSY")
					}
					if nativeV2PropagationRepairable(row, logs) {
						return errors.New("NATIVE_V2_MANAGER_WORKSPACE_PARENT_PROPAGATION")
					}
				}
			}
			return errors.New("NATIVE_V2_WRITER_EXITED_OR_RESTARTING")
		}
		if row.State.Status == "running" && (!manager || row.State.Health.Status == "healthy") {
			if artifact == "" || verifyNativeWriterExecutable(ctx, cli, id, release, artifact, manager) == nil {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("NATIVE_V2_WRITER_HEALTH_TIMEOUT")
		case <-ticker.C:
		}
	}
}

// The private controller endpoint verifies both actual socket transports and
// the existing signed repository policy/inventory. No new session is created.
func WaitNativeV2Controller(ctx context.Context, cli engine.Client, controllerID string, registered ...bool) error {
	endpoint := "native-readyz"
	if len(registered) > 0 && registered[0] {
		endpoint = "native-registeredz"
	}
	if !nativeV2FullID.MatchString(controllerID) {
		return errors.New("NATIVE_V2_CONTROLLER_ID_INVALID")
	}
	deadline := time.NewTimer(2 * time.Minute)
	defer deadline.Stop()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		op := cli
		op.Timeout = 45 * time.Second
		if _, err := op.Run(ctx, "exec", controllerID, "wget", "-q", "-O", "/dev/null", "http://127.0.0.1:8091/"+endpoint); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("NATIVE_V2_CONTROLLER_NOT_READY")
		case <-ticker.C:
		}
	}
}

// VerifyNativeControllerDisabled confirms the shared controller cannot register
// the Native provider. Its other service-controller functions remain available.
func VerifyNativeControllerDisabled(ctx context.Context, cli engine.Client, id string) error {
	return verifyNativeControllerDisabled(ctx, cli, id, true)
}

func verifyNativeControllerDisabled(ctx context.Context, cli engine.Client, id string, running bool) error {
	row, err := cli.Inspect(ctx, id)
	if err != nil || row.ID != id || (running && !row.State.Running) || row.Config.Labels["org.nelvi.managed"] != "true" || row.Config.Labels["org.nelvi.component"] != "service-controller" || cli.InnerContainer != "nelvi-dind-"+row.Config.Labels["org.nelvi.instance"] {
		return errors.New("NATIVE_DISABLED_CONTROLLER_UNVERIFIED")
	}
	seen := map[string]bool{}
	for _, env := range row.Config.Env {
		k, v, ok := strings.Cut(env, "=")
		if !ok {
			continue
		}
		switch k {
		case "NELVI_NATIVE_EGRESS_MANAGED", "NELVI_NATIVE_IMAGE_PROVIDER":
			if seen[k] || v != "false" {
				return errors.New("NATIVE_DISABLED_PROVIDER_ENABLED")
			}
			seen[k] = true
		case "NELVI_NATIVE_V2_RUNTIME_CONTAINER", "NELVI_NATIVE_V2_GATEWAY_CONTAINER", "NELVI_NATIVE_V2_RUNTIME_IMAGE", "NELVI_NATIVE_V2_GATEWAY_IMAGE":
			if v != "" {
				return errors.New("NATIVE_DISABLED_WRITER_REFERENCE_PRESENT")
			}
		}
	}
	if !seen["NELVI_NATIVE_EGRESS_MANAGED"] || !seen["NELVI_NATIVE_IMAGE_PROVIDER"] {
		return errors.New("NATIVE_DISABLED_PROVIDER_FLAGS_MISSING")
	}
	return nil
}

func nativeV2WriterLogs(ctx context.Context, cli engine.Client, id string) (string, error) {
	if !nativeV2FullID.MatchString(id) || cli.InnerContainer == "" {
		return "", errors.New("NATIVE_V2_LOG_IDENTITY_INVALID")
	}
	return cli.RunHost(ctx, "exec", cli.InnerContainer, "sh", "-ec", `docker logs --tail 40 "$1" 2>&1`, "nelvi-native-writer-logs", id)
}

// Keep the existing read-only startup failure diagnostics.
const nativeV2CgroupFailure = "P5_MANAGER_BLOCKED: P3_PRIVATE_CGROUP_MOUNT: device or resource busy"
const nativeV2PropagationFailure = "P5_MANAGER_BLOCKED: P5_SESSION_RECOVERY: P4_WORKSPACE_PARENT_PROPAGATION"

func nativeV2CgroupRepairable(row engine.Container, logs string) bool {
	return nativeV2ExactRepairable(row, logs, nativeV2CgroupFailure)
}
func nativeV2PropagationRepairable(row engine.Container, logs string) bool {
	return nativeV2ExactRepairable(row, logs, nativeV2PropagationFailure)
}
func nativeV2ExactRepairable(row engine.Container, logs, failure string) bool {
	if row.State.OOMKilled || row.State.ExitCode != 1 || (row.State.Status != "restarting" && row.State.Status != "exited") {
		return false
	}
	last := ""
	for _, line := range strings.Split(logs, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			last = line
		}
	}
	return last == failure
}
