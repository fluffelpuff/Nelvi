package server

import (
	"context"
	"path/filepath"
	"testing"

	"nelvi/internal/narstore"
)

func TestComposeDeploymentBindingOverridesOptionalDistributionPolicy(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "distributions", "nelvi")
	root := t.TempDir()
	repo, err := narstore.New(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureSystemDistributionArtifacts(repo, dir, false); err != nil {
		t.Fatal(err)
	}
	compose, ok, err := repo.Get("nelvi.compose")
	if err != nil || !ok || !compose.Removable || !compose.Disableable || compose.DeploymentProtected {
		t.Fatalf("initial Compose policy incorrect: %#v, %v", compose, err)
	}
	if _, err := repo.Uninstall("nelvi.compose", false); err != nil {
		t.Fatal(err)
	}
	if err := ensureSystemDistributionArtifacts(repo, dir, false); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := repo.Get("nelvi.compose"); err != nil || ok {
		t.Fatalf("intentional optional removal not honored: %v", err)
	}
	if err := ensureSystemDistributionArtifacts(repo, dir, true); err != nil {
		t.Fatal(err)
	}
	installed, ok, err := repo.Get("nelvi.compose")
	if err != nil || !ok {
		t.Fatalf("Compose was not restored for deployment: %v", err)
	}
	if installed.SourceType != narstore.SourceTypeDistribution || !installed.DeploymentProtected || !installed.Enabled || !installed.Required || installed.Removable || installed.Disableable || installed.Replaceable {
		t.Fatalf("Compose not protected by deployment: %+v", installed)
	}
	if _, err := repo.Uninstall("nelvi.compose", false); err == nil {
		t.Fatal("deployment Compose could be uninstalled")
	}
	if _, err := repo.SetEnabled(context.Background(), "nelvi.compose", false); err == nil {
		t.Fatal("deployment Compose could be disabled")
	}

	// A second store instance verifies that the binding survives a Core restart.
	restarted, err := narstore.New(root)
	if err != nil {
		t.Fatal(err)
	}
	if compose, ok, err := restarted.Get("nelvi.compose"); err != nil || !ok || !compose.DeploymentProtected {
		t.Fatalf("binding not persisted: %v %+v", err, compose)
	}

	if err := ensureSystemDistributionArtifacts(restarted, dir, false); err != nil {
		t.Fatal(err)
	}
	released, ok, err := restarted.Get("nelvi.compose")
	if err != nil || !ok || released.DeploymentProtected || !released.Removable || !released.Disableable || released.Required {
		t.Fatalf("deployment release did not restore distribution policy: %v %+v", err, released)
	}
	if _, err := restarted.Uninstall("nelvi.compose", false); err != nil {
		t.Fatalf("Compose must be removable when no longer bound: %v", err)
	}
}

func TestComposeDeploymentRequiresSelectedArtifact(t *testing.T) {
	repo, err := narstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	err = ensureSystemDistributionArtifacts(repo, filepath.Join("..", "..", "..", "distributions", "nelvi-minimal"), true)
	if err == nil {
		t.Fatal("missing Compose package silently accepted in deployment mode")
	}
}
