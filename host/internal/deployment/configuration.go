package deployment

import (
	"context"
	"encoding/json"
	"errors"

	"nelvi.host/internal/engine"
	"nelvi.host/internal/instances"
)

// EditionObservation is a point-in-time state observation, never a write grant.
type EditionDeployment struct {
	OperationID string `json:"operationId"`
	Source      string `json:"source"`
	Target      string `json:"target"`
	Artifact    string `json:"artifact"`
}

type EditionObservation struct {
	Edition           string             `json:"edition"`
	OrganizationCount int                `json:"organizationCount"`
	BasicAllowed      bool               `json:"basicAllowed"`
	AdminWorkspace    bool               `json:"adminWorkspace"`
	Deployment        *EditionDeployment `json:"deployment,omitempty"`
}

func readEdition(ctx context.Context, runner Runner, id, version string) (EditionObservation, error) {
	raw, err := rpcReadResult(ctx, runner, id, version, "system.maintenance.configuration")
	if err != nil {
		return EditionObservation{}, err
	}
	// Require every field; a missing field is not a negative eligibility proof.
	var r struct {
		Edition           *string            `json:"edition"`
		OrganizationCount *int               `json:"organizationCount"`
		BasicAllowed      *bool              `json:"basicAllowed"`
		AdminWorkspace    *bool              `json:"adminWorkspace"`
		Deployment        *EditionDeployment `json:"deployment"`
	}
	if json.Unmarshal(raw, &r) != nil || r.Edition == nil || r.OrganizationCount == nil || r.BasicAllowed == nil || r.AdminWorkspace == nil {
		return EditionObservation{}, errors.New("CORE_CONFIGURATION_RESPONSE_INVALID")
	}
	e, err := instances.NormalizeEdition(*r.Edition)
	if err != nil || e != *r.Edition || *r.OrganizationCount < 1 || (*r.BasicAllowed && *r.OrganizationCount != 1) || (e == "basic" && (!*r.BasicAllowed || *r.AdminWorkspace)) || (e == "enterprise" && !*r.AdminWorkspace) {
		return EditionObservation{}, errors.New("CORE_CONFIGURATION_RESPONSE_INCONSISTENT")
	}
	if p := r.Deployment; p != nil {
		if !operationIDPattern.MatchString(p.OperationID) || !releaseID.MatchString(p.Artifact) || !((p.Source == "basic" && p.Target == "enterprise") || (p.Source == "enterprise" && p.Target == "basic")) || (e != p.Source && e != p.Target) || (p.Target == "basic" && !*r.BasicAllowed) {
			return EditionObservation{}, errors.New("CORE_EDITION_DEPLOYMENT_RESPONSE_INVALID")
		}
	}
	return EditionObservation{Edition: e, OrganizationCount: *r.OrganizationCount, BasicAllowed: *r.BasicAllowed, AdminWorkspace: *r.AdminWorkspace, Deployment: r.Deployment}, nil
}

func ObserveEdition(ctx context.Context, reg instances.Registry, cli engine.Client, id string) (EditionObservation, string, error) {
	return observeCore(ctx, reg, cli, id, readEdition)
}

// ReadContainerEdition is for the update driver, which already pins the
// selected daemon and Core container to its durable operation.
func ReadContainerEdition(ctx context.Context, runner Runner, id, artifact string) (EditionObservation, error) {
	return readEdition(ctx, runner, id, artifact)
}
