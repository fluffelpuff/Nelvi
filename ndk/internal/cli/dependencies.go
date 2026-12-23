package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"nelvi/internal/nar"
	"nelvi/internal/narsource"
)

// dependencyResult is a CLI diagnostic projection. The dependency contract
// itself always remains nar.ServiceDependency; no parallel manifest type is
// introduced here.
type dependencyResult struct {
	OwnerID         string   `json:"ownerId"`
	ServiceID       string   `json:"serviceId"`
	RequiredVersion string   `json:"requiredVersion,omitempty"`
	ResolvedVersion string   `json:"resolvedVersion,omitempty"`
	Methods         []string `json:"methods"`
	Artifact        string   `json:"artifact,omitempty"`
	Status          string   `json:"status"`
	Detail          string   `json:"detail,omitempty"`
}

type dependencyOwner struct {
	document *nar.Document
	kind     string
}

type dependencyReport struct {
	Source       string             `json:"source"`
	ArtifactRoot string             `json:"artifactRoot,omitempty"`
	Dependencies []dependencyResult `json:"dependencies"`
	Resolved     int                `json:"resolved"`
	Unresolved   int                `json:"unresolved"`
}

func readDependencySource(source string) (*nar.Document, error) {
	info, err := os.Stat(source)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nar.ReadFile(source)
	}
	_, extension, err := sourceArtifactInfo(source)
	if err != nil {
		return nil, err
	}
	if extension == nar.ExtensionService {
		return narsource.BuildService(source)
	}
	return narsource.BuildApp(source)
}

func dependencyOwners(document *nar.Document) ([]dependencyOwner, error) {
	if document == nil {
		return nil, errors.New("dependency source is empty")
	}
	switch document.Format {
	case nar.FormatApp:
		if document.App == nil {
			return nil, errors.New("app artifact has no app specification")
		}
		return []dependencyOwner{{document: document, kind: "app"}}, nil
	case nar.FormatService:
		if document.Service == nil {
			return nil, errors.New("service artifact has no service specification")
		}
		return []dependencyOwner{{document: document, kind: "service"}}, nil
	case nar.FormatBundle:
		if document.Bundle == nil {
			return nil, errors.New("bundle artifact has no bundle specification")
		}
		owners := make([]dependencyOwner, 0, len(document.Bundle.Components))
		for _, component := range document.Bundle.Components {
			nested, err := nar.Decode(component.Artifact)
			if err != nil {
				return nil, fmt.Errorf("decode bundled component %s: %w", component.ID, err)
			}
			kind := ""
			switch nested.Format {
			case nar.FormatApp:
				kind = "app"
			case nar.FormatService:
				kind = "service"
			}
			if kind != "" {
				owners = append(owners, dependencyOwner{document: nested, kind: kind})
			}
		}
		return owners, nil
	default:
		return nil, fmt.Errorf("dependency resolution is not supported for NAR format %s", document.Format)
	}
}

func ownerDependencies(owner dependencyOwner) []nar.ServiceDependency {
	if owner.document == nil {
		return nil
	}
	if owner.document.App != nil {
		return owner.document.App.ServiceDependencies
	}
	if owner.document.Service != nil {
		return owner.document.Service.ServiceDependencies
	}
	return nil
}

func loadServiceArtifacts(root string) (map[string][]*nar.Document, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, errors.New("artifact directory is required")
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("artifact path must be a directory: %s", root)
	}
	byID := make(map[string][]*nar.Document)
	count := 0
	err = filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if path != root && (entry.Name() == ".git" || entry.Name() == "node_modules" || entry.Name() == ".venv") {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 || !strings.EqualFold(filepath.Ext(entry.Name()), nar.ExtensionService) {
			return nil
		}
		count++
		if count > nar.MaxComponents*4 {
			return fmt.Errorf("artifact directory contains more than %d service artifacts", nar.MaxComponents*4)
		}
		document, err := nar.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read service artifact %s: %w", path, err)
		}
		if document.Format != nar.FormatService || document.Service == nil {
			return fmt.Errorf("artifact %s is not a service", path)
		}
		byID[document.ID] = append(byID[document.ID], document)
		return nil
	})
	if err != nil {
		return nil, err
	}
	for id := range byID {
		sort.Slice(byID[id], func(i, j int) bool {
			if byID[id][i].Version == byID[id][j].Version {
				return byID[id][i].ID < byID[id][j].ID
			}
			return byID[id][i].Version < byID[id][j].Version
		})
	}
	return byID, nil
}

// validateDependencyPair delegates API-method and permission compatibility to
// the canonical NAR bundle validator, which is already the authoritative
// cross-component validator used by Nelvi Core.
func validateDependencyPair(owner, target *nar.Document) error {
	if owner == nil || target == nil || target.Format != nar.FormatService || target.Service == nil {
		return errors.New("dependency target is not a valid service artifact")
	}
	ownerComponent, err := nar.Embed(owner)
	if err != nil {
		return fmt.Errorf("embed dependency owner: %w", err)
	}
	targetComponent, err := nar.Embed(target)
	if err != nil {
		return fmt.Errorf("embed dependency target: %w", err)
	}
	bundle := nar.NewDocument(nar.FormatBundle, "org.nelvi.ndk.dependency-check", "1.0.0", "NDK dependency check")
	bundle.Bundle = &nar.BundleSpec{Components: []nar.EmbeddedComponent{ownerComponent, targetComponent}}
	return bundle.Validate()
}

func resolveDependencyReport(source, artifactRoot string, document *nar.Document) (dependencyReport, error) {
	owners, err := dependencyOwners(document)
	if err != nil {
		return dependencyReport{}, err
	}
	report := dependencyReport{Source: source, ArtifactRoot: artifactRoot, Dependencies: []dependencyResult{}}
	var candidates map[string][]*nar.Document
	if strings.TrimSpace(artifactRoot) != "" {
		candidates, err = loadServiceArtifacts(artifactRoot)
		if err != nil {
			return dependencyReport{}, err
		}
	}
	for _, owner := range owners {
		for _, dependency := range ownerDependencies(owner) {
			result := dependencyResult{
				OwnerID: owner.document.ID, ServiceID: dependency.ServiceID,
				RequiredVersion: dependency.Version, Methods: append([]string(nil), dependency.Methods...),
				Status: "declared",
			}
			if candidates == nil {
				result.Detail = "dependency is declared; pass --artifacts DIR to resolve local service artifacts"
				report.Dependencies = append(report.Dependencies, result)
				continue
			}
			matches := candidates[dependency.ServiceID]
			if dependency.Version != "" {
				filtered := make([]*nar.Document, 0, len(matches))
				for _, candidate := range matches {
					if candidate.Version == dependency.Version {
						filtered = append(filtered, candidate)
					}
				}
				matches = filtered
			}
			switch len(matches) {
			case 0:
				result.Status = "missing"
				result.Detail = "no matching .nservice artifact was found"
			case 1:
				result.ResolvedVersion = matches[0].Version
				result.Artifact = matches[0].ID + "@" + matches[0].Version
				if err := validateDependencyPair(owner.document, matches[0]); err != nil {
					result.Status = "incompatible"
					result.Detail = err.Error()
				} else {
					result.Status = "resolved"
					result.Detail = "resolved with canonical NAR API and permission validation"
				}
			default:
				result.Status = "ambiguous"
				result.Detail = fmt.Sprintf("%d matching artifacts were found; use an exact dependency version or remove duplicate artifacts", len(matches))
			}
			report.Dependencies = append(report.Dependencies, result)
		}
	}
	for _, result := range report.Dependencies {
		if result.Status == "resolved" {
			report.Resolved++
		} else if result.Status != "declared" {
			report.Unresolved++
		}
	}
	return report, nil
}

func dependencies(args []string, out io.Writer) error {
	fs := newFlags("dependencies")
	source := fs.String("source", ".", "source project directory or NAR artifact")
	artifacts := fs.String("artifacts", "", "directory containing candidate .nservice artifacts")
	jsonOutput := fs.Bool("json", false, "print machine-readable dependency report")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: ndk dependencies [--source DIR|ARTIFACT] [--artifacts DIR] [--json]")
	}
	document, err := readDependencySource(*source)
	if err != nil {
		return err
	}
	report, err := resolveDependencyReport(*source, *artifacts, document)
	if err != nil {
		return err
	}
	if *jsonOutput {
		payload, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintln(out, string(payload))
	} else if len(report.Dependencies) == 0 {
		_, _ = fmt.Fprintf(out, "No service dependencies declared by %s.\n", document.ID)
	} else {
		for _, result := range report.Dependencies {
			_, _ = fmt.Fprintf(out, "%s %s -> %s", strings.ToUpper(result.Status), result.OwnerID, result.ServiceID)
			if result.ResolvedVersion != "" {
				_, _ = fmt.Fprintf(out, " @ %s", result.ResolvedVersion)
			}
			if result.Detail != "" {
				_, _ = fmt.Fprintf(out, ": %s", result.Detail)
			}
			_, _ = fmt.Fprintln(out)
		}
		_, _ = fmt.Fprintf(out, "Dependencies: %d resolved, %d unresolved\n", report.Resolved, report.Unresolved)
	}
	if report.Unresolved > 0 {
		return fmt.Errorf("dependency resolution failed: %d unresolved dependency(ies)", report.Unresolved)
	}
	return nil
}
