package servicecontroller

import (
	"context"
	"errors"
	"strings"
)

// NativeImageContainerReferences observes all containers on the selected
// engine, not just those owned by this controller. Stopped containers and
// foreign workloads also retain images. The result is a point-in-time
// observation, never authorization to delete an image or its registry aliases.
func (c *DockerController) NativeImageContainerReferences(ctx context.Context, imageIDs []string) (map[string]uint64, error) {
	if !c.nativeImageProviderEnabled() || !c.cfg.RequireExpectedDaemon || c.cfg.ExpectedDaemonID == "" {
		return nil, errors.New("managed native image provider unavailable")
	}
	if len(imageIDs) > 1024 {
		return nil, errors.New("native image reference observation exceeds bound")
	}
	counts := make(map[string]uint64, len(imageIDs))
	for _, id := range imageIDs {
		if !validNativeImageID(id) {
			return nil, errors.New("invalid native image identity")
		}
		counts[id] = 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.nativeImageContainerReferencesLocked(ctx, counts)
}

func (c *DockerController) nativeImageContainerReferencesLocked(ctx context.Context, counts map[string]uint64) (map[string]uint64, error) {
	if _, err := c.RuntimeReadiness(ctx); err != nil {
		return nil, err
	}
	list := func() (map[string]bool, error) {
		raw, err := c.runner.Run(ctx, c.cfg.TempDir, "container", "ls", "--all", "--no-trunc", "--quiet")
		if err != nil {
			return nil, err
		}
		ids := strings.Fields(string(raw))
		if len(ids) > 4096 {
			return nil, errors.New("daemon container inventory exceeds bound")
		}
		seen := make(map[string]bool, len(ids))
		for _, id := range ids {
			if !containerIDPattern.MatchString(id) || seen[id] {
				return nil, errors.New("invalid daemon container inventory")
			}
			seen[id] = true
		}
		return seen, nil
	}
	before, err := list()
	if err != nil {
		return nil, err
	}
	for id := range before {
		raw, err := c.runner.Run(ctx, c.cfg.TempDir, "container", "inspect", "--format", "{{.Id}}|{{.Image}}", id)
		if err != nil {
			return nil, err
		}
		parts := strings.Split(strings.TrimSpace(string(raw)), "|")
		if len(parts) != 2 || parts[0] != id || !validNativeImageID(parts[1]) {
			return nil, errors.New("invalid daemon container image observation")
		}
		if n, ok := counts[parts[1]]; ok {
			counts[parts[1]] = n + 1
		}
	}
	after, err := list()
	if err != nil {
		return nil, err
	}
	if len(before) != len(after) {
		return nil, errors.New("daemon container inventory changed during observation")
	}
	for id := range before {
		if !after[id] {
			return nil, errors.New("daemon container inventory changed during observation")
		}
	}
	if _, err := c.RuntimeReadiness(ctx); err != nil {
		return nil, err
	}
	return counts, nil
}
