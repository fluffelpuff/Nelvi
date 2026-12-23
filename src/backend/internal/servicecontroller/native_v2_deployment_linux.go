//go:build linux

package servicecontroller

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"slices"
	"strings"
	"time"
)

// NativeV2Deployment is the immutable controller environment emitted from the
// installer or the existing host update journal after full policy verification.
// A missing deployment remains unavailable; it never selects the old runtime.
type NativeV2Deployment struct {
	RuntimeContainer, GatewayContainer string
	RuntimeImage, GatewayImage         string
}

type nativeDeploymentMount struct {
	Type, Name, Source, Destination string
	RW                              bool
}
type nativeDeploymentContainer struct {
	ID          string `json:"Id"`
	Name, Image string
	Config      struct {
		Image  string
		Labels map[string]string
	}
	State struct {
		Running bool
		Status  string
		Health  struct{ Status string }
	}
	HostConfig struct {
		NetworkMode                string
		Privileged, ReadonlyRootfs bool
	}
	Mounts []nativeDeploymentMount
}

// NativeV2DeploymentAuthority connects the existing manager adapter to the
// exact writer identities selected by the host. Docker container identity
// pins immutable configuration; every request rechecks daemon, actual mounts,
// image identities and the private volume consumer set. The host additionally
// checks full seccomp, capabilities and resource policy before lifecycle changes.
func (c *DockerController) VerifyNativeV2Deployment(ctx context.Context, d NativeV2Deployment) error {
	bad := errors.New("NATIVE_V2_DEPLOYMENT_UNVERIFIED")
	if !c.cfg.RequireExpectedDaemon || c.cfg.ExpectedDaemonID == "" || !scopeIDPattern.MatchString(c.cfg.CoreInstanceID) || !containerIDPattern.MatchString(d.RuntimeContainer) || !containerIDPattern.MatchString(d.GatewayContainer) || d.RuntimeContainer == d.GatewayContainer || !validNativeImageID(d.RuntimeImage) || !validNativeImageID(d.GatewayImage) || d.RuntimeImage == d.GatewayImage {
		return bad
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	state, e := c.RuntimeReadiness(ctx)
	if e != nil || !state.Isolated || state.DockerRootDir != "/var/lib/docker" {
		return bad
	}
	run := func(args ...string) ([]byte, error) { return c.runner.Run(ctx, "", args...) }
	id := c.cfg.CoreInstanceID
	own := func(row nativeDeploymentContainer, component string) bool {
		l := row.Config.Labels
		return l["org.nelvi.instance"] == id && l["org.nelvi.managed"] == "true" && l["org.nelvi.component"] == component
	}
	one := func(filter string) (string, error) {
		raw, e := run("ps", "-a", "--no-trunc", "--filter", filter, "--format", "{{.ID}}")
		found := strings.Fields(string(raw))
		if e != nil || len(found) != 1 || !containerIDPattern.MatchString(found[0]) {
			return "", bad
		}
		return found[0], nil
	}
	controller, e := one("label=org.nelvi.component=service-controller")
	if e != nil {
		return bad
	}
	raw, e := run("container", "inspect", d.RuntimeContainer, d.GatewayContainer, controller)
	var rows []nativeDeploymentContainer
	if e != nil || len(raw) > 2<<20 || json.Unmarshal(raw, &rows) != nil || len(rows) != 3 {
		return bad
	}
	runtime, gateway, self := rows[0], rows[1], rows[2]
	for i, row := range rows[:2] {
		component := "native-runtime-system"
		name := "nelvi-native-runtime-v2-" + id
		cid, image := d.RuntimeContainer, d.RuntimeImage
		if i == 1 {
			component = "native-gateway-system"
			name = "nelvi-native-gateway-v2-" + id
			cid, image = d.GatewayContainer, d.GatewayImage
		}
		if row.ID != cid || row.Name != "/"+name || row.Image != image || row.Config.Image != image || !own(row, component) || row.Config.Labels["org.nelvi.native.runtime-contract"] != "nelvi.native-runtime/v2" || !row.State.Running || row.State.Status != "running" || row.HostConfig.NetworkMode != "none" || row.HostConfig.Privileged || !row.HostConfig.ReadonlyRootfs {
			return bad
		}
		actual, e := one("label=org.nelvi.component=" + component)
		if e != nil || actual != cid {
			return bad
		}
	}
	if runtime.State.Health.Status != "healthy" || self.ID != controller || !own(self, "service-controller") || !self.State.Running {
		return bad
	}
	control := "nelvi-native-control-v2-" + id
	gate := "nelvi-native-gateway-v2-" + id
	data := "nelvi-native-runtime-v2-" + id
	mount := func(row nativeDeploymentContainer, name, target string, rw bool) bool {
		found := 0
		for _, m := range row.Mounts {
			if m.Destination == target || m.Name == name {
				if m.Type != "volume" || m.Name != name || m.Source != path.Join("/var/lib/docker/volumes", name, "_data") || m.Destination != target || m.RW != rw {
					return false
				}
				found++
			}
		}
		return found == 1
	}
	if !mount(runtime, data, "/var/lib/nelvi/native", true) || !mount(runtime, control, nativeV2ControlDir, true) || !mount(runtime, gate, "/run/nelvi-native-gateway", false) || !mount(gateway, gate, "/run/nelvi-native-gateway", true) || !mount(self, control, nativeV2ControlDir, false) || !mount(self, gate, "/run/nelvi-native-gateway", false) {
		return bad
	}
	// Inspect the exact three volumes in a single Docker request. Each volume
	// remains independently validated and its consumer inventory re-read.
	raw, e = run("volume", "inspect", data, control, gate)
	var volumes []struct {
		Name, Driver, Scope, Mountpoint string
		Labels, Options                 map[string]string
	}
	if e != nil || len(raw) > 2<<20 || json.Unmarshal(raw, &volumes) != nil || len(volumes) != 3 {
		return bad
	}
	byName := map[string]int{}
	for i, v := range volumes {
		if _, exists := byName[v.Name]; exists {
			return bad
		}
		byName[v.Name] = i
	}
	for _, v := range []struct {
		name, component string
		consumers       []string
	}{
		{data, "native-runtime-system", []string{d.RuntimeContainer}},
		{control, "native-runtime-control", []string{d.RuntimeContainer, controller}},
		{gate, "native-gateway-control", []string{d.RuntimeContainer, d.GatewayContainer, controller}},
	} {
		i, found := byName[v.name]
		if !found {
			return bad
		}
		x := volumes[i]
		if x.Name != v.name || x.Driver != "local" || x.Scope != "local" || x.Mountpoint != path.Join("/var/lib/docker/volumes", v.name, "_data") || len(x.Options) != 0 || x.Labels["org.nelvi.instance"] != id || x.Labels["org.nelvi.managed"] != "true" || x.Labels["org.nelvi.component"] != v.component || x.Labels["org.nelvi.native.runtime-contract"] != "nelvi.native-runtime/v2" {
			return bad
		}
		raw, e = run("ps", "-a", "--no-trunc", "--filter", "volume="+v.name, "--format", "{{.ID}}")
		actual := strings.Fields(string(raw))
		slices.Sort(actual)
		slices.Sort(v.consumers)
		if e != nil || !slices.Equal(actual, v.consumers) {
			return bad
		}
	}
	state, e = c.RuntimeReadiness(ctx)
	if e != nil || !state.Isolated || state.DockerRootDir != "/var/lib/docker" || ctx.Err() != nil {
		return bad
	}
	return nil
}
