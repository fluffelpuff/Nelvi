package narsource

import (
	"encoding/json"
	"nelvi/internal/nar"
	"os"
	"path/filepath"
	"testing"
)

func TestSystemImageSourceProducesOnlyDescriptor(t *testing.T) {
	path := t.TempDir()
	manifest := ServiceManifest{
		Schema: ServiceSourceSchema, ID: "org.example.system.image", Name: "System Image", Version: "1.0.0", Publisher: "Nelvi", Description: "System image descriptor",
		Files:   []ServiceSourceFile{{ServiceContainerFile: nar.ServiceContainerFile{Resource: "service.descriptor", Path: "descriptor.txt"}, Source: "descriptor.txt"}},
		Service: nar.ServiceSpec{Execution: "container", Runtime: "system-image", Entry: "service.descriptor", Scope: "organization", Start: "automatic", Restart: "always", Container: &nar.ServiceContainerSpec{Protocol: "nelvi.service/1", NetworkPolicy: "core-only", APIPort: 8100, Healthcheck: &nar.ServiceHealthcheck{Kind: "image", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3}}},
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "service.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "descriptor.txt"), []byte("distribution-owned prebuilt image"), 0600); err != nil {
		t.Fatal(err)
	}
	doc, err := BuildService(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Service.Container.Files) != 0 || len(doc.Resources) != 1 {
		t.Fatal("descriptor was embedded as runtime image file")
	}
	raw, err := nar.Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := nar.Decode(raw); err != nil {
		t.Fatal(err)
	}
}
