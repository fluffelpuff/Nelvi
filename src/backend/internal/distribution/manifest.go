package distribution

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"nelvi/internal/nar"
)

const (
	ManifestFilename = "distribution.json"
	SchemaV1         = "nelvi.distribution/v1"
)

var hexColorPattern = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
var artifactDigestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
var permissionIDPattern = regexp.MustCompile(`^[a-z][A-Za-z0-9._-]{2,127}$`)

type ArtifactPolicy struct {
	Required    bool `json:"required"`
	Removable   bool `json:"removable"`
	Disableable bool `json:"disableable"`
	Replaceable bool `json:"replaceable"`
	Managed     bool `json:"managed"`
}

type Artifact struct {
	Path   string          `json:"path"`
	Policy *ArtifactPolicy `json:"policy"`
}

// SystemUISurface is an immutable *distribution-owned* trust declaration.
// This is NOT a privilege bit in any installable NAR. Both caller and service
// artifacts must be selected, immutable and SHA-256 pinned by this manifest.
// Surface routes cannot be supplied or overridden by an app/client.
type SystemUISurface struct {
	SurfaceID           string   `json:"surfaceId"`
	ServiceID           string   `json:"serviceId"`
	ServiceArtifactPath string   `json:"serviceArtifactPath"`
	ServiceSHA256       string   `json:"serviceSha256"`
	AppID               string   `json:"appId"`
	AppArtifactPath     string   `json:"appArtifactPath"`
	AppSHA256           string   `json:"appSha256"`
	Route               string   `json:"route"`
	Methods             []string `json:"methods,omitempty"`
	Permission          string   `json:"permission"`
}

// Branding is the immutable product identity supplied by the selected
// distribution. Organization branding is intentionally not represented here;
// it is a later, constrained overlay on top of these base values.
// SystemServiceImage belongs solely to the immutable selected distribution.
// Neither an installable NAR nor an organization can request an image by itself.
// The full reference MUST include a registry/repository and a sha256 digest.
// DataPath is a fixed container-internal path, never a host bind mount.
type SystemServiceImage struct {
	ServiceID           string `json:"serviceId"`
	ServiceArtifactPath string `json:"serviceArtifactPath"`
	ServiceSHA256       string `json:"serviceSha256"`
	Image               string `json:"image"`
	DataPath            string `json:"dataPath,omitempty"`
}

func (m Manifest) SystemServiceImage(serviceID string) (SystemServiceImage, bool) {
	for _, v := range m.SystemServiceImages {
		if v.ServiceID == serviceID {
			return v, true
		}
	}
	return SystemServiceImage{}, false
}

func ValidSystemImageReference(s string) bool {
	if len(s) > 400 || strings.Count(s, "@") != 1 {
		return false
	}
	parts := strings.SplitN(s, "@sha256:", 2)
	if len(parts) != 2 || !artifactDigestPattern.MatchString(parts[1]) {
		return false
	}
	repo := parts[0]
	if len(repo) == 0 || strings.Contains(repo, "..") || strings.Contains(repo, "//") || strings.ContainsAny(repo, " \r\n\t\\?#") {
		return false
	}
	for _, r := range repo {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '/' || r == '-' || r == '_' || r == ':') {
			return false
		}
	}
	return repo[0] >= 'a' && repo[0] <= 'z' || repo[0] >= '0' && repo[0] <= '9'
}

func ValidSystemDataPath(p string) bool {
	if p == "" {
		return true
	}
	if !strings.HasPrefix(p, "/") || len(p) > 240 || strings.ContainsAny(p, "\\\r\n\t\x00:") || strings.HasSuffix(p, "/") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	if len(parts) < 1 {
		return false
	}
	for _, v := range parts {
		if v == "" || v == "." || v == ".." || len(v) > 64 {
			return false
		}
		for _, r := range v {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.') {
				return false
			}
		}
	}
	switch parts[0] {
	case "proc", "sys", "dev", "etc", "root", "run", "tmp", "var":
		return parts[0] == "var" && len(parts) >= 2 && (parts[1] == "lib" || parts[1] == "opt")
	default:
		return true
	}
}

type Branding struct {
	ProductName string `json:"productName"`
	Logo        string `json:"logo"`
	Icon        string `json:"icon"`
	AccentColor string `json:"accentColor"`
}

// Defaults are distribution-level presentation defaults. User preferences may
// override them at runtime; they are not organization-branding fields.
type Defaults struct {
	Theme            string `json:"theme"`
	BackgroundColor  string `json:"backgroundColor"`
	Wallpaper        string `json:"wallpaper,omitempty"`
	MinimumLoadingMs *int   `json:"minimumLoadingMs,omitempty"`
}

type Manifest struct {
	Schema              string               `json:"schema"`
	ID                  string               `json:"id"`
	Name                string               `json:"name"`
	Version             string               `json:"version"`
	Branding            Branding             `json:"branding"`
	Defaults            Defaults             `json:"defaults"`
	Artifacts           []Artifact           `json:"artifacts"`
	SystemUISurfaces    []SystemUISurface    `json:"systemUiSurfaces,omitempty"`
	SystemServiceImages []SystemServiceImage `json:"systemServiceImages,omitempty"`
}

func Load(root string) (Manifest, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return Manifest{}, fmt.Errorf("distribution directory is required")
	}
	path := filepath.Join(root, ManifestFilename)
	file, err := os.Open(path)
	if err != nil {
		return Manifest{}, fmt.Errorf("open distribution manifest %s: %w", path, err)
	}
	defer file.Close()

	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	var manifest Manifest
	if err := decoder.Decode(&manifest); err != nil {
		return Manifest{}, fmt.Errorf("decode distribution manifest %s: %w", path, err)
	}
	if err := requireEOF(decoder); err != nil {
		return Manifest{}, fmt.Errorf("decode distribution manifest %s: %w", path, err)
	}
	if err := manifest.Validate(); err != nil {
		return Manifest{}, fmt.Errorf("validate distribution manifest %s: %w", path, err)
	}
	return manifest, nil
}

func requireEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); err == io.EOF {
		return nil
	} else if err != nil {
		return err
	}
	return fmt.Errorf("multiple JSON values are not allowed")
}

func (m Manifest) Validate() error {
	if strings.TrimSpace(m.Schema) != SchemaV1 {
		return fmt.Errorf("schema must be %q", SchemaV1)
	}
	if !nar.ValidIdentifier(m.ID) {
		return fmt.Errorf("invalid distribution id %q", m.ID)
	}
	if strings.TrimSpace(m.Name) == "" {
		return fmt.Errorf("distribution name is required")
	}
	if strings.TrimSpace(m.Version) == "" {
		return fmt.Errorf("distribution version is required")
	}
	if err := m.Branding.Validate(); err != nil {
		return fmt.Errorf("branding: %w", err)
	}
	if err := m.Defaults.Validate(); err != nil {
		return fmt.Errorf("defaults: %w", err)
	}
	seen := make(map[string]struct{}, len(m.Artifacts))
	for index, artifact := range m.Artifacts {
		rel, err := validateArtifactPath(artifact.Path)
		if err != nil {
			return fmt.Errorf("artifacts[%d]: %w", index, err)
		}
		if artifact.Policy == nil {
			return fmt.Errorf("artifacts[%d]: policy is required", index)
		}
		if artifact.Policy.Required && artifact.Policy.Removable {
			return fmt.Errorf("artifacts[%d]: required and removable cannot both be true", index)
		}
		if _, exists := seen[rel]; exists {
			return fmt.Errorf("artifact path %q is selected more than once", rel)
		}
		seen[rel] = struct{}{}
	}
	// A manifest cannot promote a mutable/foreign artifact or an unpinned
	// caller to system-UI authority. Validate before any install/reconcile.
	selected := make(map[string]ArtifactPolicy, len(m.Artifacts))
	for _, artifact := range m.Artifacts {
		selected[artifact.Path] = *artifact.Policy
	}
	imageServices := map[string]bool{}
	for i, entry := range m.SystemServiceImages {
		if !nar.ValidIdentifier(entry.ServiceID) || imageServices[entry.ServiceID] {
			return fmt.Errorf("systemServiceImages[%d]: duplicate/invalid service identity", i)
		}
		imageServices[entry.ServiceID] = true
		rel, err := validateArtifactPath(entry.ServiceArtifactPath)
		policy, ok := selected[rel]
		if err != nil || rel != entry.ServiceArtifactPath || !strings.HasSuffix(rel, ".nservice") || !ok || !policy.Required || !policy.Managed || policy.Removable || policy.Disableable || policy.Replaceable || !artifactDigestPattern.MatchString(entry.ServiceSHA256) {
			return fmt.Errorf("systemServiceImages[%d]: requires a digest-pinned immutable distribution .nservice", i)
		}
		if !ValidSystemImageReference(entry.Image) || !ValidSystemDataPath(entry.DataPath) {
			return fmt.Errorf("systemServiceImages[%d]: unsafe digest-pinned image reference or data path", i)
		}
	}
	used := map[string]bool{}
	for i, surface := range m.SystemUISurfaces {
		if !nar.ValidIdentifier(surface.SurfaceID) || !nar.ValidIdentifier(surface.ServiceID) || !nar.ValidIdentifier(surface.AppID) {
			return fmt.Errorf("systemUiSurfaces[%d]: invalid identity", i)
		}
		if !permissionIDPattern.MatchString(surface.Permission) {
			return fmt.Errorf("systemUiSurfaces[%d]: explicit valid permission is required", i)
		}
		key := surface.ServiceID + "/" + surface.SurfaceID
		if used[key] {
			return fmt.Errorf("systemUiSurfaces[%d]: duplicate service surface %s", i, key)
		}
		used[key] = true
		if !validSystemSurfaceRoute(surface.Route) {
			return fmt.Errorf("systemUiSurfaces[%d]: invalid fixed route", i)
		}
		seenMethod := map[string]bool{}
		for _, method := range surface.Methods {
			if method != "GET" && method != "HEAD" && method != "POST" && method != "PUT" && method != "PATCH" && method != "DELETE" {
				return fmt.Errorf("systemUiSurfaces[%d]: invalid HTTP method", i)
			}
			if seenMethod[method] {
				return fmt.Errorf("systemUiSurfaces[%d]: repeated HTTP method", i)
			}
			seenMethod[method] = true
		}
		for _, pin := range []struct{ name, artifactPath, digest string }{
			{"service", surface.ServiceArtifactPath, surface.ServiceSHA256},
			{"caller", surface.AppArtifactPath, surface.AppSHA256},
		} {
			rel, err := validateArtifactPath(pin.artifactPath)
			if err != nil || rel != pin.artifactPath || !artifactDigestPattern.MatchString(pin.digest) {
				return fmt.Errorf("systemUiSurfaces[%d]: %s artifact path/digest invalid", i, pin.name)
			}
			policy, ok := selected[rel]
			if !ok || !policy.Required || !policy.Managed || policy.Removable || policy.Disableable || policy.Replaceable {
				return fmt.Errorf("systemUiSurfaces[%d]: %s artifact must be immutable and distribution-selected", i, pin.name)
			}
		}
	}
	return nil
}

// Restrict the future reverse-proxy route to a stable on-service path.
// No scheme, authority, query, fragment, escapes or dot-segments are allowed.
func validSystemSurfaceRoute(route string) bool {
	if route == "" || route[0] != '/' || strings.HasPrefix(route, "//") || len(route) > 256 || strings.ContainsAny(route, "\\%?#\r\n\t") {
		return false
	}
	for _, segment := range strings.Split(route, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

func (m Manifest) SystemUISurface(serviceID, surfaceID string) (SystemUISurface, bool) {
	for _, item := range m.SystemUISurfaces {
		if item.ServiceID == serviceID && item.SurfaceID == surfaceID {
			return item, true
		}
	}
	return SystemUISurface{}, false
}

func (b Branding) Validate() error {
	if strings.TrimSpace(b.ProductName) == "" {
		return fmt.Errorf("productName is required")
	}
	if _, err := validateBrandingAssetPath(b.Logo, "logo"); err != nil {
		return err
	}
	if _, err := validateBrandingAssetPath(b.Icon, "icon"); err != nil {
		return err
	}
	if !hexColorPattern.MatchString(strings.TrimSpace(b.AccentColor)) {
		return fmt.Errorf("accentColor must be a #RRGGBB color")
	}
	return nil
}

func (d Defaults) Validate() error {
	switch strings.TrimSpace(d.Theme) {
	case "system", "light", "dark":
	default:
		return fmt.Errorf("theme must be system, light or dark")
	}
	if !hexColorPattern.MatchString(strings.TrimSpace(d.BackgroundColor)) {
		return fmt.Errorf("backgroundColor must be a #RRGGBB color")
	}
	if d.Wallpaper != "" && !regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`).MatchString(strings.TrimSpace(d.Wallpaper)) {
		return fmt.Errorf("wallpaper must be a safe lowercase identifier")
	}
	if d.MinimumLoadingMs != nil && (*d.MinimumLoadingMs < 0 || *d.MinimumLoadingMs > 10000) {
		return fmt.Errorf("minimumLoadingMs must be between 0 and 10000")
	}
	return nil
}

func ArtifactPath(root, value string) (string, string, error) {
	rel, err := validateArtifactPath(value)
	if err != nil {
		return "", "", err
	}
	return filepath.Join(root, filepath.FromSlash(rel)), rel, nil
}

// BrandingAssetPath resolves a selected branding asset while keeping it inside
// the distribution's branding/ directory. Active formats such as SVG are not
// accepted; distro branding is served directly by the Core in RC3.2.1.
func BrandingAssetPath(root, value, kind string) (string, string, error) {
	rel, err := validateBrandingAssetPath(value, kind)
	if err != nil {
		return "", "", err
	}
	return filepath.Join(root, filepath.FromSlash(rel)), rel, nil
}

func (m Manifest) BrandingAssetPaths() []string {
	values := []struct {
		value string
		kind  string
	}{{m.Branding.Logo, "logo"}, {m.Branding.Icon, "icon"}}
	seen := map[string]struct{}{}
	paths := make([]string, 0, len(values))
	for _, value := range values {
		rel, err := validateBrandingAssetPath(value.value, value.kind)
		if err != nil {
			continue
		}
		if _, ok := seen[rel]; ok {
			continue
		}
		seen[rel] = struct{}{}
		paths = append(paths, rel)
	}
	sort.Strings(paths)
	return paths
}

func validateArtifactPath(value string) (string, error) {
	value = strings.TrimSpace(strings.ReplaceAll(value, "\\", "/"))
	if value == "" {
		return "", fmt.Errorf("artifact path is required")
	}
	if strings.HasPrefix(value, "/") {
		return "", fmt.Errorf("artifact path %q must be relative", value)
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(value)))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("artifact path %q escapes the distribution directory", value)
	}
	ext := strings.ToLower(filepath.Ext(clean))
	switch ext {
	case nar.ExtensionApp, nar.ExtensionService, nar.ExtensionAddon, nar.ExtensionBundle:
	default:
		return "", fmt.Errorf("artifact path %q has unsupported extension %q", value, ext)
	}
	return clean, nil
}

func validateBrandingAssetPath(value, kind string) (string, error) {
	value = strings.TrimSpace(strings.ReplaceAll(value, "\\", "/"))
	if value == "" {
		return "", fmt.Errorf("%s is required", kind)
	}
	if strings.HasPrefix(value, "/") {
		return "", fmt.Errorf("%s path %q must be relative", kind, value)
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(value)))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("%s path %q escapes the distribution directory", kind, value)
	}
	if !strings.HasPrefix(clean, "branding/") || clean == "branding/" {
		return "", fmt.Errorf("%s path %q must be inside branding/", kind, value)
	}
	ext := strings.ToLower(filepath.Ext(clean))
	switch kind {
	case "logo":
		if ext != ".png" && ext != ".webp" {
			return "", fmt.Errorf("logo path %q must use .png or .webp", value)
		}
	case "icon":
		if ext != ".png" && ext != ".webp" && ext != ".ico" {
			return "", fmt.Errorf("icon path %q must use .png, .webp or .ico", value)
		}
	default:
		return "", fmt.Errorf("unsupported branding asset kind %q", kind)
	}
	return clean, nil
}
