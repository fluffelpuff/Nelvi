package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
)

// PrepareDeploymentComponents is the common release transfer and preparation boundary for the
// image-backed controller and optional terminal runtime. Same-artifact
// reconfiguration must preserve the already deployed controller identity;
// only enabling a previously disabled terminal may require a new image.
func PrepareDeploymentComponents(ctx context.Context, reg instances.Registry, cli engine.Client, inst instances.Instance, root, target, arch string, config instances.SystemConfiguration, current *engine.Snapshot) (controller, terminal string, err error) {
	if cli.InnerContainer != "nelvi-dind-"+inst.ID || (arch != "amd64" && arch != "arm64") {
		return "", "", errors.New("COMPONENT_IMAGE_AUTHORITY_REQUIRED")
	}
	if err = StageDinDRelease(ctx, reg, cli, target); err != nil {
		return "", "", fmt.Errorf("DIND_RELEASE_TRANSFER_FAILED: %w", err)
	}
	same := inst.ActiveRelease != nil && *inst.ActiveRelease == target
	if same {
		if current == nil || current.Instance != inst.ID || current.DaemonID == "" {
			return "", "", errors.New("CURRENT_COMPONENT_INVENTORY_REQUIRED")
		}
		if actual, e := dinDReleaseAuthority(ctx, cli); e != nil || actual != current.DaemonID {
			return "", "", errors.New("CURRENT_COMPONENT_DAEMON_CHANGED")
		}
		controller, err = inspectControllerImage(ctx, cli, target)
		if err == nil {
			c, e := service(*current, "nelvi-service-controller")
			if e != nil || c.ImageID != controller {
				err = errors.New("CURRENT_CONTROLLER_IMAGE_MISMATCH")
			}
		}
	} else {
		controller, err = PrepareControllerImage(ctx, root, reg.Home, target, arch, cli)
	}
	if err != nil {
		return "", "", fmt.Errorf("CONTROLLER_RELEASE_PREPARATION_FAILED: %w", err)
	}
	if !config.TerminalRuntimeDisabled {
		if same && (inst.Configuration == nil || !inst.Configuration.TerminalRuntimeDisabled) {
			terminal, err = inspectTerminalImage(ctx, cli, target)
		} else {
			terminal, err = PrepareTerminalImage(ctx, root, reg.Home, target, arch, cli)
		}
		if err != nil {
			return "", "", fmt.Errorf("TERMINAL_RUNTIME_PREPARATION_FAILED: %w", err)
		}
	}
	for _, id := range []string{controller, terminal} {
		if id == "" {
			continue
		}
		platform, e := cli.Run(ctx, "image", "inspect", "--format", "{{.Os}}/{{.Architecture}}", id)
		if e != nil || platform != "linux/"+arch {
			return "", "", errors.New("COMPONENT_IMAGE_PLATFORM_MISMATCH")
		}
	}
	return controller, terminal, nil
}

// PrepareDeploymentNativeBase preserves the exact recovery export on an
// existing artifact, rather than silently rebuilding a missing live base.
// First install and a new release use the same verified builder.
func PrepareDeploymentNativeBase(ctx context.Context, reg instances.Registry, cli engine.Client, inst instances.Instance, root, target, arch string) (string, error) {
	if inst.ActiveRelease != nil && *inst.ActiveRelease == target {
		if inst.Configuration != nil && inst.Configuration.NativeRuntimeDisabled {
			base, err := reg.Dir(inst.ID)
			if err != nil {
				return "", err
			}
			if err = hostpath.NoSymlinkPath(filepath.Join(base, "deployment")); err != nil {
				return "", err
			}
			raw, err := hostpath.SafeFile(filepath.Join(base, "deployment", "launch.json"))
			var launch struct {
				Schema, Instance, Release, DaemonID, NativeImageID, Phase string
				NativeRuntimeDisabled                                     bool
				NativeV2Topology                                          *NativeV2Topology
			}
			if err != nil || json.Unmarshal(raw, &launch) != nil || launch.Schema != "nelvi.host-launch/v1" || launch.Instance != inst.ID || launch.Release != target || launch.Phase != "running" || !launch.NativeRuntimeDisabled {
				return "", errors.New("NATIVE_RUNTIME_LAUNCH_IDENTITY_INVALID")
			}
			daemon, err := cli.Daemon(ctx)
			if err != nil || daemon == "" || launch.DaemonID != daemon {
				return "", errors.New("NATIVE_RUNTIME_LAUNCH_DAEMON_CHANGED")
			}
			if launch.NativeImageID == "" {
				t := launch.NativeV2Topology
				if t == nil || !t.Disabled || len(t.Candidates.Images) != 0 || t.validateCandidates(inst.ID, daemon, target, arch) != nil || nativeV2PlanFor(*t).validate(inst.ID, daemon) != nil {
					return "", errors.New("NATIVE_RUNTIME_LAUNCH_TOPOLOGY_INVALID")
				}
				return PrepareNativeRuntimeImage(ctx, root, reg.Home, target, arch, cli)
			}
		}
		id, err := inspectNativeRuntimeImageForArch(ctx, cli, target, arch)
		if err != nil {
			return "", err
		}
		return preserveNativeRuntimeRecovery(ctx, cli, target, arch, id)
	}
	return PrepareNativeRuntimeImage(ctx, root, reg.Home, target, arch, cli)
}

// The two update entry points share the complete per-instance image preparation
// path. The batch still verifies every member before announcing maintenance.
type preparedUpdateImages struct {
	controller, terminal, nativeBase string
	native                           *NativeV2Candidates
	outer                            *preparedDinDOuter
}

func planUpdateImagePreparation(ctx context.Context, cli engine.Client, snapshot engine.Snapshot, root, target string) (bool, error) {
	managed, gid, err := checkNativeEgressPlan(ctx, cli, snapshot, root, target)
	if err != nil {
		return false, err
	}
	if _, err = plannedNativeEgressHostDigest(root, managed); err != nil {
		return false, err
	}
	if managed {
		if _, err = NativeEgressOverlay(gid, snapshot.DaemonID); err != nil {
			return false, err
		}
	}
	return managed, nil
}

func prepareUpdateImages(ctx context.Context, reg instances.Registry, cli engine.Client, inst instances.Instance, snapshot engine.Snapshot, root, target, arch, daemon string, config instances.SystemConfiguration, managed, reconfigure bool, report func(string)) (preparedUpdateImages, error) {
	var result preparedUpdateImages
	if inst.ActiveRelease == nil || snapshot.Instance != inst.ID || snapshot.DaemonID != daemon || daemon == "" || cli.InnerContainer != "nelvi-dind-"+inst.ID {
		return result, errors.New("UPDATE_IMAGE_PREPARATION_AUTHORITY_REQUIRED")
	}
	if report == nil {
		report = func(string) {}
	}
	if err := beginUpdatePreparation(reg, inst.ID, daemon, target); err != nil {
		return result, err
	}
	report("Verifiziertes Release übertragen und ausgewählte Komponenten-Images vorbereiten")
	var err error
	result.controller, result.terminal, err = PrepareDeploymentComponents(ctx, reg, cli, inst, root, target, arch, config, &snapshot)
	if err != nil {
		return result, err
	}
	if config.NativeRuntimeDisabled {
		// The disabled target has no writers. The profile fence uses the
		// already prepared controller image and the target manager artifact.
		result.native = &NativeV2Candidates{Instance: inst.ID, DaemonID: daemon, Release: target, Architecture: arch, Images: []NativeV2Candidate{}}
	} else {
		report("Native Runtime v2 und Gateway-Images vorbereiten")
		candidates, e := prepareNativeV2Candidates(ctx, reg, cli, inst, root, target, arch, daemon, true, true)
		if e != nil {
			return result, fmt.Errorf("NATIVE_V2_RELEASE_PREPARATION_FAILED: %w", e)
		}
		result.native = &candidates
	}
	fresh, err := reg.Read(inst.ID)
	if err != nil {
		return result, err
	}
	if fresh.ActiveRelease == nil || *fresh.ActiveRelease != *inst.ActiveRelease || fresh.SelectedRelease != inst.SelectedRelease || fresh.DockerProject != inst.DockerProject {
		return result, errors.New("UPDATE_PREPARATION_INSTANCE_CHANGED")
	}
	observed, err := cli.SnapshotProject(ctx, reg.Home, fresh)
	if err != nil || observed.DaemonID != daemon {
		return result, fmt.Errorf("NATIVE_RUNTIME_INVENTORY_CHANGED: %v", err)
	}
	_, mounts := containerIdentity(observed)
	planned, err := planNativeEgressMount(ctx, cli, mounts)
	if err != nil {
		return result, err
	}
	if planned != managed {
		return result, errors.New("NATIVE_EGRESS_PLAN_CHANGED_DURING_BUILD")
	}
	imageMount, err := planNativeImageMount(cli, mounts)
	if err != nil {
		return result, err
	}
	if imageMount {
		if err = PrepareNativeImageMount(ctx, cli, inst.ID, daemon); err != nil {
			return result, err
		}
	}
	if !config.NativeRuntimeDisabled && (managed || imageMount) {
		report("Native-Runtime-Basisimage vorbereiten")
		result.nativeBase, err = PrepareDeploymentNativeBase(ctx, reg, cli, fresh, root, target, arch)
		if err != nil {
			return result, err
		}
	}
	report("Äußeres DinD-Carrier-Image prüfen und bei Bedarf vorbereiten")
	image, original, err := prepareDinDOuterImageForCutover(ctx, cli, root, inst.ID, *inst.ActiveRelease, target, reconfigure)
	if err != nil {
		return result, fmt.Errorf("DIND_OUTER_RELEASE_PREPARATION_FAILED: %w", err)
	}
	result.outer = &preparedDinDOuter{image: image, original: original}
	return result, nil
}
