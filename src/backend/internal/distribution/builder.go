package distribution

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"nelvi/internal/nar"
)

type BuiltArtifact struct {
	Path    string
	ID      string
	Version string
	Format  string
}

type BuildResult struct {
	Manifest       Manifest
	Artifacts      []BuiltArtifact
	BrandingAssets []string
}

// Build validates a distribution source directory and materializes only the
// artifacts selected by distribution.json into a clean runtime distribution.
// The emitted manifest is normalized JSON and artifact bytes are copied
// unchanged so identical inputs produce identical output contents.
func Build(sourceRoot, outputRoot string) (BuildResult, error) {
	sourceRoot = strings.TrimSpace(sourceRoot)
	outputRoot = strings.TrimSpace(outputRoot)
	if sourceRoot == "" {
		return BuildResult{}, fmt.Errorf("distribution source directory is required")
	}
	if outputRoot == "" {
		return BuildResult{}, fmt.Errorf("distribution output directory is required")
	}

	sourceAbs, err := filepath.Abs(sourceRoot)
	if err != nil {
		return BuildResult{}, fmt.Errorf("resolve distribution source directory: %w", err)
	}
	outputAbs, err := filepath.Abs(outputRoot)
	if err != nil {
		return BuildResult{}, fmt.Errorf("resolve distribution output directory: %w", err)
	}
	if isFilesystemRoot(outputAbs) {
		return BuildResult{}, fmt.Errorf("distribution output directory must not be a filesystem root")
	}
	if sameOrNestedPath(sourceAbs, outputAbs) || sameOrNestedPath(outputAbs, sourceAbs) {
		return BuildResult{}, fmt.Errorf("distribution source and output directories must be disjoint")
	}

	manifest, err := Load(sourceAbs)
	if err != nil {
		return BuildResult{}, err
	}

	brandingBytes := make(map[string][]byte)
	for _, asset := range []struct {
		value string
		kind  string
	}{{manifest.Branding.Logo, "logo"}, {manifest.Branding.Icon, "icon"}} {
		path, rel, err := BrandingAssetPath(sourceAbs, asset.value, asset.kind)
		if err != nil {
			return BuildResult{}, fmt.Errorf("resolve distribution branding %s: %w", asset.kind, err)
		}
		if _, exists := brandingBytes[rel]; exists {
			continue
		}
		info, err := os.Lstat(path)
		if err != nil {
			return BuildResult{}, fmt.Errorf("stat distribution branding asset %s: %w", rel, err)
		}
		if !info.Mode().IsRegular() {
			return BuildResult{}, fmt.Errorf("distribution branding asset %s must be a regular file", rel)
		}
		if info.Size() > 4*1024*1024 {
			return BuildResult{}, fmt.Errorf("distribution branding asset %s exceeds 4 MiB", rel)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return BuildResult{}, fmt.Errorf("read distribution branding asset %s: %w", rel, err)
		}
		brandingBytes[rel] = raw
		switch asset.kind {
		case "logo":
			manifest.Branding.Logo = rel
		case "icon":
			manifest.Branding.Icon = rel
		}
	}

	artifacts := make([]BuiltArtifact, 0, len(manifest.Artifacts))
	artifactIDs := make(map[string]string, len(manifest.Artifacts))
	componentIDs := make(map[string]string)
	artifactBytes := make(map[string][]byte, len(manifest.Artifacts))

	for index, selected := range manifest.Artifacts {
		path, rel, err := ArtifactPath(sourceAbs, selected.Path)
		if err != nil {
			return BuildResult{}, fmt.Errorf("resolve distribution artifact %s: %w", selected.Path, err)
		}
		manifest.Artifacts[index].Path = rel
		info, err := os.Lstat(path)
		if err != nil {
			return BuildResult{}, fmt.Errorf("stat distribution artifact %s: %w", rel, err)
		}
		if !info.Mode().IsRegular() {
			return BuildResult{}, fmt.Errorf("distribution artifact %s must be a regular file", rel)
		}
		doc, err := nar.ReadFile(path)
		if err != nil {
			return BuildResult{}, fmt.Errorf("validate distribution artifact %s: %w", rel, err)
		}
		if previous, exists := artifactIDs[doc.ID]; exists {
			return BuildResult{}, fmt.Errorf("distribution artifacts %s and %s use duplicate artifact id %s", previous, rel, doc.ID)
		}
		artifactIDs[doc.ID] = rel

		for _, componentID := range componentIDsFor(doc) {
			if previous, exists := componentIDs[componentID]; exists {
				return BuildResult{}, fmt.Errorf("distribution artifacts %s and %s provide component %s more than once", previous, rel, componentID)
			}
			componentIDs[componentID] = rel
		}

		raw, err := os.ReadFile(path)
		if err != nil {
			return BuildResult{}, fmt.Errorf("read distribution artifact %s: %w", rel, err)
		}
		artifactBytes[rel] = raw
		artifacts = append(artifacts, BuiltArtifact{Path: rel, ID: doc.ID, Version: doc.Version, Format: doc.Format})
	}

	parent := filepath.Dir(outputAbs)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return BuildResult{}, fmt.Errorf("create distribution output parent: %w", err)
	}
	tempRoot, err := os.MkdirTemp(parent, ".nelvi-distribution-*")
	if err != nil {
		return BuildResult{}, fmt.Errorf("create temporary distribution output: %w", err)
	}
	keepTemp := false
	defer func() {
		if !keepTemp {
			_ = os.RemoveAll(tempRoot)
		}
	}()

	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return BuildResult{}, fmt.Errorf("encode distribution manifest: %w", err)
	}
	manifestBytes = append(manifestBytes, '\n')
	if err := os.WriteFile(filepath.Join(tempRoot, ManifestFilename), manifestBytes, 0o644); err != nil {
		return BuildResult{}, fmt.Errorf("write distribution manifest: %w", err)
	}

	brandingPaths := make([]string, 0, len(brandingBytes))
	for rel := range brandingBytes {
		brandingPaths = append(brandingPaths, rel)
	}
	sort.Strings(brandingPaths)
	for _, rel := range brandingPaths {
		destination := filepath.Join(tempRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
			return BuildResult{}, fmt.Errorf("create distribution branding directory for %s: %w", rel, err)
		}
		if err := os.WriteFile(destination, brandingBytes[rel], 0o644); err != nil {
			return BuildResult{}, fmt.Errorf("write distribution branding asset %s: %w", rel, err)
		}
	}

	paths := make([]string, 0, len(artifactBytes))
	for rel := range artifactBytes {
		paths = append(paths, rel)
	}
	sort.Strings(paths)
	for _, rel := range paths {
		destination := filepath.Join(tempRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
			return BuildResult{}, fmt.Errorf("create distribution artifact directory for %s: %w", rel, err)
		}
		if err := os.WriteFile(destination, artifactBytes[rel], 0o644); err != nil {
			return BuildResult{}, fmt.Errorf("write distribution artifact %s: %w", rel, err)
		}
	}

	if err := os.RemoveAll(outputAbs); err != nil {
		return BuildResult{}, fmt.Errorf("replace distribution output %s: %w", outputAbs, err)
	}
	if err := os.Rename(tempRoot, outputAbs); err != nil {
		return BuildResult{}, fmt.Errorf("publish distribution output %s: %w", outputAbs, err)
	}
	keepTemp = true

	return BuildResult{Manifest: manifest, Artifacts: artifacts, BrandingAssets: brandingPaths}, nil
}

func componentIDsFor(doc *nar.Document) []string {
	if doc.Bundle == nil {
		return []string{doc.ID}
	}
	ids := make([]string, 0, len(doc.Bundle.Components))
	for _, component := range doc.Bundle.Components {
		ids = append(ids, component.ID)
	}
	return ids
}

func isFilesystemRoot(path string) bool {
	return filepath.Clean(path) == filepath.Dir(filepath.Clean(path))
}

func sameOrNestedPath(parent, candidate string) bool {
	rel, err := filepath.Rel(parent, candidate)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
