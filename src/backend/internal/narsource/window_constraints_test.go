package narsource

import (
	"os"
	"path/filepath"
	"testing"

	"nelvi/internal/nar"
	"nelvi/internal/nexarelease"
)

func TestAppManifestWindowPolicyIntoNAR(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "ui"), 0755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"schema":"nelvi.app-source/v1","id":"example.fixed","name":"Fixed","version":"1.0.0","publisher":"Example","description":"Test","icon":"app","entry":"ui/main.nxsh","launchPermission":"example.read","permissions":["example.read"],"windows":[{"id":"main","title":"Main","initial":true,"width":800,"height":600,"fixed":true,"allowMaximize":false,"controls":"close-only","resizeWidth":false,"resizeHeight":true}]}`
	if err := os.WriteFile(filepath.Join(root, "app.json"), []byte(manifest), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ui/main.nxsh"), []byte("component Main() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "sdk", "nexa"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sdk", "nexa", "nelvi.nxsh"), []byte("\n"), 0644); err != nil {
		t.Fatal(err)
	}
	compiler, _ := writeFakeNexac(t, t.TempDir())
	t.Setenv(nexarelease.CompilerEnv, compiler)
	payload, _, err := BuildAppBytes(root)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := nar.Decode(payload)
	if err != nil {
		t.Fatal(err)
	}
	win := decoded.App.Windows[0]
	if win.Fixed == nil || !*win.Fixed || win.AllowMaximize == nil || *win.AllowMaximize || win.ResizeWidth == nil || *win.ResizeWidth || win.ResizeHeight == nil || !*win.ResizeHeight || win.Controls != "close-only" {
		t.Fatalf("manifest flags lost in NAPP: %#v", win)
	}
}
