package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"nelvi/internal/coreapps/registry"
	"nelvi/internal/distribution"
	"nelvi/internal/nar"
)

func TestRepositorySourceOnlyBuild(t *testing.T) {
	root := t.TempDir()
	source := filepath.Clean("../../../")
	// Source-only builds must carry the canonical release identity and implementation selection.
	for _, name := range []string{"VERSION", "release-contract.json", "release-implementations.json"} {
		raw, err := os.ReadFile(filepath.Join(source, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), raw, 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.CopyFS(filepath.Join(root, "apps"), os.DirFS(filepath.Join(source, "apps"))); err != nil {
		t.Fatal(err)
	}
	// Nexa apps are compiled against the SDK declarations of the source tree.
	if err := os.CopyFS(filepath.Join(root, "sdk", "nexa"), os.DirFS(filepath.Join(source, "sdk", "nexa"))); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"nelvi", "nelvi-minimal", "nelvi-phase6-smoke"} {
		from := filepath.Join(source, "distributions", name)
		to := filepath.Join(root, "distributions", name)
		if err := os.MkdirAll(to, 0755); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(from, "distribution.json"))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(to, "distribution.json"), raw, 0644); err != nil {
			t.Fatal(err)
		}
		if err = os.CopyFS(filepath.Join(to, "branding"), os.DirFS(filepath.Join(from, "branding"))); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.CopyFS(filepath.Join(root, "examples", "nservice", "system-surface"), os.DirFS(filepath.Join(source, "examples", "nservice", "system-surface"))); err != nil {
		t.Fatal(err)
	}
	if err := buildRepositoryApps(root, true, "nelvi", false, false); err != nil {
		t.Fatal(err)
	}
	if err := buildRepositoryApps(root, true, "nelvi", false, true); err != nil {
		t.Fatal(err)
	}
	for _, id := range registry.IDs() {
		p := filepath.Join(root, "backend", "internal", "coreapps", "assets", id+nar.ExtensionApp)
		d, err := nar.ReadFile(p)
		if err != nil || d.ID != id {
			t.Fatalf("embedded %s: %v", id, err)
		}
	}
	for _, name := range []string{"nelvi", "nelvi-minimal", "nelvi-phase6-smoke"} {
		if err := buildRepositoryApps(root, false, name, false, false); err != nil {
			t.Fatal(err)
		}
		result, err := distribution.Build(filepath.Join(root, "distributions", name), filepath.Join(root, "built", name))
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Artifacts) != len(result.Manifest.Artifacts) {
			t.Fatalf("unexpected artifact inventory for %s", name)
		}
	}
	output := filepath.Join(root, "backend", "internal", "coreapps", "assets", "nelvi.terminal.napp")
	if err := os.WriteFile(output, []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := buildRepositoryApps(root, true, "", false, true); err == nil {
		t.Fatal("tampered embedded artifact passed")
	}
	if err := os.RemoveAll(filepath.Join(root, "apps", "terminal")); err != nil {
		t.Fatal(err)
	}
	if err := buildRepositoryApps(root, true, "", false, false); err == nil {
		t.Fatal("missing Core app source accepted")
	}
}

func TestReferenceFixtureSourcesAreCanonical(t *testing.T) {
	source := filepath.Join("../../../examples/nar/source")
	for _, name := range []string{"example-notes.napp", "example-mail-sync.nservice", "example-echo.naddon", "example-product.nbundle"} {
		raw, err := os.ReadFile(filepath.Join(source, name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var fixture fixtureSource
		if err = json.Unmarshal(raw, &fixture); err != nil {
			t.Fatal(err)
		}
		doc, err := fixture.build(source)
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := nar.Encode(doc)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := nar.Decode(encoded)
		if err != nil || parsed.Extension() != filepath.Ext(name) {
			t.Fatalf("reference fixture %s: %v", name, err)
		}
	}
}
