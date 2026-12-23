package narsource

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"nelvi/internal/nar"
)

func writeServiceSourceFixture(t *testing.T, root string) {
	t.Helper()
	for path, body := range map[string]string{
		"main.go": "package main\nfunc main() {}\n",
		"go.mod":  "module example.com/test/service\n\ngo 1.23\n",
	} {
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	manifest := ServiceManifest{
		Schema: ServiceSourceSchema, ID: "org.example.test", Name: "Test Service", Version: "0.1.0",
		Publisher: "Test", Description: "Test service source",
		Permissions: []string{"org.example.test.invoke"},
		Files: []ServiceSourceFile{
			{ServiceContainerFile: nar.ServiceContainerFile{Resource: "service.main", Path: "main.go"}, Source: "main.go"},
			{ServiceContainerFile: nar.ServiceContainerFile{Resource: "service.module", Path: "go.mod"}, Source: "go.mod"},
		},
		Service: nar.ServiceSpec{
			Execution: "container", Runtime: "go", Entry: "service.main",
			Scope: "organization", Start: "automatic", Restart: "always", MemoryMB: 128,
			APIMethods: []nar.ServiceAPIMethod{{ID: "ping", Permission: "org.example.test.invoke"}},
			Container: &nar.ServiceContainerSpec{Protocol: "nelvi.service/1", NetworkPolicy: "core-only", APIPort: 7070,
				Healthcheck: &nar.ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3}},
		},
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "service.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBuildServiceUsesCanonicalNARServiceContract(t *testing.T) {
	root := t.TempDir()
	writeServiceSourceFixture(t, root)
	doc, err := BuildService(root)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Format != nar.FormatService || doc.Service == nil || doc.Service.Execution != "container" {
		t.Fatalf("unexpected service document: %#v", doc)
	}
	if len(doc.Resources) != 2 || len(doc.Service.Container.Files) != 2 {
		t.Fatalf("source files were not mapped into canonical resources: resources=%d files=%d", len(doc.Resources), len(doc.Service.Container.Files))
	}
	raw, built, err := BuildServiceBytes(root)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := nar.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if built.ID != decoded.ID || decoded.Service == nil || decoded.Service.APIMethods[0].ID != "ping" {
		t.Fatalf("built artifact lost service contract: %#v", decoded)
	}
}

func TestBuildServiceRejectsEscapingAndSymlinkedSources(t *testing.T) {
	root := t.TempDir()
	writeServiceSourceFixture(t, root)
	manifest, err := ReadServiceManifest(root)
	if err != nil {
		t.Fatal(err)
	}
	manifest.Files[0].Source = "../outside.go"
	raw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(root, "service.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildService(root); err == nil {
		t.Fatal("accepted source path escaping project")
	}

	writeServiceSourceFixture(t, root)
	outside := filepath.Join(t.TempDir(), "outside.go")
	if err := os.WriteFile(outside, []byte("package main"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "main.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "main.go")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := BuildService(root); err == nil {
		t.Fatal("accepted symlink escaping project")
	}
}

func TestReadServiceManifestRejectsTrailingJSONAndUnknownFields(t *testing.T) {
	root := t.TempDir()
	writeServiceSourceFixture(t, root)
	path := filepath.Join(root, "service.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(raw, []byte("{}")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadServiceManifest(root); err == nil {
		t.Fatal("accepted trailing JSON value")
	}
	if err := os.WriteFile(path, append(raw[:len(raw)-1], []byte(",\"unknown\":true}\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadServiceManifest(root); err == nil {
		t.Fatal("accepted unknown service source field")
	}
}

func TestReadServiceManifestRejectsDuplicateContainerFileContract(t *testing.T) {
	root := t.TempDir()
	writeServiceSourceFixture(t, root)
	manifest, err := ReadServiceManifest(root)
	if err != nil {
		t.Fatal(err)
	}
	manifest.Service.Container.Files = []nar.ServiceContainerFile{{Resource: "service.main", Path: "main.go"}}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "service.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadServiceManifest(root); err == nil {
		t.Fatal("accepted a second container file mapping alongside the source files mapping")
	}
}
