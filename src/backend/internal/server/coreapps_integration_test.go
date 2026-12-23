package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"nelvi/internal/coreapps"
	"nelvi/internal/narstore"
)

func TestCoreAppsIndependentOfDistributionAndCannotBeRemoved(t *testing.T) {
	repo, err := narstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, distribution := range []string{"nelvi-minimal", "nelvi"} {
		if err := ensureSystemDistributionArtifacts(repo, filepath.Join("..", "..", "..", "distributions", distribution)); err != nil {
			t.Fatal(err)
		}
		for _, id := range coreapps.IDs() {
			app, present, err := repo.Get(id)
			if err != nil || !present {
				t.Fatalf("%s not present in %s: %v", id, distribution, err)
			}
			if app.SourceType != narstore.SourceTypeCore || !app.Managed || !app.Required || !app.Enabled || app.Disableable || app.Removable || app.Replaceable {
				t.Fatalf("%s must be immutable Core app: %+v", id, app)
			}
			if _, err := repo.Uninstall(id, false); err == nil {
				t.Fatalf("%s could be uninstalled", id)
			}
			if _, err := repo.SetEnabled(context.Background(), id, false); err == nil {
				t.Fatalf("%s could be disabled", id)
			}
		}
	}
}

func TestCoreAppsMigrateExistingImmutableDistributionOwnership(t *testing.T) {
	repo, err := narstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range coreapps.IDs() {
		raw, err := coreapps.Artifact(id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := repo.InstallDistributionArtifact(id+".napp", raw, "distribution/artifacts/"+id+".napp", narstore.ArtifactPolicy{Required: true, Managed: true}); err != nil {
			t.Fatal(err)
		}
	}
	if err := ensureEmbeddedCoreApps(repo); err != nil {
		t.Fatal(err)
	}
	for _, id := range coreapps.IDs() {
		app, ok, err := repo.Get(id)
		if err != nil || !ok || app.SourceType != narstore.SourceTypeCore || app.ManagedSource != "core/"+id {
			t.Fatalf("%s migration failed: %#v %v", id, app, err)
		}
	}
}

func TestCoreAppsDoNotRequireDistributionArtifactFiles(t *testing.T) {
	// Copies only the manifest and branding; no source NAPP may be required to
	// supply Admin Center/Settings/Files at runtime.
	distributionDir := filepath.Join("..", "..", "..", "distributions", "nelvi-minimal")
	root := t.TempDir()
	for _, file := range []string{"distribution.json", "branding/logo.png", "branding/icon.png"} {
		raw, err := os.ReadFile(filepath.Join(distributionDir, file))
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root, file)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0644); err != nil {
			t.Fatal(err)
		}
	}
	repo, err := narstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureSystemDistributionArtifacts(repo, root); err != nil {
		t.Fatal(err)
	}
	apps, err := repo.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != len(coreapps.IDs()) {
		t.Fatalf("expected %d embedded Core apps, got %d", len(coreapps.IDs()), len(apps))
	}
}
