package update

import (
	"context"
	"strings"

	"nelvi.host/internal/engine"
)

// CarrierSpec is what recreates the DinD carrier of one instance.
type CarrierSpec struct {
	ID           string
	ImageID      string
	Running      bool
	Labels       map[string]string
	Env          []string
	Publications []string
}

// InspectInstanceCarrier verifies ownership and security of the existing
// carrier and returns what is needed to run it again.
func InspectInstanceCarrier(ctx context.Context, cli engine.Client, instance string) (CarrierSpec, error) {
	var spec CarrierSpec
	outer, err := getDinDOuter(ctx, cli, "nelvi-dind-"+instance)
	if err != nil {
		return spec, err
	}
	if err = verifyDinDOuterIdentity(outer, instance); err != nil {
		return spec, err
	}
	ports, err := portArgs(outer)
	if err != nil {
		return spec, err
	}
	spec = CarrierSpec{ID: outer.ID, ImageID: outer.ImageID, Running: outer.State.Running, Labels: map[string]string{}}
	// Image labels are release-owned; only the ownership labels are kept.
	for _, key := range []string{"org.nelvi.dind", "org.nelvi.instance", "org.nelvi.managed", "org.nelvi.install-operation"} {
		if value := outer.Config.Labels[key]; value != "" {
			spec.Labels[key] = value
		}
	}
	for _, item := range outer.Config.Env {
		if strings.HasPrefix(item, "NELVI_DIND_") || strings.HasPrefix(item, "DOCKER_TLS_CERTDIR=") || strings.HasPrefix(item, "DOCKER_HOST=") {
			spec.Env = append(spec.Env, item)
		}
	}
	for i := 1; i < len(ports); i += 2 {
		spec.Publications = append(spec.Publications, ports[i])
	}
	return spec, nil
}
