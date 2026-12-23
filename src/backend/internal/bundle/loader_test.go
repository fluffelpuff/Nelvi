package bundle

import (
	"nelvi/internal/coremodel"
	"os"
	"path/filepath"
	"testing"
)

const good = `{"manifestVersion":"nelvi.bundle/1","id":"example.notes","name":"Notes","version":"1.0.0","requires":{"coreModel":"1","protocol":"nelvi/1"},"permissions":[{"id":"example.notes.read","label":"Read"}]}`

func TestLoadDirectory(t *testing.T) {
	dir := t.TempDir()
	bundle := filepath.Join(dir, "notes")
	if err := os.Mkdir(bundle, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, manifestName), []byte(good), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := LoadDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Manifests) != 1 || result.Manifests[0].Manifest.ID != "example.notes" {
		t.Fatalf("unexpected result: %#v", result)
	}
}
func TestUnknownManifestFieldRejected(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, manifestName)
	bad := `{"manifestVersion":"nelvi.bundle/1","id":"example.notes","name":"Notes","version":"1.0.0","requires":{"coreModel":"1","protocol":"nelvi/1"},"surprise":true}`
	if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadManifest(path); err == nil {
		t.Fatal("unknown field accepted")
	}
}

func TestExampleNotesManifest(t *testing.T) {
	manifest, err := LoadManifest("testdata/notes.json")
	if err != nil {
		t.Fatal(err)
	}
	if manifest.ID != "example.notes" || len(manifest.Entities) != 1 || len(manifest.Commands) != 1 {
		t.Fatalf("unexpected example manifest %#v", manifest)
	}
}

func TestLoadManifestRejectsTrailingJSONValue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nelvi-bundle.json")
	raw := []byte(`{"manifestVersion":"nelvi.bundle/1","id":"example.trailing","name":"Trailing","version":"1.0.0","requires":{"coreModel":"1","protocol":"nelvi/1"}} {}`)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadManifest(path); err == nil {
		t.Fatal("expected trailing JSON value to be rejected")
	}
}

func TestLoadSchemaDocumentsDraftAndRefs(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "schemas"), 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := coremodel.BundleManifest{ManifestVersion: coremodel.ManifestVersion, ID: "example.settings", Name: "Settings", Version: "1.0.0", Requires: coremodel.BundleRequirements{CoreModel: coremodel.ModelVersion, Protocol: "nelvi/1"}, Schemas: []coremodel.SchemaDefinition{{ID: "example.settings.config", Version: "1.0.0", Kind: "settings", Path: "schemas/config.schema.json"}}}
	good := `{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","properties":{"name":{"type":"string"}}}`
	if err := os.WriteFile(filepath.Join(root, "schemas", "config.schema.json"), []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	docs, err := LoadSchemaDocuments(root, manifest)
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 1 || docs[0].SHA256 == "" {
		t.Fatalf("unexpected docs: %+v", docs)
	}
	bad := `{"$schema":"https://json-schema.org/draft/2020-12/schema","$ref":"https://example.com/remote.json"}`
	if err := os.WriteFile(filepath.Join(root, "schemas", "config.schema.json"), []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSchemaDocuments(root, manifest); err == nil {
		t.Fatal("external ref accepted")
	}
}
