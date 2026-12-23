package servicecontroller

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const nativeProfileLabel = "org.nelvi.native.profile"
const nativeProfileComponent = "native-user-profile"
const nativeProfilePath = "/home/nelvi"

// Stable across sessions and app releases, scoped to the selected core, tenant,
// user and app. JSON framing prevents ambiguous concatenated identities.
func (c *DockerController) nativeProfileName(org, user, app string) string {
	b, _ := json.Marshal([]string{c.cfg.CoreInstanceID, org, user, app})
	return fmt.Sprintf("nelvi-native-profile-%x", sha256.Sum256(b))
}

func (c *DockerController) nativeProfileLabels(org, user, app string) []string {
	return []string{managedLabel + "=true", componentLabel + "=" + nativeProfileComponent,
		coreInstanceLabel + "=" + c.cfg.CoreInstanceID, organizationIDLabel + "=" + org,
		userIDLabel + "=" + user, serviceIDLabel + "=" + app}
}

// Caller holds the existing controller mutex. A stopped container counts as a
// writer reservation too: never mount a profile while an earlier session exists.
// No volume is removed by session cleanup. The lab still lacks disk quotas and
// production multi-controller fencing; the installed provider remains disabled.
func (c *DockerController) prepareNativeProfile(ctx context.Context, org, user, app string) (string, error) {
	name := c.nativeProfileName(org, user, app)
	raw, err := c.runner.Run(ctx, c.cfg.TempDir, "ps", "-aq", "--no-trunc", "--filter", "volume="+name)
	if err != nil {
		return "", err
	}
	if len(strings.Fields(string(raw))) != 0 {
		return "", errors.New("native profile already reserved by a container")
	}
	labels := c.nativeProfileLabels(org, user, app)
	if err := c.ensureManagedVolumeLabels(ctx, name, labels); err != nil {
		return "", err
	}
	if err := c.inspectNativeProfile(ctx, name, org, user, app); err != nil {
		return "", err
	}
	return name, nil
}

func (c *DockerController) inspectNativeProfile(ctx context.Context, name, org, user, app string) error {
	if name != c.nativeProfileName(org, user, app) {
		return errors.New("native profile name mismatch")
	}
	raw, err := c.runner.Run(ctx, c.cfg.TempDir, "volume", "inspect", name)
	if err != nil {
		return err
	}
	var volumes []struct {
		Name, Driver, Scope string
		Options, Labels     map[string]string
	}
	if json.Unmarshal(raw, &volumes) != nil || len(volumes) != 1 {
		return errors.New("invalid native profile inspection")
	}
	v := volumes[0]
	if v.Name != name || v.Driver != "local" || v.Scope != "local" || len(v.Options) != 0 {
		return errors.New("native profile must be an ordinary local volume")
	}
	for _, label := range c.nativeProfileLabels(org, user, app) {
		p := strings.SplitN(label, "=", 2)
		if v.Labels[p[0]] != p[1] {
			return errors.New("native profile ownership mismatch")
		}
	}
	return nil
}

// Reject all unexpected mount configuration, including host-backed volumes.
func nativeProfileMountMatches(raw json.RawMessage, name string) bool {
	var m struct {
		Type, Source, Target                     string
		ReadOnly                                 bool
		BindOptions, TmpfsOptions, VolumeOptions json.RawMessage
	}
	if json.Unmarshal(raw, &m) != nil || m.Type != "volume" || m.Source != name || m.Target != nativeProfilePath || m.ReadOnly {
		return false
	}
	empty := func(b json.RawMessage) bool { return len(b) == 0 || string(b) == "null" }
	// Default volume copy initializes ownership from the approved base image.
	return empty(m.BindOptions) && empty(m.TmpfsOptions) && (empty(m.VolumeOptions) || string(m.VolumeOptions) == "{}")
}
