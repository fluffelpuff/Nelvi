package update

import (
	"context"
	"errors"
	"fmt"

	"nelvi.host/internal/deployment"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/instances"
)

// ConfigurationObservation combines the persisted applied configuration with
// real runtime evidence. It does not authorize or mutate an edition transition.
type ConfigurationObservation struct {
	Instance        string                        `json:"instance"`
	ActiveRelease   string                        `json:"activeRelease"`
	BuildMode       string                        `json:"buildMode"`
	Configuration   instances.SystemConfiguration `json:"configuration"`
	EditionState    deployment.EditionObservation `json:"editionState"`
	TargetEdition   string                        `json:"targetEdition"`
	EditionEligible bool                          `json:"editionEligible"`
	Blocker         string                        `json:"blocker,omitempty"`
}

func ObserveConfiguration(ctx context.Context, reg instances.Registry, cli engine.Client, id, requestedEdition string) (ConfigurationObservation, error) {
	inst, err := reg.Read(id)
	if err != nil {
		return ConfigurationObservation{}, err
	}
	if inst.Status != "running" || inst.ActiveRelease == nil || inst.Legacy != nil {
		return ConfigurationObservation{}, errors.New("INSTANCE_NOT_RUNNING")
	}
	locked, err := reg.Locked(id)
	if err != nil {
		return ConfigurationObservation{}, err
	}
	if locked {
		return ConfigurationObservation{}, errors.New("UPDATE_RECOVERY_REQUIRED")
	}
	c, err := reg.DeploymentConfiguration(inst)
	if err != nil {
		return ConfigurationObservation{}, err
	}
	mode, err := ResolveBuildMode(inst.BuildMode)
	if err != nil {
		return ConfigurationObservation{}, err
	}
	if requestedEdition != "" {
		requestedEdition, err = instances.NormalizeEdition(requestedEdition)
		if err != nil {
			return ConfigurationObservation{}, err
		}
	} else {
		requestedEdition = c.Edition
	}
	live, daemon, err := deployment.ObserveEdition(ctx, reg, cli, id)
	if err != nil {
		return ConfigurationObservation{}, err
	}
	if live.Deployment != nil {
		return ConfigurationObservation{}, fmt.Errorf("EDITION_DEPLOYMENT_RECOVERY_REQUIRED: %s (%s → %s, %s)", live.Deployment.OperationID, live.Deployment.Source, live.Deployment.Target, live.Deployment.Artifact)
	}
	if live.Edition != c.Edition || live.AdminWorkspace != c.AdminWorkspace {
		return ConfigurationObservation{}, errors.New("CORE_APPLIED_EDITION_MISMATCH")
	}
	snap, err := cli.SnapshotProject(ctx, reg.Home, inst)
	if err != nil {
		return ConfigurationObservation{}, err
	}
	if snap.DaemonID != daemon {
		return ConfigurationObservation{}, errors.New("DOCKER_ENGINE_CHANGED")
	}
	if err = VerifyWorkspacePortTopology(ctx, cli, c, snap); err != nil {
		return ConfigurationObservation{}, err
	}
	current, err := reg.Read(id)
	if err != nil || current.ActiveRelease == nil || *current.ActiveRelease != *inst.ActiveRelease || current.Configuration == nil || *current.Configuration != c || current.BuildMode != inst.BuildMode {
		return ConfigurationObservation{}, errors.New("APPLIED_CONFIGURATION_CHANGED")
	}
	locked, err = reg.Locked(id)
	if err != nil {
		return ConfigurationObservation{}, err
	}
	if locked {
		return ConfigurationObservation{}, errors.New("UPDATE_RECOVERY_REQUIRED")
	}
	result := ConfigurationObservation{Instance: id, ActiveRelease: *inst.ActiveRelease, BuildMode: mode, Configuration: c, EditionState: live, TargetEdition: requestedEdition, EditionEligible: requestedEdition != "basic" || live.BasicAllowed}
	if !result.EditionEligible {
		result.Blocker = fmt.Sprintf("BASIC_ORGANIZATION_LIMIT: found %d organizations; exactly one root organization is required", live.OrganizationCount)
	}
	return result, nil
}
