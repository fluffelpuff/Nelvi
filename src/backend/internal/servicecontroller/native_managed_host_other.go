//go:build !linux

package servicecontroller

import (
	"context"
	"errors"
	"nelvi/internal/runtimeprovider"
	"net/netip"
)

func loadManagedEgress(context.Context) (netip.AddrPort, []netip.Prefix, string, func(context.Context) error, error) {
	return netip.AddrPort{}, nil, "", nil, errors.New("managed native egress requires Linux")
}

func (c *DockerController) nativeV2GatewayReady(ctx context.Context) error {
	return errors.New("P6_GATEWAY_LINUX_REQUIRED")
}
func (c *DockerController) activateNativeV2Gateway(ctx context.Context, id string, req runtimeprovider.ActionRequest) (runtimeprovider.ProviderResponse, error) {
	return runtimeprovider.ProviderResponse{}, errors.New("P6_GATEWAY_LINUX_REQUIRED")
}
