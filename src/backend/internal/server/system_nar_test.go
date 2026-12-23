package server

import (
	"os"
	"path/filepath"
	"testing"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
)

func TestSystemDistributionUpgradePrunesTransitionalBundle(t *testing.T) {
	store, err := narstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	// Simulate an RC3.0.8 installation where nelvi.users still belonged to the
	// generated platform-owned transition bundle.
	app := nar.NewDocument(nar.FormatApp, "nelvi.users", "1.0.0-rc.3.0.8", "Nelvi-Benutzer")
	app.Resources = []nar.Resource{nar.NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	app.App = &nar.AppSpec{Windows: []nar.WindowDefinition{{ID: "main", Title: "Users", UI: "ui.main", Initial: true, Singleton: true}}}
	embedded, err := nar.Embed(app)
	if err != nil {
		t.Fatal(err)
	}
	bundle := nar.NewDocument(nar.FormatBundle, systemBundleID, "1.0.0-rc.3.0.8", "Nelvi System (transition)")
	bundle.Bundle = &nar.BundleSpec{Components: []nar.EmbeddedComponent{embedded}}
	raw, err := nar.Encode(bundle)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.InstallManaged(systemBundleID+nar.ExtensionBundle, raw); err != nil {
		t.Fatal(err)
	}

	distributionDir := filepath.Join("..", "..", "..", "distributions", "nelvi")
	if err := ensureSystemDistributionArtifacts(store, distributionDir); err != nil {
		t.Fatal(err)
	}

	if _, ok, err := store.Get(systemBundleID); err != nil {
		t.Fatal(err)
	} else if ok {
		t.Fatal("transitional nelvi.system.bundle survived distribution reconciliation")
	}
	if users, ok, err := store.Get("nelvi.users"); err != nil {
		t.Fatal(err)
	} else if ok {
		t.Fatalf("retired standalone users app survived distribution upgrade: %#v", users)
	}
	if admin, ok, err := store.Get("nelvi.admin-center"); err != nil || !ok {
		t.Fatalf("central Admin Center must survive distribution upgrade: ok=%t err=%v app=%#v", ok, err, admin)
	}
}

func TestStandaloneAdministrationAppsArePrunedOnUpdate(t *testing.T) {
	store, err := narstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	distributionDir := filepath.Join("..", "..", "..", "distributions", "nelvi")
	policy := narstore.ArtifactPolicy{Required: true, Managed: true}
	for _, id := range []string{"nelvi.apps", "nelvi.performance", "nelvi.users"} {
		name := id + nar.ExtensionApp
		raw, err := os.ReadFile(filepath.Join(distributionDir, "artifacts", name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.InstallDistributionArtifact(name, raw, "distribution/artifacts/"+name, policy); err != nil {
			t.Fatal(err)
		}
	}
	if err := ensureSystemDistributionArtifacts(store, distributionDir); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"nelvi.apps", "nelvi.performance", "nelvi.users"} {
		if item, ok, err := store.Get(id); err != nil {
			t.Fatal(err)
		} else if ok {
			t.Fatalf("retired standalone app survived upgrade: %s %#v", id, item)
		}
	}
	if _, ok, err := store.Get("nelvi.admin-center"); err != nil || !ok {
		t.Fatalf("Admin Center not retained: ok=%t err=%v", ok, err)
	}
}

func TestRC67SystemActivityConsolidationPrunesLegacyStatusApps(t *testing.T) {
	store, err := narstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	distributionDir := filepath.Join("..", "..", "..", "distributions", "nelvi")
	policy := narstore.ArtifactPolicy{Required: true, Managed: true}
	for _, id := range []string{"nelvi.addons", "nelvi.background", "nelvi.network"} {
		name := id + nar.ExtensionApp
		raw, readErr := os.ReadFile(filepath.Join(distributionDir, "artifacts", name))
		if readErr != nil {
			t.Fatal(readErr)
		}
		if _, installErr := store.InstallDistributionArtifact(name, raw, "distribution/artifacts/"+name, policy); installErr != nil {
			t.Fatal(installErr)
		}
	}
	if err := ensureSystemDistributionArtifacts(store, distributionDir); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"nelvi.addons", "nelvi.background", "nelvi.network"} {
		if installation, ok, getErr := store.Get(id); getErr != nil {
			t.Fatal(getErr)
		} else if ok {
			t.Fatalf("consolidated legacy status app survived RC6.7 distribution reconciliation: %#v", installation)
		}
	}
	if system, ok, getErr := store.Get("nelvi.admin-center"); getErr != nil || !ok {
		t.Fatalf("central nelvi.admin-center app missing after consolidation: ok=%t err=%v installation=%#v", ok, getErr, system)
	}
}

func TestMinimalDistributionUsesSameCoreWithNoOptionalApps(t *testing.T) {
	store, err := narstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	distributionDir := filepath.Join("..", "..", "..", "distributions", "nelvi-minimal")
	if err := ensureSystemDistributionArtifacts(store, distributionDir); err != nil {
		t.Fatal(err)
	}

	installations, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]bool{
		"nelvi.files":        false,
		"nelvi.settings":     false,
		"nelvi.admin-center": false,
		"nelvi.terminal":     false,
	}
	for _, installation := range installations {
		seen, selected := expected[installation.ID]
		if !selected {
			t.Fatalf("minimal distribution installed unexpected non-Core artifact %s", installation.ID)
		}
		if seen {
			t.Fatalf("minimal distribution installed duplicate artifact %s", installation.ID)
		}
		expected[installation.ID] = true
		if installation.SourceType != narstore.SourceTypeCore || !installation.Required || !installation.Managed || !installation.Enabled || installation.Removable || installation.Disableable || installation.Replaceable {
			t.Fatalf("minimal distribution policy/provenance mismatch for %s: %#v", installation.ID, installation)
		}
	}
	for id, found := range expected {
		if !found {
			t.Fatalf("minimal distribution did not install embedded Core artifact %s", id)
		}
	}
}

func TestSystemDistributionInstallsOnlyManifestSelectedArtifacts(t *testing.T) {
	store, err := narstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	artifactDir := filepath.Join(root, "artifacts")
	if err := os.MkdirAll(artifactDir, 0o755); err != nil {
		t.Fatal(err)
	}
	makeApp := func(id string) []byte {
		doc := nar.NewDocument(nar.FormatApp, id, "1.0.0", id)
		doc.Resources = []nar.Resource{nar.NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF"+id))}
		doc.App = &nar.AppSpec{Windows: []nar.WindowDefinition{{ID: "main", Title: "Test", UI: "ui.main", Initial: true}}}
		raw, encodeErr := nar.Encode(doc)
		if encodeErr != nil {
			t.Fatal(encodeErr)
		}
		return raw
	}
	if err := os.WriteFile(filepath.Join(artifactDir, "selected.napp"), makeApp("nelvi.selected"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artifactDir, "unlisted.napp"), makeApp("nelvi.unlisted"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := `{
  "schema": "nelvi.distribution/v1",
  "id": "nelvi.test",
  "name": "Test Distribution",
  "version": "1.0.0",
  "branding": {"productName":"Test","logo":"branding/logo.png","icon":"branding/icon.png","accentColor":"#6673ee"},
  "defaults": {"theme":"system","backgroundColor":"#dfe6ee"},
  "artifacts": [{"path":"artifacts/selected.napp","policy":{"required":true,"removable":false,"disableable":false,"replaceable":false,"managed":true}}]
}`
	if err := os.WriteFile(filepath.Join(root, "distribution.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ensureSystemDistributionArtifacts(store, root); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.Get("nelvi.selected"); err != nil || !ok {
		t.Fatalf("manifest-selected app was not installed: ok=%v err=%v", ok, err)
	}
	if _, ok, err := store.Get("nelvi.unlisted"); err != nil {
		t.Fatal(err)
	} else if ok {
		t.Fatal("unlisted artifact was installed even though it is absent from distribution.json")
	}
}

func TestDistributionReconciliationRestoresMissingRequiredArtifact(t *testing.T) {
	store, err := narstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	artifactDir := filepath.Join(root, "artifacts")
	if err := os.MkdirAll(artifactDir, 0o755); err != nil {
		t.Fatal(err)
	}
	doc := nar.NewDocument(nar.FormatApp, "nelvi.required", "1.0.0", "Required")
	doc.Resources = []nar.Resource{nar.NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	doc.App = &nar.AppSpec{Windows: []nar.WindowDefinition{{ID: "main", Title: "Required", UI: "ui.main", Initial: true}}}
	raw, err := nar.Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artifactDir, "required.napp"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := `{"schema":"nelvi.distribution/v1","id":"nelvi.test","name":"Test","version":"1.0.0","branding":{"productName":"Test","logo":"branding/logo.png","icon":"branding/icon.png","accentColor":"#6673ee"},"defaults":{"theme":"system","backgroundColor":"#dfe6ee"},"artifacts":[{"path":"artifacts/required.napp","policy":{"required":true,"removable":false,"disableable":false,"replaceable":false,"managed":true}}]}`
	if err := os.WriteFile(filepath.Join(root, "distribution.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ensureSystemDistributionArtifacts(store, root); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PruneDistribution(map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.Get("nelvi.required"); err != nil || ok {
		t.Fatalf("required artifact was not removed for restoration setup: ok=%t err=%v", ok, err)
	}
	if err := ensureSystemDistributionArtifacts(store, root); err != nil {
		t.Fatal(err)
	}
	restored, ok, err := store.Get("nelvi.required")
	if err != nil || !ok || !restored.Required || !restored.Enabled || restored.DesiredState != "enabled" {
		t.Fatalf("required distribution artifact was not restored: ok=%t err=%v installation=%#v", ok, err, restored)
	}
}

func TestDistributionReconciliationKeepsRemovedOptionalArtifactAbsent(t *testing.T) {
	store, err := narstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	artifactDir := filepath.Join(root, "artifacts")
	if err := os.MkdirAll(artifactDir, 0o755); err != nil {
		t.Fatal(err)
	}
	doc := nar.NewDocument(nar.FormatApp, "nelvi.optional", "1.0.0", "Optional")
	doc.Resources = []nar.Resource{nar.NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	doc.App = &nar.AppSpec{Windows: []nar.WindowDefinition{{ID: "main", Title: "Optional", UI: "ui.main", Initial: true}}}
	raw, err := nar.Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artifactDir, "optional.napp"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := `{"schema":"nelvi.distribution/v1","id":"nelvi.test","name":"Test","version":"1.0.0","branding":{"productName":"Test","logo":"branding/logo.png","icon":"branding/icon.png","accentColor":"#6673ee"},"defaults":{"theme":"system","backgroundColor":"#dfe6ee"},"artifacts":[{"path":"artifacts/optional.napp","policy":{"required":false,"removable":true,"disableable":true,"replaceable":true,"managed":false}}]}`
	if err := os.WriteFile(filepath.Join(root, "distribution.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ensureSystemDistributionArtifacts(store, root); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Uninstall("nelvi.optional", false); err != nil {
		t.Fatal(err)
	}
	if err := ensureSystemDistributionArtifacts(store, root); err != nil {
		t.Fatal(err)
	}
	if optional, ok, err := store.Get("nelvi.optional"); err != nil || ok {
		t.Fatalf("removed optional artifact was rematerialized by startup reconciliation: ok=%t err=%v installation=%#v", ok, err, optional)
	}
	removed, err := store.DistributionRemovalRecorded("nelvi.optional")
	if err != nil || !removed {
		t.Fatalf("startup reconciliation lost optional removal intent: removed=%t err=%v", removed, err)
	}
}

// A Nelvi update must not leave retired image-owned System or Test Center apps
// next to the Admin Center that now owns those exact functions.
func TestAdminCenterConsolidationPrunesRetiredSystemApps(t *testing.T) {
	repo, err := narstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"nelvi.system", "nelvi.test-center"} {
		doc := nar.NewDocument(nar.FormatApp, id, "26.11.0.20261110004", id)
		doc.Resources = []nar.Resource{nar.NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF"+id))}
		doc.App = &nar.AppSpec{Windows: []nar.WindowDefinition{{ID: "main", Title: "Legacy", UI: "ui.main", Initial: true, Singleton: true}}}
		raw, err := nar.Encode(doc)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = repo.InstallDistributionArtifact(id+nar.ExtensionApp, raw, "distribution/artifacts/"+id+nar.ExtensionApp, narstore.ArtifactPolicy{Required: true, Managed: true}); err != nil {
			t.Fatal(err)
		}
	}
	if err := ensureSystemDistributionArtifacts(repo, "../../../distributions/nelvi"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"nelvi.system", "nelvi.test-center"} {
		if _, ok, err := repo.Get(id); err != nil || ok {
			t.Fatalf("retired %s still installed: ok=%t err=%v", id, ok, err)
		}
	}
	if _, ok, err := repo.Get("nelvi.admin-center"); err != nil || !ok {
		t.Fatalf("consolidated admin app missing: %v", err)
	}
}
