package server

import (
	"os"
	"path/filepath"
	"testing"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
)

func deploymentTestApp(t *testing.T, id string) []byte {
	t.Helper()
	doc := nar.NewDocument(nar.FormatApp, id, "1.0.0", id)
	doc.Resources = []nar.Resource{nar.NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	doc.App = &nar.AppSpec{Windows: []nar.WindowDefinition{{ID: "main", Title: "Test", UI: "ui.main", Initial: true, Singleton: true}}}
	raw, err := nar.Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestReconcileDeploymentArtifactsAcceptsFilesAndDirectories(t *testing.T) {
	root := t.TempDir()
	store, err := narstore.New(filepath.Join(root, "store"))
	if err != nil {
		t.Fatal(err)
	}
	configDir := filepath.Join(root, "config")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	one := filepath.Join(configDir, "one.napp")
	two := filepath.Join(configDir, "two.napp")
	if err := os.WriteFile(one, deploymentTestApp(t, "com.example.one"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(two, deploymentTestApp(t, "com.example.two"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := reconcileDeploymentNARArtifacts(store, []string{configDir}); err != nil {
		t.Fatal(err)
	}
	items, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("installations=%d", len(items))
	}
	for _, item := range items {
		if item.SourceType != "deployment" || !item.Required || item.Removable || item.Disableable || item.Replaceable || !item.Managed || item.Mutable || item.DesiredState != "enabled" {
			t.Fatalf("unexpected deployment installation: %#v", item)
		}
	}

	if err := os.Remove(one); err != nil {
		t.Fatal(err)
	}
	if err := reconcileDeploymentNARArtifacts(store, []string{configDir}); err != nil {
		t.Fatal(err)
	}
	items, err = store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != "com.example.two" {
		t.Fatalf("stale deployment was not pruned: %#v", items)
	}
}

func TestReconcileDeploymentArtifactsFailsClosedForMissingConfiguredPath(t *testing.T) {
	store, err := narstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := reconcileDeploymentNARArtifacts(store, []string{"/definitely/missing/nelvi.napp"}); err == nil {
		t.Fatal("missing configured artifact must fail reconciliation")
	}
}
