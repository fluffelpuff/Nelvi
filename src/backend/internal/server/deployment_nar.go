package server

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
)

type deploymentArtifact struct {
	path    string
	name    string
	raw     []byte
	preview narstore.ArtifactPreview
}

func recognizedNARExtension(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case nar.ExtensionApp, nar.ExtensionService, nar.ExtensionAddon, nar.ExtensionBundle:
		return true
	default:
		return false
	}
}

func expandManagedArtifactPaths(configured []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, configuredPath := range configured {
		configuredPath = strings.TrimSpace(configuredPath)
		if configuredPath == "" {
			continue
		}
		abs, err := filepath.Abs(configuredPath)
		if err != nil {
			return nil, fmt.Errorf("managed NAR artifact path %q: %w", configuredPath, err)
		}
		info, err := os.Stat(abs)
		if err != nil {
			return nil, fmt.Errorf("managed NAR artifact %s: %w", abs, err)
		}
		if info.IsDir() {
			entries, err := os.ReadDir(abs)
			if err != nil {
				return nil, fmt.Errorf("managed NAR artifact directory %s: %w", abs, err)
			}
			for _, entry := range entries {
				if entry.IsDir() || !recognizedNARExtension(entry.Name()) {
					continue
				}
				path := filepath.Join(abs, entry.Name())
				if !seen[path] {
					seen[path] = true
					out = append(out, path)
				}
			}
			continue
		}
		if !recognizedNARExtension(abs) {
			return nil, fmt.Errorf("managed NAR artifact %s must use .napp, .nservice, .naddon or .nbundle", abs)
		}
		if !seen[abs] {
			seen[abs] = true
			out = append(out, abs)
		}
	}
	sort.Strings(out)
	return out, nil
}

// reconcileDeploymentNARArtifacts makes NELVI_MANAGED_ARTIFACTS the desired
// deployment state. Paths can point at individual NAR v1 artifacts or at a
// directory whose direct child artifacts are reconciled. Missing/invalid
// configured paths fail startup rather than silently weakening the deployment.
func reconcileDeploymentNARArtifacts(store *narstore.Store, configured []string) error {
	paths, err := expandManagedArtifactPaths(configured)
	if err != nil {
		return err
	}
	artifacts := make([]deploymentArtifact, 0, len(paths))
	ids := map[string]string{}
	components := map[string]string{}
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read managed NAR artifact %s: %w", path, err)
		}
		preview, err := narstore.InspectArtifact(filepath.Base(path), raw)
		if err != nil {
			return fmt.Errorf("validate managed NAR artifact %s: %w", path, err)
		}
		if previous, exists := ids[preview.ID]; exists {
			return fmt.Errorf("managed NAR artifact id %s is configured more than once: %s and %s", preview.ID, previous, path)
		}
		ids[preview.ID] = path
		for _, component := range preview.Components {
			if previous, exists := components[component.ID]; exists {
				return fmt.Errorf("managed NAR component id %s is configured by both %s and %s", component.ID, previous, path)
			}
			components[component.ID] = path
		}
		artifacts = append(artifacts, deploymentArtifact{path: path, name: filepath.Base(path), raw: raw, preview: preview})
	}

	desired := make(map[string]bool, len(artifacts))
	for _, artifact := range artifacts {
		desired[artifact.preview.ID] = true
	}
	if _, err := store.PruneDeployment(desired); err != nil {
		return fmt.Errorf("prune deployment-managed NAR artifacts: %w", err)
	}
	for _, artifact := range artifacts {
		if _, err := store.InstallDeployment(artifact.name, artifact.raw, artifact.path); err != nil {
			return fmt.Errorf("install deployment-managed NAR artifact %s: %w", artifact.path, err)
		}
	}
	return nil
}
