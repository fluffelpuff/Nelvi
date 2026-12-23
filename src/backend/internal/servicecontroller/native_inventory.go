package servicecontroller

import (
	"context"
	"errors"
	"strings"

	"nelvi/internal/runtimeprovider"
)

// NativeInventory is read-only and uses the same pinned daemon and exact
// container identity checks as native lifecycle actions. No volumes are scanned.
func (c *DockerController) NativeInventory(ctx context.Context) ([]runtimeprovider.NativeContainerIdentity, error) {
	if c.cfg.NativeV2 != nil {
		return c.nativeV2Inventory(ctx)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.nativeReady(ctx); err != nil {
		return nil, err
	}
	raw, err := c.runner.Run(ctx, c.cfg.TempDir, "ps", "-a", "--no-trunc", "--format", "{{.Names}}", "--filter", "label="+managedLabel+"=true", "--filter", "label="+coreInstanceLabel+"="+c.cfg.CoreInstanceID, "--filter", "label="+componentLabel+"="+nativeInstalledComponent)
	if err != nil {
		return nil, err
	}
	names := strings.Fields(string(raw))
	if len(names) > 64 {
		return nil, errors.New("native inventory exceeds observation bound")
	}
	out := make([]runtimeprovider.NativeContainerIdentity, 0, len(names))
	prefix := c.nativeName("")
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		id := strings.TrimPrefix(name, prefix)
		if !strings.HasPrefix(name, prefix) || !nativeSessionID.MatchString(id) || seen[id] {
			return nil, errors.New("invalid native inventory identity")
		}
		seen[id] = true
		n, e := c.nativeInspect(ctx, id)
		if e != nil {
			return nil, e
		}
		if n == nil {
			continue
		}
		l := n.Config.Labels
		if l[componentLabel] != nativeInstalledComponent {
			return nil, errors.New("native inventory component mismatch")
		}
		out = append(out, runtimeprovider.NativeContainerIdentity{SessionID: id, OrganizationID: l[organizationIDLabel], UserID: l[userIDLabel], AppID: l[serviceIDLabel], ArtifactSHA256: l[nativeArtifactLabel], Image: l[nativeImageLabel]})
	}
	return out, nil
}
