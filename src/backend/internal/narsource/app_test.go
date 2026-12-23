package narsource

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"nelvi/internal/nar"
	"nelvi/internal/nexarelease"
)

func repoRoot() string { return filepath.Join("..", "..", "..") }

func assertPrebuiltArtifactMatchesSource(t *testing.T, sourceDir, appID string) {
	t.Helper()
	source := filepath.Join(repoRoot(), "apps", sourceDir)
	built, doc, err := BuildAppBytes(source)
	if err != nil {
		t.Fatal(err)
	}
	if doc.ID != appID || doc.Format != nar.FormatApp || doc.App == nil {
		t.Fatalf("unexpected built app: format=%s id=%s app=%#v", doc.Format, doc.ID, doc.App)
	}
	shippedPath := filepath.Join(repoRoot(), "distributions", "nelvi", "artifacts", appID+nar.ExtensionApp)
	shipped, err := os.ReadFile(shippedPath)
	if err != nil {
		t.Fatalf("read prebuilt artifact %s: %v", shippedPath, err)
	}
	if !bytes.Equal(shipped, built) {
		t.Fatalf("prebuilt %s is stale; rebuild distribution artifacts", appID+nar.ExtensionApp)
	}
}

func TestAdminCenterPrebuiltArtifactMatchesSource(t *testing.T) {
	assertPrebuiltArtifactMatchesSource(t, "admin-center", "nelvi.admin-center")
}

func TestPerformancePrebuiltArtifactMatchesSource(t *testing.T) {
	assertPrebuiltArtifactMatchesSource(t, "performance", "nelvi.performance")
}

func TestSettingsPrebuiltArtifactMatchesSource(t *testing.T) {
	assertPrebuiltArtifactMatchesSource(t, "settings", "nelvi.settings")
}

func TestBackgroundPrebuiltArtifactMatchesSource(t *testing.T) {
	assertPrebuiltArtifactMatchesSource(t, "background", "nelvi.background")
}

func TestFilesPrebuiltArtifactMatchesSource(t *testing.T) {
	assertPrebuiltArtifactMatchesSource(t, "files", "nelvi.files")
}

func TestPreviewPrebuiltArtifactMatchesSource(t *testing.T) {
	assertPrebuiltArtifactMatchesSource(t, "preview", "nelvi.preview")
}

func TestMusicPrebuiltArtifactMatchesSource(t *testing.T) {
	assertPrebuiltArtifactMatchesSource(t, "music", "nelvi.music")
}

func TestVideoPrebuiltArtifactMatchesSource(t *testing.T) {
	assertPrebuiltArtifactMatchesSource(t, "video", "nelvi.video")
}

func TestAddonsPrebuiltArtifactMatchesSource(t *testing.T) {
	assertPrebuiltArtifactMatchesSource(t, "addons", "nelvi.addons")
}

func TestNetworkPrebuiltArtifactMatchesSource(t *testing.T) {
	assertPrebuiltArtifactMatchesSource(t, "network", "nelvi.network")
}

func TestOrganizationsPrebuiltArtifactMatchesSource(t *testing.T) {
	assertPrebuiltArtifactMatchesSource(t, "organizations", "nelvi.organizations")
}

func TestSecretsPrebuiltArtifactMatchesSource(t *testing.T) {
	assertPrebuiltArtifactMatchesSource(t, "secrets", "nelvi.secrets")
}

func TestUsersPrebuiltArtifactMatchesSource(t *testing.T) {
	assertPrebuiltArtifactMatchesSource(t, "users", "nelvi.users")
}

func TestSettingsAppBuildContainsLocaleResources(t *testing.T) {
	source := filepath.Join(repoRoot(), "apps", "settings")
	raw, _, err := BuildAppBytes(source)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := nar.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	meta, ok := doc.Resource("locale.meta")
	if !ok || meta.Type != "localemeta" {
		t.Fatalf("locale.meta missing: %#v", meta)
	}
	for _, id := range []string{"locale.de-de", "locale.en-us"} {
		resource, ok := doc.Resource(id)
		if !ok || resource.Type != "locale" || resource.MediaType != "application/json" || len(resource.Content) == 0 {
			t.Fatalf("%s locale resource missing or invalid: %#v", id, resource)
		}
	}
}

func TestBuildAppIncludesDeclaredContracts(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"ui", "sdk/nexa"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	manifest := AppManifest{
		Schema: AppSourceSchema, ID: "com.example.preferences", Name: "Preferences", Version: "1.0.0",
		Publisher: "Example", Description: "Test app", Icon: "settings", Entry: "ui/main.nxsh",
		LaunchPermission: "com.example.preferences.read", Permissions: []string{"com.example.preferences.read", "nelvi.oauth2.connect"},
		SingleInstance:      true,
		Windows:             []WindowDefinition{{ID: "main", Title: "Preferences", Initial: true, Singleton: true}},
		FileAssociations:    []nar.FileAssociation{{MIMETypes: []string{"image/png"}, Extensions: []string{"png"}}},
		OAuthIntegrations:   []nar.OAuthIntegration{{Provider: "example", Scopes: []string{"files.read"}}},
		ServiceDependencies: []nar.ServiceDependency{{ServiceID: "com.example.echo", Version: "1.0.0", Methods: []string{"echo"}}},
	}
	rawManifest, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"app.json":            rawManifestString(rawManifest),
		"ui/main.nxsh":        "component Main() {}\n",
		"sdk/nexa/nelvi.nxsh": "\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	compiler, _ := writeFakeNexac(t, t.TempDir())
	t.Setenv(nexarelease.CompilerEnv, compiler)
	_, doc, err := BuildAppBytes(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.App.ServiceDependencies) != 1 || doc.App.ServiceDependencies[0].ServiceID != "com.example.echo" || doc.App.ServiceDependencies[0].Methods[0] != "echo" {
		t.Fatalf("service dependency was not included in NAR app: %#v", doc.App.ServiceDependencies)
	}
	if len(doc.App.OAuthIntegrations) != 1 || doc.App.OAuthIntegrations[0].Provider != "example" ||
		len(doc.App.OAuthIntegrations[0].Scopes) != 1 || doc.App.OAuthIntegrations[0].Scopes[0] != "files.read" {
		t.Fatalf("OAuth integration was not included in NAR app: %#v", doc.App.OAuthIntegrations)
	}
	if len(doc.App.FileAssociations) != 1 || doc.App.FileAssociations[0].MIMETypes[0] != "image/png" || doc.App.FileAssociations[0].Extensions[0] != "png" {
		t.Fatalf("canonical file association was not included in NAR app: %#v", doc.App.FileAssociations)
	}
}

func rawManifestString(raw []byte) string { return string(raw) }
