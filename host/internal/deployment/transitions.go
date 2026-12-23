package deployment

import (
	"context"
	"encoding/json"
	"errors"
)

// PrepareEdition authorizes only an actual edition change through the existing root-peer channel.
func PrepareEdition(ctx context.Context, runner Runner, id, version string, plan *EditionDeployment) error {
	if plan == nil {
		return nil
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	if _, err = rpcResult(ctx, runner, id, version, "system.deployment.prepare", string(raw)); err != nil {
		return err
	}
	live, err := ReadContainerEdition(ctx, runner, id, version)
	if err != nil {
		return err
	}
	if live.Deployment == nil || *live.Deployment != *plan {
		return errors.New("EDITION_DEPLOYMENT_NOT_AUTHORIZED")
	}
	return nil
}
