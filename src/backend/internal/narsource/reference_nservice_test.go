package narsource

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nelvi/internal/nar"
)

func TestReferenceNServicesBuildWithCanonicalNAR(t *testing.T) {
	root := filepath.Join("..", "..", "..", "examples", "nservice")
	expected := map[string]string{
		"profile": "org.example.profile", "documents": "org.example.documents", "workflow": "org.example.workflow",
	}
	for dir, id := range expected {
		t.Run(dir, func(t *testing.T) {
			artifact, built, err := BuildServiceBytes(filepath.Join(root, dir))
			if err != nil {
				t.Fatal(err)
			}
			decoded, err := nar.Decode(artifact)
			if err != nil {
				t.Fatal(err)
			}
			if decoded.Format != nar.FormatService || decoded.Service == nil || decoded.ID != id || built.ID != id {
				t.Fatalf("invalid canonical NAR document for %s", id)
			}
			if decoded.Service.Runtime != "node" || decoded.Service.Execution != "container" {
				t.Fatalf("reference project must use the existing container runtime, got %+v", decoded.Service)
			}
			foundHandler := false
			for _, file := range decoded.Service.Container.Files {
				if file.Resource == "service.handler" && file.Path == "handler.mjs" {
					foundHandler = true
				}
			}
			if !foundHandler {
				t.Fatal("reference service handler was not included in the artifact")
			}
			if dir == "documents" {
				if !hasServicePermission(decoded.Permissions, "nelvi.files.use") {
					t.Fatal("File Service permission missing")
				}
				if decoded.Service.Configuration[0].Default != uint64(4096) {
					t.Fatalf("integer default not normalized: %#v", decoded.Service.Configuration[0].Default)
				}
			}
			if dir == "workflow" {
				if !hasServicePermission(decoded.Permissions, "nelvi.services.invoke") || len(decoded.Service.ServiceDependencies) != 2 {
					t.Fatal("workflow must declare Core-mediated service dependencies")
				}
				resource, found := decoded.Resource("worker.receipt")
				if !found || resource.Type != "php" {
					t.Fatalf("PHP worker must use canonical worker resource, %+v found=%v", resource, found)
				}
			}
		})
	}
}

func hasServicePermission(perms []string, want string) bool {
	for _, p := range perms {
		if p == want {
			return true
		}
	}
	return false
}

func TestNServiceSourceNormalizesIntegerDefaultsAndRejectsFractionalCBOR(t *testing.T) {
	root := t.TempDir()
	writeServiceSourceFixture(t, root)
	manifest, err := ReadServiceManifest(root)
	if err != nil {
		t.Fatal(err)
	}
	manifest.Service.Configuration = []nar.ServiceConfigField{{Key: "limit", Type: "integer", Default: float64(12)}}
	write := func() {
		t.Helper()
		data, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "service.json"), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write()
	data, _, err := BuildServiceBytes(root)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := nar.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded.Service.Configuration[0].Default; got != uint64(12) {
		t.Fatalf("encoded default %v (%T) differs", got, got)
	}
	manifest.Service.Configuration = []nar.ServiceConfigField{{Key: "rate", Type: "number", Default: float64(1.25)}}
	write()
	_, _, err = BuildServiceBytes(root)
	if err == nil || !strings.Contains(err.Error(), "fractional number") {
		t.Fatalf("expected clear NAR v1 encoding error, got %v", err)
	}
}
