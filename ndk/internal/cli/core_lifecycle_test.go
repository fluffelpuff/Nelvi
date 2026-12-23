//go:build cgo

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
)

// A real NDK build must be accepted by the same content-addressed component
// store used by Nelvi OS. This is a non-mocked test of the public package
// contract and lifecycle; it does not claim to launch an Angular window.
func TestNDKArtifactCoreLifecycle(t *testing.T) {
	project := filepath.Join(t.TempDir(), "lifecycle")
	const id = "org.example.lifecycle"
	call(t, "create", "--id", id, "--name", "Lifecycle App", project)
	call(t, "build", "--source", project)
	artifact := filepath.Join(project, "dist", id+nar.ExtensionApp)
	rawV1, err := os.ReadFile(artifact)
	if err != nil {
		t.Fatal(err)
	}
	storageRoot := t.TempDir()
	store, err := narstore.New(storageRoot)
	if err != nil {
		t.Fatal(err)
	}
	installed, err := store.InstallArtifact(filepath.Base(artifact), rawV1)
	if err != nil {
		t.Fatalf("Nelvi Core rejected real NDK package: %v", err)
	}
	if !installed.Enabled || installed.Version != "0.1.0" || installed.ID != id {
		t.Fatalf("unexpected installation: %+v", installed)
	}
	app, err := store.AppComponent(id, true)
	if err != nil || app.Document == nil || app.Document.App == nil || len(app.Document.App.Windows) != 1 {
		t.Fatalf("NDK app not launchable: %v %+v", err, app)
	}
	if len(app.Document.Resources) != 1 || app.Document.Resources[0].Type != nar.ResourceTypeNexa {
		t.Fatal("the built package must contain the compiled Nexa program")
	}
	if _, err := store.SetEnabled(context.Background(), id, false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppComponent(id, true); err == nil {
		t.Fatal("disabled app is still launchable")
	}
	// Invalid updates must never replace the disabled, intact installation.
	if _, err := store.InstallArtifact(filepath.Base(artifact), []byte("corrupt package")); err == nil {
		t.Fatal("corrupt package was installed")
	}
	current, ok, err := store.Get(id)
	if err != nil || !ok || current.SHA256 != installed.SHA256 || current.Enabled {
		t.Fatalf("invalid package changed current installation: %v %+v", err, current)
	}
	manifestPath := filepath.Join(project, "app.json")
	manifestBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatal(err)
	}
	manifest["version"] = "0.2.0"
	manifestBytes, err = json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, manifestBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	call(t, "build", "--source", project)
	rawV2, err := os.ReadFile(artifact)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := store.InstallArtifact(filepath.Base(artifact), rawV2)
	if err != nil || updated.Version != "0.2.0" || updated.Enabled {
		t.Fatalf("NDK update failed to preserve disabled state: %v %+v", err, updated)
	}
	// Both the current update and its recovery point must survive a restart.
	store, err = narstore.New(storageRoot)
	if err != nil {
		t.Fatal(err)
	}
	current, ok, err = store.Get(id)
	if err != nil || !ok || current.RollbackVersion != "0.1.0" {
		t.Fatalf("rollback snapshot missing after restart: %v %+v", err, current)
	}
	if _, err := store.AppComponent(id, true); err == nil {
		t.Fatal("restart re-enabled the disabled app")
	}
	reverted, err := store.Rollback(id)
	if err != nil || reverted.Version != "0.1.0" || reverted.Enabled || reverted.SHA256 != installed.SHA256 {
		t.Fatalf("rollback failed to restore NDK package: %v %+v", err, reverted)
	}
	if _, err := store.SetEnabled(context.Background(), id, true); err != nil {
		t.Fatal(err)
	}
	resource, err := store.Resource(id, "ui.main", true)
	if err != nil || !bytes.HasPrefix(resource.Content, []byte("NXBF")) {
		t.Fatalf("restored app has no program: %v", err)
	}
	if _, err := store.Uninstall(id, true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppComponent(id, false); err == nil {
		t.Fatal("uninstalled NDK app is still indexed")
	}
	if _, err := store.Rollback(id); err == nil {
		t.Fatal("uninstalled NDK app retained rollback")
	}
}
