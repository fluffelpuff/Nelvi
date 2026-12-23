package narsource

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"

	"nelvi/internal/nar"
)

const ServiceSourceSchema = "nelvi.service-source/v1"

// ServiceManifest is build-time packaging metadata around the canonical NAR
// ServiceSpec. Runtime declarations are decoded directly into nar.ServiceSpec;
// the NDK does not maintain a parallel service contract.
type ServiceManifest struct {
	Schema      string              `json:"schema"`
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Version     string              `json:"version"`
	Publisher   string              `json:"publisher"`
	Description string              `json:"description"`
	Permissions []string            `json:"permissions,omitempty"`
	Files       []ServiceSourceFile `json:"files"`
	Service     nar.ServiceSpec     `json:"service"`
}

// ServiceSourceFile adds only the local source path and optional media type to
// the canonical container file mapping. Resource, path and executable are the
// same nar.ServiceContainerFile fields used by the runtime artifact.
type ServiceSourceFile struct {
	nar.ServiceContainerFile
	Source    string `json:"source"`
	MediaType string `json:"mediaType,omitempty"`
}

// ReadServiceManifest reads the source packaging manifest. The canonical NAR
// validator remains authoritative for all service runtime/API constraints.
func ReadServiceManifest(sourceDir string) (ServiceManifest, error) {
	sourceDir = strings.TrimSpace(sourceDir)
	if sourceDir == "" {
		return ServiceManifest{}, fmt.Errorf("service source directory is required")
	}
	raw, err := os.ReadFile(filepath.Join(sourceDir, "service.json"))
	if err != nil {
		return ServiceManifest{}, fmt.Errorf("read service.json: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var manifest ServiceManifest
	if err := decoder.Decode(&manifest); err != nil {
		return ServiceManifest{}, fmt.Errorf("decode service.json: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return ServiceManifest{}, fmt.Errorf("service.json must contain exactly one JSON value")
	}
	if manifest.Schema != ServiceSourceSchema {
		return ServiceManifest{}, fmt.Errorf("unsupported service source schema %q", manifest.Schema)
	}
	for label, value := range map[string]string{
		"id": manifest.ID, "name": manifest.Name, "version": manifest.Version,
		"publisher": manifest.Publisher, "description": manifest.Description,
	} {
		if strings.TrimSpace(value) == "" {
			return ServiceManifest{}, fmt.Errorf("service.json requires %s", label)
		}
	}
	if !nar.ValidIdentifier(manifest.ID) {
		return ServiceManifest{}, fmt.Errorf("service.json has invalid id %q", manifest.ID)
	}
	if !nar.ValidVersion(manifest.Version) {
		return ServiceManifest{}, fmt.Errorf("service.json has invalid version %q", manifest.Version)
	}
	if manifest.Service.Execution != "container" {
		return ServiceManifest{}, fmt.Errorf("service.json service.execution must be container")
	}
	if manifest.Service.Container == nil {
		return ServiceManifest{}, fmt.Errorf("service.json service.container is required")
	}
	if len(manifest.Service.Container.Files) != 0 {
		return ServiceManifest{}, fmt.Errorf("service.container.files is generated from the top-level files mapping; remove it from service.json")
	}
	if !nar.SupportedContainerRuntime(manifest.Service.Runtime) {
		return ServiceManifest{}, fmt.Errorf("unsupported service runtime %q (supported: go, node, python, php, binary, system-image)", manifest.Service.Runtime)
	}
	if !nar.ValidIdentifier(manifest.Service.Entry) {
		return ServiceManifest{}, fmt.Errorf("service.json has invalid service.entry resource %q", manifest.Service.Entry)
	}
	if len(manifest.Files) == 0 {
		return ServiceManifest{}, fmt.Errorf("service.json requires at least one source file")
	}
	if len(manifest.Files) > nar.MaxResources {
		return ServiceManifest{}, fmt.Errorf("service.json file count exceeds %d", nar.MaxResources)
	}
	seenResources := map[string]bool{}
	seenPaths := map[string]bool{}
	seenSources := map[string]bool{}
	entryFound := false
	for i, file := range manifest.Files {
		if !nar.ValidIdentifier(file.Resource) || seenResources[file.Resource] {
			return ServiceManifest{}, fmt.Errorf("service.json files[%d] has invalid or duplicate resource %q", i, file.Resource)
		}
		if strings.TrimSpace(file.Source) == "" || strings.TrimSpace(file.Path) == "" {
			return ServiceManifest{}, fmt.Errorf("service.json files[%d] requires source and container path", i)
		}
		if seenPaths[file.Path] {
			return ServiceManifest{}, fmt.Errorf("service.json repeats container path %q", file.Path)
		}
		if seenSources[filepath.Clean(file.Source)] {
			return ServiceManifest{}, fmt.Errorf("service.json repeats source path %q", file.Source)
		}
		seenResources[file.Resource] = true
		seenPaths[file.Path] = true
		seenSources[filepath.Clean(file.Source)] = true
		if file.Resource == manifest.Service.Entry {
			entryFound = true
		}
	}
	if !entryFound {
		return ServiceManifest{}, fmt.Errorf("service.entry %q is not listed in files", manifest.Service.Entry)
	}
	if manifest.Service.Runtime == "system-image" && (len(manifest.Files) != 1 || manifest.Files[0].Executable) {
		return ServiceManifest{}, fmt.Errorf("system-image manifests require exactly one non-executable descriptor resource, not image files")
	}
	return manifest, nil
}

// BuildService compiles source files into canonical NAR resources and delegates
// all runtime validation to the existing nar.Document validator.
func BuildService(sourceDir string) (*nar.Document, error) {
	manifest, err := ReadServiceManifest(sourceDir)
	if err != nil {
		return nil, err
	}
	resources := make([]nar.Resource, 0, len(manifest.Files))
	containerFiles := make([]nar.ServiceContainerFile, 0, len(manifest.Files))
	for _, file := range manifest.Files {
		path, err := serviceSourceFilePath(sourceDir, file.Source)
		if err != nil {
			return nil, fmt.Errorf("service file %s: %w", file.Resource, err)
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("stat service file %s: %w", file.Source, err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("service file %s must be a regular file", file.Source)
		}
		if info.Size() > nar.MaxResourceBytes {
			return nil, fmt.Errorf("service file %s exceeds %d bytes", file.Source, nar.MaxResourceBytes)
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read service file %s: %w", file.Source, err)
		}
		mediaType := strings.TrimSpace(file.MediaType)
		if mediaType == "" {
			mediaType = mime.TypeByExtension(filepath.Ext(file.Source))
		}
		if mediaType == "" {
			mediaType = "application/octet-stream"
		}
		// A declared NAR PHP worker executes through the existing Core worker
		// runtime, which requires a resource of type "php". Container source
		// files remain "source" and use the same canonical NAR resource list.
		resourceType := "source"
		for _, worker := range manifest.Service.Workers {
			if worker.Entry == file.Resource && worker.Runtime == "php" {
				resourceType = "php"
				break
			}
		}
		resources = append(resources, nar.NewResource(file.Resource, resourceType, mediaType, content))
		if manifest.Service.Runtime != "system-image" {
			containerFiles = append(containerFiles, file.ServiceContainerFile)
		}
	}

	service := manifest.Service
	// JSON decodes untyped configuration defaults as float64. Normalize
	// through the existing NAR configuration validator so integer defaults
	// remain encodable in NAR v1's deterministic integer-only CBOR subset.
	for i, field := range service.Configuration {
		if field.Default == nil {
			continue
		}
		values, validateErr := nar.ValidateServiceConfiguration([]nar.ServiceConfigField{field}, nil)
		if validateErr != nil {
			return nil, fmt.Errorf("normalize configuration default %s: %w", field.Key, validateErr)
		}
		value := values[field.Key]
		if number, ok := value.(float64); ok {
			// Canonical NAR v1 does not support fractional CBOR floats.
			// Do not silently round an application's declared default.
			if number != float64(int64(number)) || number < -9223372036854775808.0 || number >= 9223372036854775808.0 {
				return nil, fmt.Errorf("configuration default %s cannot be encoded in NAR v1 (fractional number)", field.Key)
			}
			value = int64(number)
		}
		service.Configuration[i].Default = value
	}
	if service.Container == nil {
		return nil, fmt.Errorf("service.json service.container is required")
	}
	service.Container.Files = containerFiles
	doc := nar.NewDocument(nar.FormatService, manifest.ID, manifest.Version, manifest.Name)
	doc.Metadata.Publisher = manifest.Publisher
	doc.Metadata.Description = manifest.Description
	doc.Permissions = append([]string(nil), manifest.Permissions...)
	doc.Resources = resources
	doc.Service = &service
	if err := doc.Validate(); err != nil {
		return nil, fmt.Errorf("validate built service: %w", err)
	}
	return doc, nil
}

func BuildServiceBytes(sourceDir string) ([]byte, *nar.Document, error) {
	doc, err := BuildService(sourceDir)
	if err != nil {
		return nil, nil, err
	}
	raw, err := nar.Encode(doc)
	if err != nil {
		return nil, nil, fmt.Errorf("encode service: %w", err)
	}
	return raw, doc, nil
}

func serviceSourceFilePath(sourceDir, relative string) (string, error) {
	path, err := appResourcePath(sourceDir, relative)
	if err != nil {
		return "", err
	}
	rootAbs, err := filepath.Abs(sourceDir)
	if err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("source path %q resolves outside the service project", relative)
	}
	return resolved, nil
}
