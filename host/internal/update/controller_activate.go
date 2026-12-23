package update

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"nelvi.host/internal/engine"
	"strings"
	"time"
)

// Activate the controller after the release pointer has switched. Compose may
// replace its shell only when the image or effective configuration changes;
// otherwise the stopped shell starts the new release executable.
func (x LiveUpdate) activateController(ctx context.Context, j DurableJournal) error {
	if !validControllerProof(j.ControllerImageID, x.deploymentRoot(j), j.TargetRelease) {
		return errors.New("CONTROLLER_REPLACEMENT_PROOF_MISSING")
	}
	snap, err := x.pinnedSnapshot(ctx, j)
	if err != nil {
		return err
	}
	old, err := service(snap, "nelvi-service-controller")
	if err != nil {
		return err
	}
	imageID, err := inspectControllerImage(ctx, x.Docker, j.TargetRelease)
	if err != nil || imageID != j.ControllerImageID {
		return errors.New("CONTROLLER_RELEASE_IMAGE_CHANGED")
	}
	if j.TerminalImageID != "" {
		runtimeID, runtimeErr := inspectTerminalImage(ctx, x.Docker, j.TargetRelease)
		if runtimeErr != nil || runtimeID != j.TerminalImageID {
			return errors.New("TERMINAL_RUNTIME_IMAGE_CHANGED_BEFORE_CONTROLLER_ACTIVATION")
		}
	}
	if j.NativeRuntimeImageID != "" {
		imageID, e := inspectNativeRuntimeImage(ctx, x.Docker, j.TargetRelease)
		if e != nil || imageID != j.NativeRuntimeImageID {
			return errors.New("NATIVE_RUNTIME_IMAGE_CHANGED_BEFORE_CONTROLLER_ACTIVATION")
		}
	}
	if old.ID != j.DockerContainerIDs["nelvi-service-controller"] || (old.Running && old.Image == ControllerRuntimeTag && old.ImageID == j.ControllerImageID) {
		if old.ImageID != j.ControllerImageID || old.Image != ControllerRuntimeTag {
			return errors.New("CONTROLLER_REPLACED_WITH_FOREIGN_IMAGE")
		}
		if j.NativeV2Target != nil && j.NativeV2Target.Active {
			actual, e := x.Docker.Inspect(ctx, old.ID)
			if e != nil || actual.ID != old.ID {
				return errors.New("NATIVE_V2_CONTROLLER_CHANGED")
			}
			if !nativeV2ControllerEnvMatches(actual, *j.NativeV2Target) {
				return errors.New("NATIVE_V2_CONTROLLER_ENV_MISMATCH")
			}
		}
		if !old.Running {
			if err = x.setService(ctx, j, "nelvi-service-controller", true); err != nil {
				return err
			}
		}
		if j.nativeRuntimeDisabled() {
			return VerifyNativeControllerDisabled(ctx, x.Docker, old.ID)
		}
		if j.NativeV2Target != nil && j.NativeV2Target.Active {
			return ActivateNativeV2Writers(ctx, x.Docker, *j.NativeV2Target, old, true)
		}
		return nil
	}
	if old.Running {
		return errors.New("CONTROLLER_REPLACEMENT_REQUIRES_QUIESCENCE")
	}
	inst, err := x.Registry.Read(j.InstanceID)
	if err != nil {
		return err
	}

	if project, e := inst.Project(); e != nil || project != j.Project {
		return errors.New("CONTROLLER_COMPOSE_PROJECT_CHANGED")
	}
	if j.NativeEgressMount {
		gid, e := nativeEgressGroup()
		if e != nil || gid != j.NativeEgressGID {
			return errors.New("NATIVE_EGRESS_GROUP_CHANGED")
		}
	}
	if j.NativeImageMount {
		if err = PrepareNativeImageMount(ctx, x.Docker, j.InstanceID, j.EngineID); err != nil {
			return err
		}
	}
	var plan *NativeV2MountPlan
	if j.NativeV2Mounts != nil {
		target := *j.NativeV2Mounts
		if j.NativeV2Target != nil {
			target.Staged = j.NativeV2Target
		}
		plan = &target
	}
	egressOverlay, err := DeploymentControllerOverlay(j.InstanceID, j.EngineID, j.NativeEgressGID, j.NativeImageMount, j.NativeRuntimeImageID, plan, j.nativeRuntimeDisabled())
	if err != nil {
		return err
	}
	tag := ControllerRuntimeTag
	var buildNonce [32]byte
	if _, err = rand.Read(buildNonce[:]); err != nil {
		return err
	}
	buildAuth := hex.EncodeToString(buildNonce[:])
	client := x.Docker
	if client.InnerContainer != "nelvi-dind-"+j.InstanceID {
		return errors.New("DIND_REQUIRES_INNER_ENGINE")
	}
	args := []string{"up", "-d", "--no-deps", "--no-build", "--pull", "never"}
	args = append(args, "--wait", "--wait-timeout", "90")
	args = append(args, "nelvi-service-controller")
	deadline, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	cmd, err := DeploymentComposeCommand(deadline, client, DeploymentComposeOptions{
		Instance: j.InstanceID, Project: j.Project, Release: j.TargetRelease,
		Authorization: buildAuth, Overlay: egressOverlay, ControllerImage: tag,
	}, args...)
	if err == nil {
		err = cmd.Run()
	}
	if err != nil {
		return fmt.Errorf("CONTROLLER_COMPOSE_ACTIVATION_FAILED: %w", err)
	}
	newSnapshot, err := x.pinnedSnapshot(ctx, j)
	if err != nil {
		return err
	}
	controller, err := service(newSnapshot, "nelvi-service-controller")
	if err != nil || controller.ImageID != j.ControllerImageID || controller.Image != tag {
		return errors.New("CONTROLLER_IMAGE_NOT_ACTIVATED")
	}
	if !controller.Running {
		return errors.New("CONTROLLER_NOT_RUNNING_AFTER_ACTIVATION")
	}
	if j.NativeV2Target != nil && j.NativeV2Target.Active {
		actual, e := x.Docker.Inspect(ctx, controller.ID)
		if e != nil || actual.ID != controller.ID || !nativeV2ControllerEnvMatches(actual, *j.NativeV2Target) {
			return errors.New("NATIVE_V2_CONTROLLER_ENV_MISMATCH")
		}
	}
	if j.nativeRuntimeDisabled() {
		return VerifyNativeControllerDisabled(ctx, x.Docker, controller.ID)
	}
	if j.NativeV2Target != nil && j.NativeV2Target.Active {
		return ActivateNativeV2Writers(ctx, x.Docker, *j.NativeV2Target, controller, true)
	}
	return nil
}

func nativeV2ControllerEnvMatches(row engine.Container, t NativeV2Topology) bool {
	if len(t.Candidates.Images) != 2 {
		return false
	}
	expected := map[string]string{
		"NELVI_NATIVE_V2_RUNTIME_CONTAINER": t.RuntimeContainer,
		"NELVI_NATIVE_V2_GATEWAY_CONTAINER": t.GatewayContainer,
		"NELVI_NATIVE_V2_RUNTIME_IMAGE":     t.Candidates.Images[0].ImageID,
		"NELVI_NATIVE_V2_GATEWAY_IMAGE":     t.Candidates.Images[1].ImageID,
	}
	for _, s := range row.Config.Env {
		k, v, ok := strings.Cut(s, "=")
		if !ok {
			continue
		}
		if want, found := expected[k]; found {
			if v != want {
				return false
			}
			delete(expected, k)
		} else if strings.HasPrefix(k, "NELVI_NATIVE_V2_") {
			switch k {
			case "NELVI_NATIVE_V2_RUNTIME_CONTAINER", "NELVI_NATIVE_V2_GATEWAY_CONTAINER", "NELVI_NATIVE_V2_RUNTIME_IMAGE", "NELVI_NATIVE_V2_GATEWAY_IMAGE":
				return false
			}
		}
	}
	return len(expected) == 0
}
