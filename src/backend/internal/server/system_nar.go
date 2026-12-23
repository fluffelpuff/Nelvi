package server

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"nelvi/internal/coreapps"
	"nelvi/internal/distribution"
	"nelvi/internal/narstore"
)

// systemBundleID is retained only as the reserved ID of the removed RC3.0
// transition bundle so an old/generated bundle can never re-enter the image.
const systemBundleID = "nelvi.system.bundle"

type prebuiltSystemArtifact struct {
	id         string
	path       string
	filename   string
	raw        []byte
	policy     narstore.ArtifactPolicy
	components []narstore.Component
}

func discoverPrebuiltSystemArtifacts(root string) ([]prebuiltSystemArtifact, error) {
	manifest, err := distribution.Load(root)
	if err != nil {
		return nil, err
	}
	artifacts := make([]prebuiltSystemArtifact, 0, len(manifest.Artifacts))
	components := map[string]bool{}
	for _, selected := range manifest.Artifacts {
		// Legacy manifests may still mention Core-owned app paths. They are
		// always supplied by the embedded registry, never the distribution.
		if coreapps.Owns(strings.TrimSuffix(filepath.Base(selected.Path), filepath.Ext(selected.Path))) {
			continue
		}
		path, relativePath, err := distribution.ArtifactPath(root, selected.Path)
		if err != nil {
			return nil, fmt.Errorf("resolve distribution artifact %s: %w", selected.Path, err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read distribution artifact %s: %w", relativePath, err)
		}
		filename := filepath.Base(path)
		preview, err := narstore.InspectArtifact(filename, raw)
		if err != nil {
			return nil, fmt.Errorf("inspect distribution artifact %s: %w", relativePath, err)
		}
		if preview.ID == systemBundleID {
			return nil, fmt.Errorf("distribution artifact %s uses removed transition id %s", relativePath, systemBundleID)
		}
		for _, component := range preview.Components {
			if components[component.ID] {
				return nil, fmt.Errorf("distribution artifacts provide component %s more than once", component.ID)
			}
			components[component.ID] = true
		}
		policy := narstore.ArtifactPolicy{
			Required: selected.Policy.Required, Removable: selected.Policy.Removable, Disableable: selected.Policy.Disableable,
			Replaceable: selected.Policy.Replaceable, Managed: selected.Policy.Managed,
		}
		artifacts = append(artifacts, prebuiltSystemArtifact{id: preview.ID, path: relativePath, filename: filename, raw: raw, policy: policy, components: preview.Components})
	}
	byPath := make(map[string]prebuiltSystemArtifact, len(artifacts))
	for _, artifact := range artifacts {
		byPath[artifact.path] = artifact
	}
	for _, surface := range manifest.SystemUISurfaces {
		for _, pin := range []struct{ path, sha256, id, kind string }{
			{surface.ServiceArtifactPath, surface.ServiceSHA256, surface.ServiceID, "service"},
			{surface.AppArtifactPath, surface.AppSHA256, surface.AppID, "app"},
		} {
			artifact, found := byPath[pin.path]
			if !found {
				return nil, fmt.Errorf("system UI artifact %s is not selected", pin.path)
			}
			digest := sha256.Sum256(artifact.raw)
			if hex.EncodeToString(digest[:]) != pin.sha256 {
				return nil, fmt.Errorf("system UI artifact %s does not match pinned SHA-256", pin.path)
			}
			componentFound := false
			for _, component := range artifact.components {
				if component.ID == pin.id && component.Kind == pin.kind {
					componentFound = true
				}
			}
			if !componentFound {
				return nil, fmt.Errorf("system UI %s component %s missing from pinned artifact", pin.kind, pin.id)
			}
		}
	}
	sort.Slice(artifacts, func(i, j int) bool { return artifacts[i].path < artifacts[j].path })
	return artifacts, nil
}

// ensureSystemDistributionArtifacts reconciles exactly the finished image-owned
// NAR artifacts selected by the current distribution manifest. The Core no
// longer scans an artifact directory or carries a fixed list of Nelvi apps.
func ensureSystemDistributionArtifacts(store *narstore.Store, distributionDir string, composeDeploymentEnabled ...bool) error {
	if err := ensureEmbeddedCoreApps(store); err != nil {
		return err
	}
	artifacts, err := discoverPrebuiltSystemArtifacts(distributionDir)
	if err != nil {
		return err
	}

	// Remove image-owned artifacts that are no longer selected by the manifest.
	// In particular this also removes the historical nelvi.system.bundle before
	// standalone .napp files claim its former component IDs.
	requireCompose := len(composeDeploymentEnabled) > 0 && composeDeploymentEnabled[0]
	if requireCompose {
		present := false
		for _, artifact := range artifacts {
			if artifact.id == "nelvi.compose" {
				present = true
				break
			}
		}
		if !present {
			return fmt.Errorf("Compose deployment enabled but this distribution does not provide nelvi.compose; configure a trusted deployment package")
		}
	}
	desiredIDs := make(map[string]bool, len(artifacts))
	for _, artifact := range artifacts {
		desiredIDs[artifact.id] = true
	}
	if _, err := store.PruneDistribution(desiredIDs); err != nil {
		return fmt.Errorf("prune obsolete distribution artifacts: %w", err)
	}

	for _, artifact := range artifacts {
		source := "distribution/" + artifact.path
		policy := artifact.policy
		if requireCompose && artifact.id == "nelvi.compose" {
			// A deployment binding overrides optional distro lifecycle flags
			// without changing provenance or disabling other distro rules.
			policy = narstore.ArtifactPolicy{Required: true, Managed: true, DeploymentProtected: true}
		}
		if _, _, err := store.ReconcileDistributionArtifact(artifact.filename, artifact.raw, source, policy); err != nil {
			return fmt.Errorf("reconcile prebuilt distribution artifact %s: %w", artifact.path, err)
		}
	}
	return nil
}

// ensureEmbeddedCoreApps bootstraps the immutable, distribution-independent
// NAPP registry. Registration is kept in the existing NAR store so app runtime
// and authorization remain unchanged; operators can only change assignments.
func ensureEmbeddedCoreApps(store *narstore.Store) error {
	for _, id := range coreapps.IDs() {
		raw, err := coreapps.Artifact(id)
		if err != nil {
			return err
		}
		preview, err := narstore.InspectArtifact(id+".napp", raw)
		if err != nil {
			return fmt.Errorf("validate embedded system app %s: %w", id, err)
		}
		if preview.ID != id || preview.ArtifactKind != "app" {
			return fmt.Errorf("invalid embedded system app identity %s", id)
		}
		if _, _, err := store.ReconcileCoreArtifact(id+".napp", raw); err != nil {
			return fmt.Errorf("reconcile embedded system app %s: %w", id, err)
		}
	}
	return nil
}
