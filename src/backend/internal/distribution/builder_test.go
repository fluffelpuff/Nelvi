package distribution

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nelvi/internal/nar"
)

func TestBuildCreatesOnlyManifestSelectedValidatedArtifacts(t *testing.T) {
	source := t.TempDir()
	writeTestApp(t, filepath.Join(source, "artifacts", "alpha.napp"), "example.alpha", "1.2.3")
	writeTestApp(t, filepath.Join(source, "artifacts", "ignored.napp"), "example.ignored", "9.9.9")
	writeManifest(t, source, `{
  "schema": "nelvi.distribution/v1",
  "id": "example.distribution",
  "name": "Example Distribution",
  "version": "1.0.0",
  "artifacts": [{"path":"artifacts/alpha.napp","policy":{"required":true,"removable":false,"disableable":false,"replaceable":false,"managed":true}}]
}`)

	if err := os.WriteFile(filepath.Join(source, "branding", "ignored.png"), []byte("ignored"), 0o644); err != nil {
		t.Fatal(err)
	}

	output := filepath.Join(t.TempDir(), "runtime")
	result, err := Build(source, output)
	if err != nil {
		t.Fatal(err)
	}
	if result.Manifest.ID != "example.distribution" || len(result.Artifacts) != 1 {
		t.Fatalf("unexpected build result: %#v", result)
	}
	artifact := result.Artifacts[0]
	if artifact.ID != "example.alpha" || artifact.Version != "1.2.3" || artifact.Format != nar.FormatApp {
		t.Fatalf("unexpected built artifact metadata: %#v", artifact)
	}
	if _, err := os.Stat(filepath.Join(output, "artifacts", "alpha.napp")); err != nil {
		t.Fatalf("selected artifact missing from output: %v", err)
	}
	if _, err := os.Stat(filepath.Join(output, "artifacts", "ignored.napp")); !os.IsNotExist(err) {
		t.Fatalf("unselected artifact must not be copied, got %v", err)
	}
	if len(result.BrandingAssets) != 2 {
		t.Fatalf("unexpected branding assets: %#v", result.BrandingAssets)
	}
	for _, rel := range []string{"branding/logo.png", "branding/icon.png"} {
		if _, err := os.Stat(filepath.Join(output, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("branding asset %s missing from output: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(output, "branding", "ignored.png")); !os.IsNotExist(err) {
		t.Fatalf("unselected branding asset must not be copied, got %v", err)
	}
	if _, err := Load(output); err != nil {
		t.Fatalf("built manifest is not loadable: %v", err)
	}
}

func TestBuildIsReproducibleForIdenticalInputs(t *testing.T) {
	source := t.TempDir()
	writeTestApp(t, filepath.Join(source, "artifacts", "alpha.napp"), "example.alpha", "1.0.0")
	writeTestApp(t, filepath.Join(source, "artifacts", "beta.napp"), "example.beta", "2.0.0")
	writeManifest(t, source, `{
  "schema": "nelvi.distribution/v1", "id": "example.distribution", "name": "Example", "version": "1.0.0",
  "artifacts": [{"path":"artifacts/beta.napp","policy":{"required":true,"removable":false,"disableable":false,"replaceable":false,"managed":true}},{"path":"artifacts/alpha.napp","policy":{"required":true,"removable":false,"disableable":false,"replaceable":false,"managed":true}}]
}`)

	root := t.TempDir()
	first := filepath.Join(root, "first")
	second := filepath.Join(root, "second")
	if _, err := Build(source, first); err != nil {
		t.Fatal(err)
	}
	if _, err := Build(source, second); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{ManifestFilename, "branding/logo.png", "branding/icon.png", "artifacts/alpha.napp", "artifacts/beta.napp"} {
		a, err := os.ReadFile(filepath.Join(first, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(second, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(a, b) {
			t.Fatalf("repeated build changed %s", rel)
		}
	}
}

func TestBuildRejectsMissingInvalidAndDuplicateArtifacts(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		source := t.TempDir()
		writeManifest(t, source, `{"schema":"nelvi.distribution/v1","id":"example.distribution","name":"Example","version":"1","artifacts":[{"path":"artifacts/missing.napp","policy":{"required":true,"removable":false,"disableable":false,"replaceable":false,"managed":true}}]}`)
		if _, err := Build(source, filepath.Join(t.TempDir(), "out")); err == nil || !strings.Contains(err.Error(), "missing.napp") {
			t.Fatalf("missing artifact should fail, got %v", err)
		}
	})

	t.Run("format-extension", func(t *testing.T) {
		source := t.TempDir()
		path := filepath.Join(source, "artifacts", "wrong.nservice")
		writeTestApp(t, filepath.Join(source, "artifacts", "temp.napp"), "example.wrong", "1.0.0")
		raw, err := os.ReadFile(filepath.Join(source, "artifacts", "temp.napp"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		writeManifest(t, source, `{"schema":"nelvi.distribution/v1","id":"example.distribution","name":"Example","version":"1","artifacts":[{"path":"artifacts/wrong.nservice","policy":{"required":true,"removable":false,"disableable":false,"replaceable":false,"managed":true}}]}`)
		if _, err := Build(source, filepath.Join(t.TempDir(), "out")); err == nil || !strings.Contains(err.Error(), "requires .napp extension") {
			t.Fatalf("format/extension mismatch should fail, got %v", err)
		}
	})

	t.Run("duplicate-artifact-id", func(t *testing.T) {
		source := t.TempDir()
		writeTestApp(t, filepath.Join(source, "artifacts", "one.napp"), "example.same", "1.0.0")
		writeTestApp(t, filepath.Join(source, "artifacts", "two.napp"), "example.same", "2.0.0")
		writeManifest(t, source, `{"schema":"nelvi.distribution/v1","id":"example.distribution","name":"Example","version":"1","artifacts":[{"path":"artifacts/one.napp","policy":{"required":true,"removable":false,"disableable":false,"replaceable":false,"managed":true}},{"path":"artifacts/two.napp","policy":{"required":true,"removable":false,"disableable":false,"replaceable":false,"managed":true}}]}`)
		if _, err := Build(source, filepath.Join(t.TempDir(), "out")); err == nil || !strings.Contains(err.Error(), "duplicate artifact id example.same") {
			t.Fatalf("duplicate artifact ids should fail, got %v", err)
		}
	})
}

func TestBuildRejectsMissingBrandingAsset(t *testing.T) {
	source := t.TempDir()
	writeTestApp(t, filepath.Join(source, "artifacts", "alpha.napp"), "example.alpha", "1.0.0")
	writeManifest(t, source, `{"schema":"nelvi.distribution/v1","id":"example.distribution","name":"Example","version":"1","artifacts":[{"path":"artifacts/alpha.napp","policy":{"required":true,"removable":false,"disableable":false,"replaceable":false,"managed":true}}]}`)
	if err := os.Remove(filepath.Join(source, "branding", "logo.png")); err != nil {
		t.Fatal(err)
	}
	if _, err := Build(source, filepath.Join(t.TempDir(), "out")); err == nil || !strings.Contains(err.Error(), "branding/logo.png") {
		t.Fatalf("missing branding asset should fail, got %v", err)
	}
}

func TestBuildRejectsOverlappingSourceAndOutput(t *testing.T) {
	parent := t.TempDir()
	source := filepath.Join(parent, "source")
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestApp(t, filepath.Join(source, "artifacts", "alpha.napp"), "example.alpha", "1.0.0")
	writeManifest(t, source, `{"schema":"nelvi.distribution/v1","id":"example.distribution","name":"Example","version":"1","artifacts":[{"path":"artifacts/alpha.napp","policy":{"required":true,"removable":false,"disableable":false,"replaceable":false,"managed":true}}]}`)
	for _, output := range []string{filepath.Join(source, "built"), parent} {
		if _, err := Build(source, output); err == nil {
			t.Fatalf("overlapping output %s should be rejected", output)
		}
	}
}

func writeManifest(t *testing.T, root, raw string) {
	t.Helper()
	var document map[string]any
	if err := json.Unmarshal([]byte(raw), &document); err != nil {
		t.Fatal(err)
	}
	if _, ok := document["branding"]; !ok {
		document["branding"] = map[string]any{"productName": "Test", "logo": "branding/logo.png", "icon": "branding/icon.png", "accentColor": "#6673ee"}
	}
	if _, ok := document["defaults"]; !ok {
		document["defaults"] = map[string]any{"theme": "system", "backgroundColor": "#dfe6ee"}
	}
	brandingDir := filepath.Join(root, "branding")
	if err := os.MkdirAll(brandingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"logo.png", "icon.png"} {
		if err := os.WriteFile(filepath.Join(brandingDir, name), []byte("test-png-"+name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	normalized, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ManifestFilename), normalized, 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeTestApp(t *testing.T, path, id, version string) {
	t.Helper()
	resource := nar.NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF-test"))
	doc := nar.NewDocument(nar.FormatApp, id, version, id)
	doc.Resources = []nar.Resource{resource}
	doc.App = &nar.AppSpec{Windows: []nar.WindowDefinition{{ID: "main", Title: "Main", UI: "ui.main", Initial: true}}}
	if err := nar.WriteFile(path, doc); err != nil {
		t.Fatal(err)
	}
}

func TestOfficialDistributionBuildsThroughBuilder(t *testing.T) {
	source := filepath.Join("..", "..", "..", "distributions", "nelvi")
	output := filepath.Join(t.TempDir(), "nelvi")
	result, err := Build(source, output)
	if err != nil {
		t.Fatal(err)
	}
	if result.Manifest.ID != "nelvi" || len(result.Artifacts) != 5 {
		t.Fatalf("unexpected official distribution result: id=%s artifacts=%d", result.Manifest.ID, len(result.Artifacts))
	}
	paths := make(map[string]bool, len(result.Artifacts))
	for _, artifact := range result.Artifacts {
		paths[artifact.Path] = true
	}
	for _, required := range []string{
		"artifacts/nelvi.preview.napp",
		"artifacts/nelvi.music.napp",
		"artifacts/nelvi.video.napp",
		"artifacts/nelvi.secrets.napp",
		"artifacts/nelvi.compose.napp",
	} {
		if !paths[required] {
			t.Fatalf("official distribution is missing %s", required)
		}
	}
	if paths["artifacts/nelvi.organizations.napp"] {
		t.Fatal("official distribution must not install the legacy standalone organizations app after identity-center consolidation")
	}
	for _, consolidated := range []string{
		"artifacts/nelvi.apps.napp",
		"artifacts/nelvi.performance.napp",
		"artifacts/nelvi.users.napp",
		"artifacts/nelvi.addons.napp",
		"artifacts/nelvi.background.napp",
		"artifacts/nelvi.network.napp",
	} {
		if paths[consolidated] {
			t.Fatalf("retired standalone app %s must be excluded from the active distribution", consolidated)
		}
	}
	if result.Manifest.Branding.ProductName != "Nelvi Workspace" || len(result.BrandingAssets) != 2 {
		t.Fatalf("official distribution branding was not built: branding=%#v assets=%#v", result.Manifest.Branding, result.BrandingAssets)
	}
	if _, err := os.Stat(filepath.Join(output, "README.md")); !os.IsNotExist(err) {
		t.Fatalf("runtime distribution must contain only manifest/runtime files, README result=%v", err)
	}
	for _, artifact := range result.Artifacts {
		path := filepath.Join(output, filepath.FromSlash(artifact.Path))
		if _, err := nar.ReadFile(path); err != nil {
			t.Fatalf("built official artifact %s is invalid: %v", artifact.Path, err)
		}
	}
}
