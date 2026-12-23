package bundle

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"nelvi/internal/coremodel"
	"nelvi/internal/registry"
)

const manifestName = "nelvi-bundle.json"
const maxManifestBytes = 1024 * 1024

type LoadResult struct {
	Manifests []registry.LoadedManifest
	Scanned   int
}

func LoadDirectory(root string) (LoadResult, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return LoadResult{}, nil
	}
	info, err := os.Stat(root)
	if errors.Is(err, os.ErrNotExist) {
		return LoadResult{}, nil
	}
	if err != nil {
		return LoadResult{}, err
	}
	if !info.IsDir() {
		return LoadResult{}, fmt.Errorf("bundle path %s is not a directory", root)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return LoadResult{}, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	result := LoadResult{}
	ids := map[string]string{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return LoadResult{}, fmt.Errorf("bundle directory symlink is not allowed: %s", entry.Name())
		}
		manifestPath := filepath.Join(root, entry.Name(), manifestName)
		manifestInfo, err := os.Lstat(manifestPath)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return LoadResult{}, err
		}
		result.Scanned++
		if manifestInfo.Mode()&os.ModeSymlink != 0 || !manifestInfo.Mode().IsRegular() {
			return LoadResult{}, fmt.Errorf("bundle manifest must be a regular file: %s", manifestPath)
		}
		manifest, err := LoadManifest(manifestPath)
		if err != nil {
			return LoadResult{}, err
		}
		if err := ValidateAddonAssets(filepath.Dir(manifestPath), manifest); err != nil {
			return LoadResult{}, err
		}
		documents, err := LoadSchemaDocuments(filepath.Dir(manifestPath), manifest)
		if err != nil {
			return LoadResult{}, err
		}
		if existing, ok := ids[manifest.ID]; ok {
			return LoadResult{}, fmt.Errorf("bundle ID %s is duplicated in %s and %s", manifest.ID, existing, manifestPath)
		}
		ids[manifest.ID] = manifestPath
		result.Manifests = append(result.Manifests, registry.LoadedManifest{Manifest: manifest, Path: filepath.Dir(manifestPath), SchemaDocuments: documents})
	}
	return result, nil
}

func LoadManifest(path string) (coremodel.BundleManifest, error) {
	file, err := os.Open(path)
	if err != nil {
		return coremodel.BundleManifest{}, err
	}
	defer file.Close()
	limited := io.LimitReader(file, maxManifestBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		return coremodel.BundleManifest{}, err
	}
	if len(raw) > maxManifestBytes {
		return coremodel.BundleManifest{}, fmt.Errorf("bundle manifest exceeds %d bytes: %s", maxManifestBytes, path)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var manifest coremodel.BundleManifest
	if err := decoder.Decode(&manifest); err != nil {
		return coremodel.BundleManifest{}, fmt.Errorf("decode %s: %w", path, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return coremodel.BundleManifest{}, fmt.Errorf("manifest contains multiple JSON values: %s", path)
		}
		return coremodel.BundleManifest{}, fmt.Errorf("manifest contains trailing invalid JSON in %s: %w", path, err)
	}
	if err := coremodel.ValidateManifest(manifest); err != nil {
		return coremodel.BundleManifest{}, fmt.Errorf("validate %s: %w", path, err)
	}
	return manifest, nil
}

func ValidateAddonAssets(root string, manifest coremodel.BundleManifest) error {
	for _, addon := range manifest.Addons {
		path, err := SecureAssetPath(root, addon.Entry)
		if err != nil {
			return fmt.Errorf("bundle %s addon %s entry: %w", manifest.ID, addon.ID, err)
		}
		info, err := os.Lstat(path)
		if err != nil {
			return fmt.Errorf("bundle %s addon %s entry missing: %w", manifest.ID, addon.ID, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("bundle %s addon %s entry must be a regular non-symlink file", manifest.ID, addon.ID)
		}
	}
	return nil
}

func SecureAssetPath(root, relative string) (string, error) {
	relative = strings.TrimSpace(relative)
	if relative == "" || filepath.IsAbs(relative) || strings.Contains(relative, "..") || strings.Contains(relative, "\\") {
		return "", fmt.Errorf("invalid relative asset path")
	}
	base, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	current := base
	for _, part := range strings.Split(filepath.Clean(relative), string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("symlink assets are not allowed")
		}
	}
	abs, err := filepath.Abs(current)
	if err != nil {
		return "", err
	}
	prefix := base + string(filepath.Separator)
	if abs != base && !strings.HasPrefix(abs, prefix) {
		return "", fmt.Errorf("asset escapes bundle root")
	}
	return abs, nil
}

const maxSchemaDocumentBytes = 1024 * 1024

// LoadSchemaDocuments loads bundle-owned JSON Schema Draft 2020-12 documents.
// Nelvi deliberately does not implement a JSON-Schema evaluator here.
func LoadSchemaDocuments(root string, manifest coremodel.BundleManifest) ([]registry.LoadedSchemaDocument, error) {
	result := make([]registry.LoadedSchemaDocument, 0, len(manifest.Schemas))
	for _, definition := range manifest.Schemas {
		path, err := SecureAssetPath(root, definition.Path)
		if err != nil {
			return nil, fmt.Errorf("bundle %s schema %s: %w", manifest.ID, definition.ID, err)
		}
		info, err := os.Lstat(path)
		if err != nil {
			return nil, fmt.Errorf("bundle %s schema %s missing: %w", manifest.ID, definition.ID, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("bundle %s schema %s must be a regular file", manifest.ID, definition.ID)
		}
		file, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		raw, readErr := io.ReadAll(io.LimitReader(file, maxSchemaDocumentBytes+1))
		closeErr := file.Close()
		if readErr != nil {
			return nil, readErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if len(raw) > maxSchemaDocumentBytes {
			return nil, fmt.Errorf("bundle %s schema %s exceeds %d bytes", manifest.ID, definition.ID, maxSchemaDocumentBytes)
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var document map[string]any
		if err := decoder.Decode(&document); err != nil {
			return nil, fmt.Errorf("bundle %s schema %s is invalid JSON: %w", manifest.ID, definition.ID, err)
		}
		var trailing any
		if err := decoder.Decode(&trailing); err != io.EOF {
			return nil, fmt.Errorf("bundle %s schema %s contains trailing JSON", manifest.ID, definition.ID)
		}
		if err := validateJSONSchemaDocument(document); err != nil {
			return nil, fmt.Errorf("bundle %s schema %s: %w", manifest.ID, definition.ID, err)
		}
		canonical, err := json.Marshal(document)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(canonical)
		result = append(result, registry.LoadedSchemaDocument{Definition: definition, Document: document, SHA256: hex.EncodeToString(sum[:])})
	}
	return result, nil
}

func validateJSONSchemaDocument(document map[string]any) error {
	draft, _ := document["$schema"].(string)
	if draft != registry.JSONSchemaDraft202012 {
		return fmt.Errorf("$schema must be %s", registry.JSONSchemaDraft202012)
	}
	if id, exists := document["$id"]; exists {
		value, ok := id.(string)
		if !ok || strings.TrimSpace(value) == "" {
			return fmt.Errorf("$id must be a non-empty string when present")
		}
	}
	return walkJSONSchemaRefs(document)
}

func walkJSONSchemaRefs(value any) error {
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			if key == "$ref" {
				ref, ok := child.(string)
				if !ok || ref == "" || !strings.HasPrefix(ref, "#") {
					return fmt.Errorf("external $ref values are not allowed in Schema Registry v1")
				}
			}
			if err := walkJSONSchemaRefs(child); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range typed {
			if err := walkJSONSchemaRefs(child); err != nil {
				return err
			}
		}
	}
	return nil
}
