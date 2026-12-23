package narsource

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"nelvi/internal/nar"
)

const AppSourceSchema = "nelvi.app-source/v1"

type AppManifest struct {
	Type                string                  `json:"type,omitempty"`
	Native              *nar.NativeAppSpec      `json:"native,omitempty"`
	NativeBuild         *NativeBuildSource      `json:"nativeBuild,omitempty"`
	NativeInstall       *nar.NativeInstallSpec  `json:"nativeInstall,omitempty"`
	IconFile            string                  `json:"iconFile,omitempty"`
	Schema              string                  `json:"schema"`
	ID                  string                  `json:"id"`
	Name                string                  `json:"name"`
	Version             string                  `json:"version"`
	Publisher           string                  `json:"publisher"`
	Description         string                  `json:"description"`
	Icon                string                  `json:"icon"`
	Entry               string                  `json:"entry"`
	LaunchPermission    string                  `json:"launchPermission"`
	Permissions         []string                `json:"permissions"`
	SingleInstance      bool                    `json:"singleInstance"`
	GuestAccess         bool                    `json:"guestAccess,omitempty"`
	Targets             []string                `json:"targets,omitempty"`
	Delivery            string                  `json:"delivery,omitempty"`
	DefaultLocale       string                  `json:"defaultLocale,omitempty"`
	Locales             map[string]string       `json:"locales,omitempty"`
	Windows             []WindowDefinition      `json:"windows"`
	FileAssociations    []nar.FileAssociation   `json:"fileAssociations,omitempty"`
	PickFileOnLaunch    bool                    `json:"pickFileOnLaunch,omitempty"`
	OAuthIntegrations   []nar.OAuthIntegration  `json:"oauthIntegrations,omitempty"`
	ServiceDependencies []nar.ServiceDependency `json:"serviceDependencies,omitempty"`
}

type WindowDefinition struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	Initial       bool   `json:"initial"`
	Singleton     bool   `json:"singleton"`
	Width         uint64 `json:"width,omitempty"`
	Height        uint64 `json:"height,omitempty"`
	MinWidth      uint64 `json:"minWidth,omitempty"`
	MinHeight     uint64 `json:"minHeight,omitempty"`
	Resizable     *bool  `json:"resizable,omitempty"`
	AllowMaximize *bool  `json:"allowMaximize,omitempty"`
	Controls      string `json:"controls,omitempty"`
	ResizeWidth   *bool  `json:"resizeWidth,omitempty"`
	ResizeHeight  *bool  `json:"resizeHeight,omitempty"`
	Fixed         *bool  `json:"fixed,omitempty"`
}

// ReadAppManifest validates the repository-level app source package metadata.
// It is intentionally a build-time concern and is not imported by the Nelvi core runtime.
func ReadAppManifest(sourceDir string) (AppManifest, error) {
	sourceDir = strings.TrimSpace(sourceDir)
	if sourceDir == "" {
		return AppManifest{}, fmt.Errorf("app source directory is required")
	}
	raw, err := os.ReadFile(filepath.Join(sourceDir, "app.json"))
	if err != nil {
		return AppManifest{}, fmt.Errorf("read app.json: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var manifest AppManifest
	if err := decoder.Decode(&manifest); err != nil {
		return AppManifest{}, fmt.Errorf("decode app.json: %w", err)
	}
	if manifest.Schema != AppSourceSchema {
		return AppManifest{}, fmt.Errorf("unsupported app source schema %q", manifest.Schema)
	}
	for label, value := range map[string]string{
		"id": manifest.ID, "name": manifest.Name, "version": manifest.Version,
		"publisher": manifest.Publisher, "description": manifest.Description,
		"icon": manifest.Icon, "launchPermission": manifest.LaunchPermission,
	} {
		if strings.TrimSpace(value) == "" {
			return AppManifest{}, fmt.Errorf("app.json requires %s", label)
		}
	}
	if manifest.Type == nar.AppTypeNativeLinux {
		if decoder.Decode(new(any)) != io.EOF {
			return AppManifest{}, fmt.Errorf("trailing native app manifest data")
		}
		if len(manifest.ServiceDependencies)+len(manifest.OAuthIntegrations)+len(manifest.FileAssociations) > 0 || manifest.PickFileOnLaunch {
			return AppManifest{}, fmt.Errorf("native app cannot declare unrelated execution contracts")
		}
		if manifest.Native == nil || manifest.Entry != "" {
			return AppManifest{}, fmt.Errorf("native app requires native declaration and no entry")
		}
		if manifest.NativeInstall != nil {
			if manifest.NativeBuild != nil {
				return AppManifest{}, fmt.Errorf("nativeInstall and nativeBuild are mutually exclusive")
			}
		} else if manifest.NativeBuild != nil {
			if manifest.Native.Image != "" || manifest.Native.ImageID != "" {
				return AppManifest{}, fmt.Errorf("native build and registry image declarations are mutually exclusive")
			}
			_, ref, err := manifest.NativeBuild.resource(sourceDir)
			if err != nil {
				return AppManifest{}, err
			}
			manifest.Native.Image = ref
		} else if nar.IsNativeBuildReference(manifest.Native.Image) {
			return AppManifest{}, fmt.Errorf("nativeBuild source is required")
		}
		if manifest.NativeInstall != nil {
			if err := manifest.Native.ValidateInstall(*manifest.NativeInstall); err != nil {
				return AppManifest{}, err
			}
		} else if err := manifest.Native.Validate(); err != nil {
			return AppManifest{}, err
		}
	} else if manifest.Type != "" || manifest.NativeInstall != nil || manifest.NativeBuild != nil || manifest.Native != nil || manifest.IconFile != "" || !isNexaEntry(manifest.Entry) {
		return AppManifest{}, fmt.Errorf("invalid app type, or entry is not a Nexa source file (.nxsh)")
	}
	if len(manifest.Windows) == 0 {
		return AppManifest{}, fmt.Errorf("app.json requires at least one window")
	}
	for i, window := range manifest.Windows {
		if strings.TrimSpace(window.ID) == "" || strings.TrimSpace(window.Title) == "" {
			return AppManifest{}, fmt.Errorf("app.json window %d requires id and title", i)
		}
	}
	for i, association := range manifest.FileAssociations {
		if len(association.MIMETypes) == 0 && len(association.Extensions) == 0 {
			return AppManifest{}, fmt.Errorf("app.json fileAssociations[%d] requires mimeTypes or extensions", i)
		}
		for _, value := range association.MIMETypes {
			value = strings.ToLower(strings.TrimSpace(value))
			if !strings.Contains(value, "/") || strings.ContainsAny(value, " \t\r\n") || strings.HasPrefix(value, "/") || strings.HasSuffix(value, "/") {
				return AppManifest{}, fmt.Errorf("app.json fileAssociations[%d] has invalid MIME type %q", i, value)
			}
		}
		for _, value := range association.Extensions {
			value = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(value)), ".")
			if value == "" || strings.ContainsAny(value, "/\\ \t\r\n") {
				return AppManifest{}, fmt.Errorf("app.json fileAssociations[%d] has invalid extension %q", i, value)
			}
		}
	}
	if err := nar.ValidateOAuthIntegrations(manifest.OAuthIntegrations, manifest.Permissions, manifest.LaunchPermission); err != nil {
		return AppManifest{}, fmt.Errorf("app.json: %w", err)
	}
	dependencyIDs := map[string]bool{}
	for i, dependency := range manifest.ServiceDependencies {
		id := strings.TrimSpace(dependency.ServiceID)
		if !nar.ValidIdentifier(id) {
			return AppManifest{}, fmt.Errorf("app.json serviceDependencies[%d] has invalid serviceId %q", i, dependency.ServiceID)
		}
		if dependencyIDs[id] {
			return AppManifest{}, fmt.Errorf("app.json repeats service dependency %q", id)
		}
		dependencyIDs[id] = true
		if dependency.Version != "" && !nar.ValidVersion(dependency.Version) {
			return AppManifest{}, fmt.Errorf("app.json serviceDependencies[%s] has invalid exact version %q", id, dependency.Version)
		}
		if len(dependency.Methods) == 0 {
			return AppManifest{}, fmt.Errorf("app.json serviceDependencies[%s] requires methods", id)
		}
		methods := map[string]bool{}
		for _, method := range dependency.Methods {
			method = strings.TrimSpace(method)
			if !nar.ValidIdentifier(method) || methods[method] {
				return AppManifest{}, fmt.Errorf("app.json serviceDependencies[%s] has invalid or duplicate method %q", id, method)
			}
			methods[method] = true
		}
	}
	if manifest.Delivery == "" {
		manifest.Delivery = "transitional"
	}
	if manifest.Delivery != "transitional" && manifest.Delivery != "prebuilt" {
		return AppManifest{}, fmt.Errorf("unsupported app delivery %q", manifest.Delivery)
	}
	if len(manifest.Locales) > 0 {
		if manifest.DefaultLocale == "" {
			return AppManifest{}, fmt.Errorf("defaultLocale is required when locales are declared")
		}
		defaultLocale := canonicalLocale(manifest.DefaultLocale)
		if defaultLocale == "" {
			return AppManifest{}, fmt.Errorf("invalid defaultLocale %q", manifest.DefaultLocale)
		}
		if _, ok := manifest.Locales[defaultLocale]; !ok {
			return AppManifest{}, fmt.Errorf("defaultLocale %q is not declared in locales", defaultLocale)
		}
		manifest.DefaultLocale = defaultLocale
		for locale, resource := range manifest.Locales {
			if canonicalLocale(locale) == "" || canonicalLocale(locale) != locale {
				return AppManifest{}, fmt.Errorf("invalid locale key %q; use canonical xx-YY form", locale)
			}
			if strings.TrimSpace(resource) == "" {
				return AppManifest{}, fmt.Errorf("locale %s requires a resource path", locale)
			}
		}
	}
	return manifest, nil
}

func canonicalLocale(value string) string {
	parts := strings.Split(strings.TrimSpace(strings.ReplaceAll(value, "_", "-")), "-")
	if len(parts) != 2 || len(parts[0]) != 2 || len(parts[1]) != 2 {
		return ""
	}
	for _, ch := range parts[0] {
		if ch < 'A' || (ch > 'Z' && ch < 'a') || ch > 'z' {
			return ""
		}
	}
	for _, ch := range parts[1] {
		if ch < 'A' || (ch > 'Z' && ch < 'a') || ch > 'z' {
			return ""
		}
	}
	return strings.ToLower(parts[0]) + "-" + strings.ToUpper(parts[1])
}

func appEntryPath(sourceDir string, manifest AppManifest) (string, error) {
	root, err := filepath.Abs(sourceDir)
	if err != nil {
		return "", err
	}
	entry, err := filepath.Abs(filepath.Join(root, filepath.Clean(manifest.Entry)))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, entry)
	if err != nil {
		return "", err
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("app entry %q escapes source directory", manifest.Entry)
	}
	return entry, nil
}

func appResourcePath(sourceDir, resource string) (string, error) {
	root, err := filepath.Abs(sourceDir)
	if err != nil {
		return "", err
	}
	target, err := filepath.Abs(filepath.Join(root, filepath.Clean(resource)))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return "", err
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("resource %q escapes source directory", resource)
	}
	return target, nil
}

// BuildApp converts a nelvi.app-source/v1 package into a canonical NAR v1 .napp.
// The current source schema has one declarative UI entry, attached as ui.main to
// every declared window. Additional resources/controllers can be added to the
// source schema later without changing the runtime artifact contract.
func BuildApp(sourceDir string) (*nar.Document, error) {
	manifest, err := ReadAppManifest(sourceDir)
	if err != nil {
		return nil, err
	}
	var ui []byte
	if manifest.Type != nar.AppTypeNativeLinux {
		entryPath, err := appEntryPath(sourceDir, manifest)
		if err != nil {
			return nil, err
		}
		ui, err = CompileNexa(entryPath)
		if err != nil {
			return nil, fmt.Errorf("compile app entry %s: %w", manifest.Entry, err)
		}
	}
	doc := nar.NewDocument(nar.FormatApp, manifest.ID, manifest.Version, manifest.Name)
	doc.Metadata.Publisher = manifest.Publisher
	doc.Metadata.Description = manifest.Description
	doc.Permissions = append([]string(nil), manifest.Permissions...)
	if manifest.Type != nar.AppTypeNativeLinux {
		doc.Resources = []nar.Resource{nar.NewResource("ui.main", nar.ResourceTypeNexa, "application/vnd.nexa.nxbf", ui)}
	} else if manifest.IconFile != "" {
		p, e := appResourcePath(sourceDir, manifest.IconFile)
		if e != nil {
			return nil, e
		}
		raw, e := os.ReadFile(p)
		if e != nil {
			return nil, e
		}
		doc.Resources = append(doc.Resources, nar.NewResource("icon", "image", "image/png", raw))
		doc.Metadata.IconResource = "icon"
	}
	if manifest.NativeBuild != nil {
		resource, ref, e := manifest.NativeBuild.resource(sourceDir)
		if e != nil {
			return nil, e
		}
		if ref != manifest.Native.Image {
			return nil, fmt.Errorf("native build source changed during packaging")
		}
		doc.Resources = append(doc.Resources, resource)
	}
	if len(manifest.Locales) > 0 {
		meta, _ := json.Marshal(map[string]string{"defaultLocale": manifest.DefaultLocale})
		doc.Resources = append(doc.Resources, nar.NewResource("locale.meta", "localemeta", "application/json", meta))
		keys := make([]string, 0, len(manifest.Locales))
		for locale := range manifest.Locales {
			keys = append(keys, locale)
		}
		sort.Strings(keys)
		for _, locale := range keys {
			localePath, err := appResourcePath(sourceDir, manifest.Locales[locale])
			if err != nil {
				return nil, fmt.Errorf("locale %s: %w", locale, err)
			}
			raw, err := os.ReadFile(localePath)
			if err != nil {
				return nil, fmt.Errorf("read locale %s: %w", locale, err)
			}
			var values map[string]string
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&values); err != nil {
				return nil, fmt.Errorf("decode locale %s: %w", locale, err)
			}
			if len(values) == 0 {
				return nil, fmt.Errorf("locale %s must contain at least one translation", locale)
			}
			canonical, err := json.Marshal(values)
			if err != nil {
				return nil, fmt.Errorf("encode locale %s: %w", locale, err)
			}
			id := "locale." + strings.ToLower(strings.ReplaceAll(locale, "_", "-"))
			doc.Resources = append(doc.Resources, nar.NewResource(id, "locale", "application/json", canonical))
		}
	}
	windows := make([]nar.WindowDefinition, 0, len(manifest.Windows))
	for _, window := range manifest.Windows {
		if window.Controls != "" && window.Controls != "standard" && window.Controls != "close-only" {
			return nil, fmt.Errorf("window %s controls must be standard or close-only", window.ID)
		}
		uiID := "ui.main"
		if manifest.Type == nar.AppTypeNativeLinux {
			uiID = ""
		}
		windows = append(windows, nar.WindowDefinition{
			ID: window.ID, Title: window.Title, UI: uiID, Initial: window.Initial,
			Singleton: window.Singleton, Width: window.Width, Height: window.Height,
			MinWidth: window.MinWidth, MinHeight: window.MinHeight, Resizable: window.Resizable,
			AllowMaximize: window.AllowMaximize, Controls: window.Controls, ResizeWidth: window.ResizeWidth, ResizeHeight: window.ResizeHeight, Fixed: window.Fixed,
		})
	}
	fileAssociations := make([]nar.FileAssociation, 0, len(manifest.FileAssociations))
	for _, association := range manifest.FileAssociations {
		fileAssociations = append(fileAssociations, nar.FileAssociation{MIMETypes: append([]string(nil), association.MIMETypes...), Extensions: append([]string(nil), association.Extensions...)})
	}
	serviceDependencies := make([]nar.ServiceDependency, 0, len(manifest.ServiceDependencies))
	for _, dependency := range manifest.ServiceDependencies {
		serviceDependencies = append(serviceDependencies, nar.ServiceDependency{ServiceID: dependency.ServiceID, Version: dependency.Version, Methods: append([]string(nil), dependency.Methods...)})
	}
	doc.App = &nar.AppSpec{
		Type: manifest.Type, Native: manifest.Native, NativeInstall: manifest.NativeInstall,
		LaunchPermission:    manifest.LaunchPermission,
		SingleInstance:      manifest.SingleInstance,
		GuestAccess:         manifest.GuestAccess,
		Targets:             append([]string(nil), manifest.Targets...),
		Windows:             windows,
		FileAssociations:    fileAssociations,
		PickFileOnLaunch:    manifest.PickFileOnLaunch,
		OAuthIntegrations:   manifest.OAuthIntegrations,
		ServiceDependencies: serviceDependencies,
	}
	if err := doc.Validate(); err != nil {
		return nil, fmt.Errorf("validate built app: %w", err)
	}
	return doc, nil
}

func BuildAppBytes(sourceDir string) ([]byte, *nar.Document, error) {
	doc, err := BuildApp(sourceDir)
	if err != nil {
		return nil, nil, err
	}
	raw, err := nar.Encode(doc)
	if err != nil {
		return nil, nil, fmt.Errorf("encode app: %w", err)
	}
	return raw, doc, nil
}
