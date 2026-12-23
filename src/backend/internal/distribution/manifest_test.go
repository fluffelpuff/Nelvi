package distribution

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testPolicy() *ArtifactPolicy {
	return &ArtifactPolicy{Required: true, Removable: false, Disableable: false, Replaceable: false, Managed: true}
}

func TestLoadManifest(t *testing.T) {
	root := t.TempDir()
	raw := `{
  "schema": "nelvi.distribution/v1",
  "id": "nelvi.test",
  "name": "Nelvi Test",
  "version": "1.0.0",
  "branding": {"productName":"Nelvi Test","logo":"branding/logo.png","icon":"branding/icon.png","accentColor":"#6673ee"},
  "defaults": {"theme":"system","backgroundColor":"#dfe6ee"},
  "artifacts": [
    {"path": "artifacts/core.napp", "policy": {"required":true,"removable":false,"disableable":false,"replaceable":false,"managed":true}},
    {"path": "artifacts/worker.nservice", "policy": {"required":false,"removable":true,"disableable":true,"replaceable":true,"managed":false}}
  ]
}`
	if err := os.WriteFile(filepath.Join(root, ManifestFilename), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.ID != "nelvi.test" || len(manifest.Artifacts) != 2 {
		t.Fatalf("unexpected manifest: %#v", manifest)
	}
	if manifest.Branding.ProductName != "Nelvi Test" || manifest.Branding.Logo != "branding/logo.png" || manifest.Defaults.Theme != "system" {
		t.Fatalf("branding/defaults did not load: %#v %#v", manifest.Branding, manifest.Defaults)
	}
	if !manifest.Artifacts[0].Policy.Required || !manifest.Artifacts[0].Policy.Managed {
		t.Fatalf("policy did not load: %#v", manifest.Artifacts[0].Policy)
	}
	if !manifest.Artifacts[1].Policy.Removable || !manifest.Artifacts[1].Policy.Disableable || !manifest.Artifacts[1].Policy.Replaceable || manifest.Artifacts[1].Policy.Managed {
		t.Fatalf("independent policy did not load: %#v", manifest.Artifacts[1].Policy)
	}
}

func TestManifestRejectsTraversalAndDuplicates(t *testing.T) {
	branding := Branding{ProductName: "Test", Logo: "branding/logo.png", Icon: "branding/icon.png", AccentColor: "#6673ee"}
	defaults := Defaults{Theme: "system", BackgroundColor: "#dfe6ee"}
	for _, manifest := range []Manifest{
		{Schema: SchemaV1, ID: "nelvi.test", Name: "Test", Version: "1", Branding: branding, Defaults: defaults, Artifacts: []Artifact{{Path: "../outside.napp", Policy: testPolicy()}}},
		{Schema: SchemaV1, ID: "nelvi.test", Name: "Test", Version: "1", Branding: branding, Defaults: defaults, Artifacts: []Artifact{{Path: "a.napp", Policy: testPolicy()}, {Path: "./a.napp", Policy: testPolicy()}}},
		{Schema: SchemaV1, ID: "nelvi.test", Name: "Test", Version: "1", Branding: branding, Defaults: defaults, Artifacts: []Artifact{{Path: "a.napp"}}},
		{Schema: SchemaV1, ID: "nelvi.test", Name: "Test", Version: "1", Branding: branding, Defaults: defaults, Artifacts: []Artifact{{Path: "a.napp", Policy: &ArtifactPolicy{Required: true, Removable: true}}}},
		{Schema: SchemaV1, ID: "nelvi.test", Name: "Test", Version: "1", Branding: Branding{}, Defaults: defaults, Artifacts: []Artifact{{Path: "a.napp", Policy: testPolicy()}}},
		{Schema: SchemaV1, ID: "nelvi.test", Name: "Test", Version: "1", Branding: branding, Defaults: Defaults{Theme: "neon", BackgroundColor: "#dfe6ee"}, Artifacts: []Artifact{{Path: "a.napp", Policy: testPolicy()}}},
	} {
		if err := manifest.Validate(); err == nil {
			t.Fatalf("manifest should be rejected: %#v", manifest)
		}
	}
}

func TestLoadRejectsUnknownPolicyField(t *testing.T) {
	root := t.TempDir()
	raw := `{"schema":"nelvi.distribution/v1","id":"nelvi.test","name":"Test","version":"1","branding":{"productName":"Test","logo":"branding/logo.png","icon":"branding/icon.png","accentColor":"#6673ee"},"defaults":{"theme":"system","backgroundColor":"#dfe6ee"},"artifacts":[{"path":"a.napp","policy":{"required":true,"removable":false,"disableable":false,"replaceable":false,"managed":true,"unknown":true}}]}`
	if err := os.WriteFile(filepath.Join(root, ManifestFilename), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(root); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("unknown policy field should be rejected, got %v", err)
	}
}

func TestDefaultsMinimumLoadingDuration(t *testing.T) {
	zero := 0
	defaultDelay := 1500
	tooLarge := 10001
	base := Defaults{Theme: "system", BackgroundColor: "#dfe6ee"}
	base.MinimumLoadingMs = &zero
	if err := base.Validate(); err != nil {
		t.Fatalf("zero must disable the minimum loading duration: %v", err)
	}
	base.MinimumLoadingMs = &defaultDelay
	if err := base.Validate(); err != nil {
		t.Fatalf("1500ms default must be valid: %v", err)
	}
	base.MinimumLoadingMs = &tooLarge
	if err := base.Validate(); err == nil {
		t.Fatal("minimum loading duration above 10 seconds must be rejected")
	}
}
