package narstore

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nelvi/internal/nar"
)

func testApp(id string) *nar.Document {
	app := nar.NewDocument(nar.FormatApp, id, "1.0.0", "Test App")
	app.Resources = []nar.Resource{nar.NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	app.App = &nar.AppSpec{SingleInstance: true, Windows: []nar.WindowDefinition{{ID: "main", Title: "Test", UI: "ui.main", Initial: true, Singleton: true, Width: 800, Height: 600}}}
	return app
}

func testBundle(t *testing.T, bundleID, componentID string) []byte {
	t.Helper()
	component, err := nar.Embed(testApp(componentID))
	if err != nil {
		t.Fatal(err)
	}
	bundle := nar.NewDocument(nar.FormatBundle, bundleID, "1.0.0", "Test Bundle")
	bundle.Bundle = &nar.BundleSpec{Components: []nar.EmbeddedComponent{component}}
	raw, err := nar.Encode(bundle)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestInstallPersistsCanonicalComponentStore(t *testing.T) {
	root := t.TempDir()
	store, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	raw := testBundle(t, "com.example.bundle", "com.example.app")
	inst, err := store.Install("example.nbundle", raw)
	if err != nil {
		t.Fatal(err)
	}
	if inst.Status != "enabled" || !inst.Enabled || len(inst.Components) != 1 {
		t.Fatalf("unexpected installation: %#v", inst)
	}
	stateRaw, err := os.ReadFile(filepath.Join(root, stateFilename))
	if err != nil {
		t.Fatal(err)
	}
	if len(stateRaw) == 0 || stateRaw[0]>>5 != 5 {
		t.Fatal("component store state is not a CBOR map")
	}
	if _, err := nar.DecodeCanonical(stateRaw); err != nil {
		t.Fatalf("state is not canonical CBOR: %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	foundBundle, foundApp := false, false
	for _, entry := range entries {
		foundBundle = foundBundle || strings.HasSuffix(entry.Name(), nar.ExtensionBundle)
		foundApp = foundApp || strings.HasSuffix(entry.Name(), nar.ExtensionApp)
	}
	if !foundBundle || !foundApp {
		t.Fatalf("content-addressed artifacts missing: bundle=%t app=%t", foundBundle, foundApp)
	}
}

func TestInstallRejectsActiveComponentCollision(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Install("one.nbundle", testBundle(t, "com.example.one", "com.example.shared")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Install("two.nbundle", testBundle(t, "com.example.two", "com.example.shared")); err == nil || !strings.Contains(err.Error(), "already provided") {
		t.Fatalf("expected active component collision, got %v", err)
	}
}

func TestDisabledBundleReleasesComponentID(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Install("one.nbundle", testBundle(t, "com.example.one", "com.example.shared")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetEnabled(context.Background(), "com.example.one", false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Install("two.nbundle", testBundle(t, "com.example.two", "com.example.shared")); err != nil {
		t.Fatalf("disabled bundle should release component id: %v", err)
	}
	if _, err := store.SetEnabled(context.Background(), "com.example.one", true); err == nil {
		t.Fatal("re-enabling colliding bundle should fail")
	}
}

func TestComponentResourceLookupUsesIDsNotPaths(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Install("example.nbundle", testBundle(t, "com.example.bundle", "com.example.app")); err != nil {
		t.Fatal(err)
	}
	resource, err := store.Resource("com.example.app", "ui.main", true)
	if err != nil {
		t.Fatal(err)
	}
	if resource.Type != nar.ResourceTypeNexa {
		t.Fatalf("resource type=%s", resource.Type)
	}
	if _, err := store.Resource("com.example.app", "ui/main.nxsh", true); err == nil {
		t.Fatal("path-like lookup unexpectedly resolved")
	}
}

func TestAppComponentsResolveOwningBundleAndRuntimeShape(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Install("example.nbundle", testBundle(t, "com.example.bundle", "com.example.app")); err != nil {
		t.Fatal(err)
	}
	apps, err := store.AppComponents(true)
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != 1 {
		t.Fatalf("apps=%d", len(apps))
	}
	if apps[0].BundleID != "com.example.bundle" || apps[0].Document == nil || apps[0].Document.App == nil || !apps[0].Document.App.SingleInstance {
		t.Fatalf("unexpected resolved app: %#v", apps[0])
	}
	resolved, err := store.AppComponent("com.example.app", true)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Component.Format != nar.FormatApp {
		t.Fatalf("format=%s", resolved.Component.Format)
	}
	if _, err := store.SetEnabled(context.Background(), "com.example.bundle", false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppComponent("com.example.app", true); err == nil {
		t.Fatal("disabled NAR app remained launchable")
	}
}

func TestMissingArtifactMarksInstallationBroken(t *testing.T) {
	root := t.TempDir()
	store, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := store.Install("example.nbundle", testBundle(t, "com.example.bundle", "com.example.app"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, inst.SHA256+nar.ExtensionBundle)); err != nil {
		t.Fatal(err)
	}
	items, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Status != "broken" {
		t.Fatalf("expected broken installation: %#v", items)
	}
	if _, err := store.SetEnabled(context.Background(), inst.ID, true); err == nil {
		t.Fatal("broken bundle should not enable")
	}
}

func TestUninstallGarbageCollectsUnreferencedArtifacts(t *testing.T) {
	root := t.TempDir()
	store, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := store.Install("example.nbundle", testBundle(t, "com.example.bundle", "com.example.app"))
	if err != nil {
		t.Fatal(err)
	}
	componentHash := inst.Components[0].SHA256
	if _, err := store.Uninstall(inst.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, inst.SHA256+nar.ExtensionBundle)); !os.IsNotExist(err) {
		t.Fatalf("bundle artifact survived GC: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, componentHash+nar.ExtensionApp)); !os.IsNotExist(err) {
		t.Fatalf("component artifact survived GC: %v", err)
	}
}

func TestManagedBundleCannotBeDisabledOrUninstalled(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app := nar.NewDocument(nar.FormatApp, "com.example.managed", "1.0.0", "Managed")
	app.Resources = []nar.Resource{nar.NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	app.App = &nar.AppSpec{Windows: []nar.WindowDefinition{{ID: "main", Title: "Managed", UI: "ui.main", Initial: true, Singleton: true}}}
	component, err := nar.Embed(app)
	if err != nil {
		t.Fatal(err)
	}
	bundle := nar.NewDocument(nar.FormatBundle, "com.example.managed.bundle", "1.0.0", "Managed Bundle")
	bundle.Bundle = &nar.BundleSpec{Components: []nar.EmbeddedComponent{component}}
	raw, err := nar.Encode(bundle)
	if err != nil {
		t.Fatal(err)
	}
	installed, err := store.InstallManaged("managed.nbundle", raw)
	if err != nil {
		t.Fatal(err)
	}
	if !installed.Managed {
		t.Fatal("managed flag missing")
	}
	if _, err := store.SetEnabled(context.Background(), installed.ID, false); err == nil {
		t.Fatal("managed bundle disable must fail")
	}
	if _, err := store.Uninstall(installed.ID, true); err == nil {
		t.Fatal("managed bundle uninstall must fail")
	}
}

func encodeArtifact(t *testing.T, document *nar.Document) []byte {
	t.Helper()
	raw, err := nar.Encode(document)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestStandaloneArtifactsInstallThroughUnifiedStore(t *testing.T) {
	componentStore, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	app := testApp("com.example.standalone.app")
	service := nar.NewDocument(nar.FormatService, "com.example.standalone.service", "1.0.0", "Standalone Service")
	service.Resources = []nar.Resource{nar.NewResource("service.main", "php", "application/x-httpd-php", []byte("<?php echo 'ok';"))}
	service.Service = &nar.ServiceSpec{Runtime: "php", Entry: "service.main", Scope: "installation", Start: "manual", Restart: "never"}
	addon := nar.NewDocument(nar.FormatAddon, "com.example.standalone.addon", "1.0.0", "Standalone Addon")
	addon.Resources = []nar.Resource{nar.NewResource("addon.main", "php", "application/x-httpd-php", []byte("<?php echo 'ok';"))}
	addon.Addon = &nar.AddonSpec{Runtime: "php", Entry: "addon.main", Protocol: "nelvi.naddon/1"}

	cases := []struct {
		name      string
		document  *nar.Document
		kind, ext string
	}{
		{"app.napp", app, "app", nar.ExtensionApp},
		{"service.nservice", service, "service", nar.ExtensionService},
		{"addon.naddon", addon, "addon", nar.ExtensionAddon},
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			inst, err := componentStore.InstallArtifact(tc.name, encodeArtifact(t, tc.document))
			if err != nil {
				t.Fatal(err)
			}
			if inst.ArtifactKind != tc.kind || inst.SourceType != "manual" || inst.BundleID != tc.document.ID || len(inst.Components) != 1 {
				t.Fatalf("unexpected standalone installation: %#v", inst)
			}
			if inst.Components[0].ID != tc.document.ID || inst.Components[0].Kind != tc.kind {
				t.Fatalf("unexpected standalone component: %#v", inst.Components[0])
			}
		})
	}
	components, err := componentStore.Components(false)
	if err != nil {
		t.Fatal(err)
	}
	if len(components) != 3 {
		t.Fatalf("components=%d", len(components))
	}
	for _, component := range components {
		if component.SourceType != "manual" || component.InstallationID == "" || component.OwnerName == "" {
			t.Fatalf("missing ownership metadata: %#v", component)
		}
	}
}

func TestArtifactPreviewShowsBundleContents(t *testing.T) {
	raw := testBundle(t, "com.example.preview", "com.example.preview.app")
	preview, err := InspectArtifact("preview.nbundle", raw)
	if err != nil {
		t.Fatal(err)
	}
	if preview.ArtifactKind != "bundle" || preview.ComponentCount != 1 || preview.AppCount != 1 || preview.ServiceCount != 0 || preview.AddonCount != 0 {
		t.Fatalf("unexpected preview: %#v", preview)
	}
	if len(preview.Components) != 1 || preview.Components[0].ID != "com.example.preview.app" || preview.Components[0].Runtime != nar.ResourceTypeNexa {
		t.Fatalf("unexpected preview components: %#v", preview.Components)
	}
}

func TestBundleInstallUsesManualProvenance(t *testing.T) {
	root := t.TempDir()
	componentStore, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := componentStore.Install("legacy.nbundle", testBundle(t, "com.example.legacy", "com.example.legacy.app"))
	if err != nil {
		t.Fatal(err)
	}
	if inst.ArtifactKind != "bundle" || inst.SourceType != "manual" {
		t.Fatalf("unexpected new bundle state: %#v", inst)
	}
	items, err := componentStore.List()
	if err != nil || len(items) != 1 {
		t.Fatalf("list: %v %#v", err, items)
	}
	if items[0].ArtifactKind != "bundle" || items[0].SourceType != "manual" {
		t.Fatalf("unexpected restored bundle state: %#v", items[0])
	}
}

func TestLegacySourceTypesNormalizeToProvenance(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	installed, err := store.InstallArtifact("manual.napp", encodeArtifact(t, testApp("com.example.legacy-source")))
	if err != nil {
		t.Fatal(err)
	}
	base := installationMap(installed)

	cases := []struct {
		legacy  string
		managed bool
		want    string
	}{
		{"standalone", false, SourceTypeManual},
		{"bundle", false, SourceTypeManual},
		{"system", true, SourceTypeDistribution},
		{"managed", true, SourceTypeDistribution},
		{"deployment", true, SourceTypeDeployment},
	}
	for _, tc := range cases {
		t.Run(tc.legacy, func(t *testing.T) {
			m := make(map[string]any, len(base))
			for key, value := range base {
				m[key] = value
			}
			m["sourceType"] = tc.legacy
			m["managed"] = tc.managed
			decoded, err := installationFromMap(m)
			if err != nil {
				t.Fatal(err)
			}
			if decoded.SourceType != tc.want {
				t.Fatalf("legacy source %q normalized to %q, want %q", tc.legacy, decoded.SourceType, tc.want)
			}
		})
	}
}

func TestDeploymentArtifactIsLockedAndAlwaysEnabled(t *testing.T) {
	componentStore, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app := testApp("com.example.deployment.app")
	installed, err := componentStore.InstallDeployment("deployment.napp", encodeArtifact(t, app), "/config/deployment.napp")
	if err != nil {
		t.Fatal(err)
	}
	if !installed.Managed || installed.Mutable || installed.SourceType != "deployment" || installed.ManagedSource != "/config/deployment.napp" || installed.DesiredState != "enabled" || !installed.Enabled {
		t.Fatalf("unexpected deployment state: %#v", installed)
	}
	if _, err := componentStore.SetEnabled(context.Background(), installed.ID, false); err == nil {
		t.Fatal("deployment artifact disable must fail")
	}
	if _, err := componentStore.Uninstall(installed.ID, false); err == nil {
		t.Fatal("deployment artifact uninstall must fail")
	}
}

func TestDeploymentArtifactDisablesLowerPriorityManualConflict(t *testing.T) {
	componentStore, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := componentStore.Install("manual.nbundle", testBundle(t, "com.example.manual", "com.example.shared")); err != nil {
		t.Fatal(err)
	}
	if _, err := componentStore.InstallDeployment("deployment.nbundle", testBundle(t, "com.example.deployment", "com.example.shared"), "/config/deployment.nbundle"); err != nil {
		t.Fatal(err)
	}
	manual, ok, err := componentStore.Get("com.example.manual")
	if err != nil || !ok {
		t.Fatalf("manual install missing: %v", err)
	}
	if manual.Enabled || manual.Status != "disabled" {
		t.Fatalf("manual conflict was not disabled: %#v", manual)
	}
}

func TestDistributionArtifactOutranksDeploymentConflict(t *testing.T) {
	componentStore, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := componentStore.InstallDistributionArtifact("distribution.nbundle", testBundle(t, "com.example.distribution", "com.example.shared"), "distribution/artifacts/distribution.nbundle", ArtifactPolicy{Required: true, Managed: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := componentStore.InstallDeployment("deployment.nbundle", testBundle(t, "com.example.deployment", "com.example.shared"), "/config/deployment.nbundle"); err == nil {
		t.Fatal("deployment must not override distribution-owned component")
	}
}

func TestPruneDeploymentRemovesOnlyStaleDeploymentInstallations(t *testing.T) {
	componentStore, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := componentStore.InstallArtifact("manual.napp", encodeArtifact(t, testApp("com.example.manual.app"))); err != nil {
		t.Fatal(err)
	}
	if _, err := componentStore.InstallDeployment("one.napp", encodeArtifact(t, testApp("com.example.deployment.one")), "/config/one.napp"); err != nil {
		t.Fatal(err)
	}
	if _, err := componentStore.InstallDeployment("two.napp", encodeArtifact(t, testApp("com.example.deployment.two")), "/config/two.napp"); err != nil {
		t.Fatal(err)
	}
	removed, err := componentStore.PruneDeployment(map[string]bool{"com.example.deployment.two": true})
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 1 || removed[0].ID != "com.example.deployment.one" {
		t.Fatalf("unexpected pruned installations: %#v", removed)
	}
	items, err := componentStore.List()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, item := range items {
		seen[item.ID] = true
	}
	if !seen["com.example.manual.app"] || !seen["com.example.deployment.two"] || seen["com.example.deployment.one"] {
		t.Fatalf("unexpected remaining installations: %#v", items)
	}
}

func TestPruneDistributionRemovesObsoleteImageOwnedInstallationsOnly(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	obsolete := testBundle(t, "nelvi.system.bundle", "nelvi.old.app")
	if _, err := store.InstallManaged("nelvi.system.bundle.nbundle", obsolete); err != nil {
		t.Fatal(err)
	}
	keepDoc := testApp("nelvi.keep")
	keepRaw := encodeArtifact(t, keepDoc)
	if _, err := store.InstallDistributionArtifact("nelvi.keep.napp", keepRaw, "distribution/nelvi.keep.napp", ArtifactPolicy{Required: true, Managed: true}); err != nil {
		t.Fatal(err)
	}
	manualDoc := testApp("com.example.manual")
	manualRaw := encodeArtifact(t, manualDoc)
	if _, err := store.InstallArtifact("manual.napp", manualRaw); err != nil {
		t.Fatal(err)
	}

	removed, err := store.PruneDistribution(map[string]bool{"nelvi.keep": true})
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 1 || removed[0].ID != "nelvi.system.bundle" {
		t.Fatalf("unexpected pruned distribution installations: %#v", removed)
	}
	if _, ok, err := store.Get("nelvi.system.bundle"); err != nil || ok {
		t.Fatalf("obsolete system bundle survived prune: ok=%t err=%v", ok, err)
	}
	if _, ok, err := store.Get("nelvi.keep"); err != nil || !ok {
		t.Fatalf("desired system artifact was pruned: ok=%t err=%v", ok, err)
	}
	if _, ok, err := store.Get("com.example.manual"); err != nil || !ok {
		t.Fatalf("manual artifact was pruned by distribution reconciliation: ok=%t err=%v", ok, err)
	}
}

func TestDistributionPolicyIsIndependentFromProvenance(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	raw := encodeArtifact(t, testApp("com.example.distribution.mutable"))
	policy := ArtifactPolicy{Removable: true, Disableable: true, Replaceable: true, Managed: true}
	installed, err := store.InstallDistributionArtifact("mutable.napp", raw, "distribution/artifacts/mutable.napp", policy)
	if err != nil {
		t.Fatal(err)
	}
	if installed.SourceType != SourceTypeDistribution || !installed.Managed || installed.Required || !installed.Removable || !installed.Disableable || !installed.Replaceable || !installed.Mutable {
		t.Fatalf("distribution policy was not preserved independently: %#v", installed)
	}
	if _, err := store.SetEnabled(context.Background(), installed.ID, false); err != nil {
		t.Fatalf("disableable distribution artifact should disable: %v", err)
	}
	if _, err := store.SetEnabled(context.Background(), installed.ID, true); err != nil {
		t.Fatalf("distribution artifact should re-enable: %v", err)
	}
	if _, err := store.Uninstall(installed.ID, false); err != nil {
		t.Fatalf("removable distribution artifact should uninstall: %v", err)
	}
}

func TestLifecyclePolicyDoesNotDependOnManagedFlag(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	raw := encodeArtifact(t, testApp("com.example.distribution.locked"))
	installed, err := store.InstallDistributionArtifact("locked.napp", raw, "distribution/artifacts/locked.napp", ArtifactPolicy{Required: true, Managed: false})
	if err != nil {
		t.Fatal(err)
	}
	if installed.Managed || installed.Removable || installed.Disableable || installed.Mutable == true {
		t.Fatalf("locked lifecycle policy unexpectedly follows managed flag: %#v", installed)
	}
	if _, err := store.SetEnabled(context.Background(), installed.ID, false); err == nil {
		t.Fatal("disable must be denied by disableable=false even when managed=false")
	}
	if _, err := store.Uninstall(installed.ID, false); err == nil {
		t.Fatal("uninstall must be denied by removable=false even when managed=false")
	}
}

func TestReplaceablePolicyControlsCrossSourceReplacement(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first := encodeArtifact(t, testApp("com.example.replaceable"))
	if _, err := store.InstallDistributionArtifact("first.napp", first, "distribution/artifacts/first.napp", ArtifactPolicy{Replaceable: true}); err != nil {
		t.Fatal(err)
	}
	second := nar.NewDocument(nar.FormatApp, "com.example.replaceable", "2.0.0", "Replacement")
	second.Resources = []nar.Resource{nar.NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	second.App = &nar.AppSpec{Windows: []nar.WindowDefinition{{ID: "main", Title: "Replacement", UI: "ui.main", Initial: true}}}
	replaced, err := store.InstallDeployment("replacement.napp", encodeArtifact(t, second), "/config/replacement.napp")
	if err != nil {
		t.Fatalf("replaceable distribution artifact should allow cross-source replacement: %v", err)
	}
	if replaced.SourceType != SourceTypeDeployment || replaced.Version != "2.0.0" {
		t.Fatalf("unexpected replacement: %#v", replaced)
	}
}

func TestReconcileDistributionArtifactIsIdempotentAndPreservesAllowedDisabledState(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	policy := ArtifactPolicy{Removable: true, Disableable: true, Managed: true}
	raw := encodeArtifact(t, testApp("com.example.reconcile"))
	installed, changed, err := store.ReconcileDistributionArtifact("reconcile.napp", raw, "distribution/artifacts/reconcile.napp", policy)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || installed.SourceType != SourceTypeDistribution {
		t.Fatalf("first reconciliation must materialize the artifact: changed=%t installation=%#v", changed, installed)
	}
	if _, err := store.SetEnabled(context.Background(), installed.ID, false); err != nil {
		t.Fatal(err)
	}
	before, ok, err := store.Get(installed.ID)
	if err != nil || !ok {
		t.Fatalf("distribution artifact missing before idempotency check: ok=%t err=%v", ok, err)
	}
	after, changed, err := store.ReconcileDistributionArtifact("reconcile.napp", raw, "distribution/artifacts/reconcile.napp", policy)
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Fatal("unchanged distribution artifact was rewritten during reconciliation")
	}
	if after.Enabled || after.Status != "disabled" || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("unchanged reconciliation did not preserve disabled state/timestamps: before=%#v after=%#v", before, after)
	}
}

func TestReconcileDistributionArtifactUpdatesImageAndPolicyWithoutForcingAllowedEnable(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	policy := ArtifactPolicy{Removable: true, Disableable: true, Managed: false}
	firstDoc := testApp("com.example.reconcile-update")
	firstRaw := encodeArtifact(t, firstDoc)
	first, _, err := store.ReconcileDistributionArtifact("update.napp", firstRaw, "distribution/artifacts/update.napp", policy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetEnabled(context.Background(), first.ID, false); err != nil {
		t.Fatal(err)
	}

	secondDoc := testApp("com.example.reconcile-update")
	secondDoc.Version = "2.0.0"
	secondDoc.Metadata.Name = "Updated App"
	secondRaw := encodeArtifact(t, secondDoc)
	updatedPolicy := ArtifactPolicy{Removable: true, Disableable: true, Replaceable: true, Managed: true}
	updated, changed, err := store.ReconcileDistributionArtifact("moved.napp", secondRaw, "distribution/renamed/update.napp", updatedPolicy)
	if err != nil {
		t.Fatalf("same distribution must be able to move/update a non-replaceable artifact: %v", err)
	}
	if !changed || updated.Version != "2.0.0" || updated.ManagedSource != "distribution/renamed/update.napp" || !updated.Managed || !updated.Replaceable {
		t.Fatalf("distribution update was not reconciled: changed=%t installation=%#v", changed, updated)
	}
	if updated.Enabled || updated.Status != "disabled" {
		t.Fatalf("allowed disabled state was lost across distribution update: %#v", updated)
	}
}

func TestReconcileRequiredDistributionArtifactRepairsBrokenImageState(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	policy := ArtifactPolicy{Required: true, Managed: true}
	raw := encodeArtifact(t, testApp("com.example.required-repair"))
	installed, _, err := store.ReconcileDistributionArtifact("required.napp", raw, "distribution/artifacts/required.napp", policy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(store.artifactPath(installed.SHA256, nar.ExtensionApp)); err != nil {
		t.Fatal(err)
	}
	broken, ok, err := store.Get(installed.ID)
	if err != nil || !ok || broken.Status != "broken" {
		t.Fatalf("test artifact did not become broken: ok=%t err=%v installation=%#v", ok, err, broken)
	}
	repaired, changed, err := store.ReconcileDistributionArtifact("required.napp", raw, "distribution/artifacts/required.napp", policy)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || repaired.Status != "enabled" || !repaired.Required || repaired.DesiredState != "enabled" {
		t.Fatalf("required artifact was not repaired to desired state: changed=%t installation=%#v", changed, repaired)
	}
}

func TestOptionalDistributionUninstallPersistsRemovalIntentAcrossRestart(t *testing.T) {
	root := t.TempDir()
	store, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	policy := ArtifactPolicy{Removable: true, Disableable: true, Replaceable: true}
	raw := encodeArtifact(t, testApp("com.example.optional-removal"))
	installed, changed, err := store.ReconcileDistributionArtifact("optional.napp", raw, "distribution/artifacts/optional.napp", policy)
	if err != nil || !changed {
		t.Fatalf("initial optional distribution reconciliation failed: changed=%t err=%v", changed, err)
	}
	if _, err := store.Uninstall(installed.ID, false); err != nil {
		t.Fatal(err)
	}
	removed, err := store.DistributionRemovalRecorded(installed.ID)
	if err != nil || !removed {
		t.Fatalf("distribution removal intent was not recorded: removed=%t err=%v", removed, err)
	}

	store, err = New(root)
	if err != nil {
		t.Fatal(err)
	}
	result, changed, err := store.ReconcileDistributionArtifact("optional.napp", raw, "distribution/artifacts/optional.napp", policy)
	if err != nil {
		t.Fatal(err)
	}
	if changed || result.ID != "" {
		t.Fatalf("removed optional artifact was rematerialized after restart: changed=%t installation=%#v", changed, result)
	}
	if _, ok, err := store.Get(installed.ID); err != nil || ok {
		t.Fatalf("removed optional artifact exists after restart reconciliation: ok=%t err=%v", ok, err)
	}
}

func TestRequiredDistributionPolicyOverridesRemovalIntent(t *testing.T) {
	root := t.TempDir()
	store, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	raw := encodeArtifact(t, testApp("com.example.optional-becomes-required"))
	optional := ArtifactPolicy{Removable: true, Disableable: true, Replaceable: true}
	installed, _, err := store.ReconcileDistributionArtifact("artifact.napp", raw, "distribution/artifacts/artifact.napp", optional)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Uninstall(installed.ID, false); err != nil {
		t.Fatal(err)
	}

	required := ArtifactPolicy{Required: true, Managed: true}
	restored, changed, err := store.ReconcileDistributionArtifact("artifact.napp", raw, "distribution/artifacts/artifact.napp", required)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || restored.ID != installed.ID || !restored.Required || !restored.Enabled || restored.DesiredState != "enabled" {
		t.Fatalf("required policy did not restore removed distribution artifact: changed=%t installation=%#v", changed, restored)
	}
	removed, err := store.DistributionRemovalRecorded(installed.ID)
	if err != nil || removed {
		t.Fatalf("required restoration did not clear removal intent: removed=%t err=%v", removed, err)
	}
}

func TestPruneDistributionDropsRemovalIntentForNoLongerSelectedArtifact(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	policy := ArtifactPolicy{Removable: true, Disableable: true, Replaceable: true}
	raw := encodeArtifact(t, testApp("com.example.optional-pruned"))
	installed, _, err := store.ReconcileDistributionArtifact("optional.napp", raw, "distribution/artifacts/optional.napp", policy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Uninstall(installed.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PruneDistribution(map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	removed, err := store.DistributionRemovalRecorded(installed.ID)
	if err != nil || removed {
		t.Fatalf("obsolete distribution removal intent survived manifest pruning: removed=%t err=%v", removed, err)
	}
	if _, changed, err := store.ReconcileDistributionArtifact("optional.napp", raw, "distribution/artifacts/optional.napp", policy); err != nil || !changed {
		t.Fatalf("reintroduced optional artifact did not install after obsolete intent was pruned: changed=%t err=%v", changed, err)
	}
}
