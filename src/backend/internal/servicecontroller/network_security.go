package servicecontroller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
)

const isolatedGatewayOption = "com.docker.network.bridge.gateway_mode_ipv4"

// verifyServiceNetwork checks the observed Docker configuration rather than
// trusting that network create succeeded. Docker Engine 28+ is required for
// internal networks with the isolated gateway mode. The optional File Service
// peer is permitted only for services that declared nelvi.files.use; it is the
// existing restricted data plane, not a general-purpose network peer.
// serviceID may be empty only during deployment, before service creation.
func (c *DockerController) verifyServiceNetwork(ctx context.Context, networkName, coreID, serviceID, fileServiceID string) (string, error) {
	return c.verifyServiceNetworkState(ctx, networkName, coreID, serviceID, fileServiceID, false)
}

// Stopped/created Docker containers may not appear in network inspect's
// active endpoint inventory. Their configured attachments must still be checked
// before Start; the strict running topology is rechecked after Start, before
// the instance is considered usable by Core.
func (c *DockerController) verifyStoppedServiceNetwork(ctx context.Context, networkName, coreID, serviceID, fileServiceID string) (string, error) {
	if serviceID == "" {
		return "", errors.New("stopped network verification requires a service container")
	}
	return c.verifyServiceNetworkState(ctx, networkName, coreID, serviceID, fileServiceID, true)
}

func (c *DockerController) verifyServiceNetworkState(ctx context.Context, networkName, coreID, serviceID, fileServiceID string, allowAbsentStoppedPeer bool) (string, error) {
	if !strings.HasPrefix(networkName, "nelvi-svc-net-") || !scopeIDPattern.MatchString(networkName) {
		return "", errors.New("untrusted service network name")
	}
	out, err := c.runner.Run(ctx, "", "network", "inspect", "--format", "{{json .}}", networkName)
	if err != nil {
		return "", fmt.Errorf("inspect network: %w", err)
	}
	var networkInfo struct {
		Name       string                     `json:"Name"`
		Driver     string                     `json:"Driver"`
		Internal   bool                       `json:"Internal"`
		EnableIPv6 bool                       `json:"EnableIPv6"`
		Options    map[string]string          `json:"Options"`
		Containers map[string]json.RawMessage `json:"Containers"`
	}
	if err := json.Unmarshal(out, &networkInfo); err != nil {
		return "", fmt.Errorf("decode network topology: %w", err)
	}
	if networkInfo.Name != networkName || networkInfo.Driver != "bridge" || !networkInfo.Internal || networkInfo.EnableIPv6 || networkInfo.Options[isolatedGatewayOption] != "isolated" {
		return "", errors.New("service network must be a non-IPv6 internal bridge with isolated gateway")
	}
	expected := 1
	if serviceID != "" {
		expected = 2
	}
	if fileServiceID != "" {
		expected++
	}
	// A created/stopped service can be missing from the active endpoints list,
	// but a third-party peer must never be accepted in its place. Count-only
	// checks would incorrectly trust Core + an unrelated container when the
	// expected service endpoint is absent.
	allowed := map[string]bool{coreID: true}
	if serviceID != "" {
		allowed[serviceID] = true
	}
	if fileServiceID != "" {
		allowed[fileServiceID] = true
	}
	for participantID := range networkInfo.Containers {
		if !allowed[participantID] {
			return "", errors.New("unexpected container on isolated service network")
		}
	}
	_, servicePresent := networkInfo.Containers[serviceID]
	if len(networkInfo.Containers) != expected && !(allowAbsentStoppedPeer && !servicePresent && len(networkInfo.Containers) == expected-1) {
		if allowAbsentStoppedPeer {
			return "", fmt.Errorf("service network contains %d active participants; expected %d or %d for stopped service", len(networkInfo.Containers), expected, expected-1)
		}
		return "", fmt.Errorf("service network contains %d active participants, expected %d", len(networkInfo.Containers), expected)
	}
	if _, ok := networkInfo.Containers[coreID]; !ok {
		return "", errors.New("Core is not present on service network")
	}
	if serviceID != "" {
		if serviceID == coreID {
			return "", errors.New("service and Core cannot share a container")
		}
		if !servicePresent && !allowAbsentStoppedPeer {
			return "", errors.New("expected running service container is absent from isolated network")
		}
		// Reject extra interfaces even if the private network has only two peers.
		interfaces, err := c.runner.Run(ctx, "", "container", "inspect", "--format", "{{json .NetworkSettings.Networks}}", serviceID)
		if err != nil {
			return "", fmt.Errorf("inspect container %s network attachments: %w", serviceID, err)
		}
		var attached map[string]json.RawMessage
		if err := json.Unmarshal(interfaces, &attached); err != nil {
			return "", fmt.Errorf("decode container networks: %w", err)
		}
		if len(attached) != 1 {
			return "", errors.New("service must not be attached to another network")
		}
		if _, ok := attached[networkName]; !ok {
			return "", errors.New("service is attached to an unexpected network")
		}
	}
	if fileServiceID != "" {
		if fileServiceID == coreID || fileServiceID == serviceID {
			return "", errors.New("File Service, Core and service must be separate containers")
		}
		if _, ok := networkInfo.Containers[fileServiceID]; !ok {
			return "", errors.New("declared File Service data plane is not present on service network")
		}
	}
	// The Core hostname is resolved by a pinned hosts entry in the service.
	// Do not enable external DNS resolution, even indirectly via Docker's DNS.
	format := fmt.Sprintf("{{(index .NetworkSettings.Networks %q).IPAddress}}", networkName)
	ipBytes, err := c.runner.Run(ctx, "", "container", "inspect", "--format", format, coreID)
	if err != nil {
		return "", fmt.Errorf("inspect Core service IP: %w", err)
	}
	ip := strings.TrimSpace(string(ipBytes))
	if parsed := net.ParseIP(ip); parsed == nil || parsed.To4() == nil {
		return "", errors.New("Core has no verified IPv4 address on isolated network")
	}
	return ip, nil
}

func (c *DockerController) containerIPOnNetwork(ctx context.Context, containerID, networkName string) (string, error) {
	if strings.TrimSpace(containerID) == "" || !strings.HasPrefix(networkName, "nelvi-svc-net-") || !scopeIDPattern.MatchString(networkName) {
		return "", errors.New("invalid container or service network identity")
	}
	format := fmt.Sprintf("{{(index .NetworkSettings.Networks %q).IPAddress}}", networkName)
	bytes, err := c.runner.Run(ctx, "", "container", "inspect", "--format", format, containerID)
	if err != nil {
		return "", fmt.Errorf("inspect container IP on isolated network: %w", err)
	}
	ip := strings.TrimSpace(string(bytes))
	parsed := net.ParseIP(ip)
	if parsed == nil || parsed.To4() == nil {
		return "", errors.New("container has no verified IPv4 address on isolated network")
	}
	return ip, nil
}

// removeIsolatedNetwork detaches Core before removing a retired network.
// Without this the bridge (and its host-side resources) may survive updates.
// Network names are generated by the controller and never user-supplied here.
func (c *DockerController) removeIsolatedNetwork(ctx context.Context, name string) error {
	if !strings.HasPrefix(name, "nelvi-svc-net-") || !scopeIDPattern.MatchString(name) {
		return errors.New("invalid isolated service network name")
	}
	if coreID, err := c.findCoreContainer(ctx); err == nil {
		_, _ = c.runner.Run(ctx, "", "network", "disconnect", "--force", name, coreID)
	}
	if fileServiceID, err := c.findFileServiceContainer(ctx); err == nil {
		_, _ = c.runner.Run(ctx, "", "network", "disconnect", "--force", name, fileServiceID)
	}
	_, err := c.runner.Run(ctx, "", "network", "rm", name)
	return err
}
