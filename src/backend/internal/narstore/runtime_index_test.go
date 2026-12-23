package narstore

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nelvi/internal/nar"
)

func TestRuntimeIndexReusesValidatedDocumentsAndInvalidatesOnLifecycle(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	raw := testBundle(t, "com.example.bundle", "com.example.app")
	if _, err := store.Install("example.nbundle", raw); err != nil {
		t.Fatal(err)
	}
	first, err := store.AppComponent("com.example.app", true)
	if err != nil {
		t.Fatal(err)
	}
	warmIndex := store.index
	for i := 0; i < 30; i++ {
		found, err := store.AppComponent("com.example.app", true)
		if err != nil {
			t.Fatal(err)
		}
		if store.index != warmIndex || found.Document != first.Document {
			t.Fatal("warm lookup must reuse validated document and index")
		}
	}
	if _, err := store.SetEnabled(context.Background(), "com.example.bundle", false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppComponent("com.example.app", true); err == nil {
		t.Fatal("disabled app leaked from the old snapshot")
	}
	disabled, err := store.AppComponent("com.example.app", false)
	if err != nil || disabled.Document == nil {
		t.Fatalf("disabled app must remain discoverable for administration: %v", err)
	}
	if store.index == warmIndex {
		t.Fatal("index not rebuilt after disable")
	}
	if _, err := store.SetEnabled(context.Background(), "com.example.bundle", true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppComponent("com.example.app", true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Uninstall("com.example.bundle", true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppComponent("com.example.app", false); err == nil {
		t.Fatal("uninstalled app still indexed")
	}
}

func TestRuntimeIndexDetectsExternalStateRevision(t *testing.T) {
	root := t.TempDir()
	a, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	b, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.InstallArtifact("first.napp", encodeArtifact(t, testApp("com.example.first"))); err != nil {
		t.Fatal(err)
	}
	if _, err := a.AppComponent("com.example.first", true); err != nil {
		t.Fatal(err)
	}
	firstIndex := a.index
	if _, err := b.InstallArtifact("second.napp", encodeArtifact(t, testApp("com.example.second"))); err != nil {
		t.Fatal(err)
	}
	if _, err := a.AppComponent("com.example.second", true); err != nil {
		t.Fatalf("external commit not visible: %v", err)
	}
	if a.index == firstIndex {
		t.Fatal("external state revision not detected")
	}
}

func TestRuntimeIndexExplicitIntegrityAuditFailsClosed(t *testing.T) {
	root := t.TempDir()
	s, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := s.InstallArtifact("app.napp", encodeArtifact(t, testApp("com.example.app")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppComponent("com.example.app", true); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, inst.SHA256+nar.ExtensionApp)); err != nil {
		t.Fatal(err)
	}
	if err := s.VerifyRuntimeIntegrity(); err == nil {
		t.Fatal("integrity audit failed to report missing artifact")
	}
	if _, err := s.AppComponent("com.example.app", true); err == nil {
		t.Fatal("cached app remained available after failed integrity audit")
	}
}

func TestRuntimeIndexComponentsKeepOwnerMetadata(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Install("example.nbundle", testBundle(t, "com.example.bundle", "com.example.app")); err != nil {
		t.Fatal(err)
	}
	views, err := s.Components(true)
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 1 || views[0].InstallationID != "com.example.bundle" || views[0].BundleID != "com.example.bundle" || !views[0].Enabled {
		t.Fatalf("unexpected component view: %#v", views)
	}
}

func BenchmarkAppComponentIndexed(b *testing.B) {
	s, err := New(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		id := "com.example.app" + string(rune('a'+i/26)) + string(rune('a'+i%26))
		if _, err := s.InstallArtifact(id+".napp", encodeArtifactForBenchmark(b, testApp(id))); err != nil {
			b.Fatal(err)
		}
	}
	if _, err := s.AppComponent("com.example.appbx", true); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.AppComponent("com.example.appbx", true); err != nil {
			b.Fatal(err)
		}
	}
}

func encodeArtifactForBenchmark(b *testing.B, d *nar.Document) []byte {
	b.Helper()
	raw, err := nar.Encode(d)
	if err != nil {
		b.Fatal(err)
	}
	return raw
}

// A damaged enabled package must not quietly vanish from a successful apps.catalog
// response. Without this guard, the client might close healthy running windows
// after interpreting a partial catalog as an uninstall.
func TestRuntimeIndexFailsClosedOnDamagedEnabledPackage(t *testing.T) {
	root := t.TempDir()
	s, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	good, err := s.InstallArtifact("good.napp", encodeArtifact(t, testApp("com.example.healthy")))
	if err != nil {
		t.Fatal(err)
	}
	bad, err := s.InstallArtifact("bad.napp", encodeArtifact(t, testApp("com.example.damaged")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppComponents(true); err != nil {
		t.Fatal(err)
	}
	// Reopening the store forces a real cold catalog build, as happens on
	// restart or after a state revision. Do not rely on cached index bytes.
	if err := os.Remove(filepath.Join(root, bad.SHA256+nar.ExtensionApp)); err != nil {
		t.Fatal(err)
	}
	restarted, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.AppComponents(true); err == nil || !strings.Contains(err.Error(), bad.ID) {
		t.Fatalf("damaged enabled app disappeared without a catalog error: %v", err)
	}
	listed, err := restarted.List()
	if err != nil || len(listed) != 2 {
		t.Fatalf("installations must remain diagnosable: %v %v", listed, err)
	}
	if _, err := restarted.SetEnabled(context.Background(), bad.ID, false); err != nil {
		t.Fatalf("damaged manual app must be disableable: %v", err)
	}
	apps, err := restarted.AppComponents(true)
	if err != nil || len(apps) != 1 || apps[0].Component.ID != good.ID {
		t.Fatalf("disabled damaged package must not affect healthy apps: %v %v", apps, err)
	}
	if _, err := restarted.SetEnabled(context.Background(), bad.ID, true); err == nil {
		t.Fatal("damaged app must not be re-enabled")
	}
	if _, err := restarted.Uninstall(bad.ID, true); err != nil {
		t.Fatal(err)
	}
	apps, err = restarted.AppComponents(true)
	if err != nil || len(apps) != 1 || apps[0].Component.ID != good.ID {
		t.Fatalf("uninstall must recover catalog: %v %v", apps, err)
	}
}
