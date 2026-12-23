package narstore

import (
	"context"
	"os"
	"testing"

	"nelvi/internal/nar"
)

// outdate rewrites a stored app into the package shape used before the current app format.
// Bytes and recorded hash match, as in an instance that was updated.
func outdate(t *testing.T, s *Store, id string) {
	t.Helper()
	state, err := s.loadState()
	if err != nil {
		t.Fatal(err)
	}
	for i := range state.Installations {
		inst := &state.Installations[i]
		if inst.ID != id {
			continue
		}
		raw, err := os.ReadFile(s.artifactPath(inst.SHA256, nar.ExtensionApp))
		if err != nil {
			t.Fatal(err)
		}
		value, err := nar.DecodeCanonical(raw)
		if err != nil {
			t.Fatal(err)
		}
		window := value.(map[string]any)["app"].(map[string]any)["windows"].([]any)[0].(map[string]any)
		window["controller"] = "controller.main"
		if raw, err = nar.EncodeCanonical(value); err != nil {
			t.Fatal(err)
		}
		inst.SHA256 = hashHex(raw)
		inst.Components[0].SHA256 = inst.SHA256
		if err := os.WriteFile(s.artifactPath(inst.SHA256, nar.ExtensionApp), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.saveState(context.Background(), state); err != nil {
		t.Fatal(err)
	}
}

func TestOutdatedPackageDoesNotBlockOtherAppsAndCanBeReplaced(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"com.example.old", "com.example.current"} {
		if _, err := s.InstallArtifact(id+".napp", encodeArtifact(t, testApp(id))); err != nil {
			t.Fatal(err)
		}
	}
	outdate(t, s, "com.example.old")

	apps, err := s.AppComponents(true)
	if err != nil || len(apps) != 1 || apps[0].Component.ID != "com.example.current" {
		t.Fatalf("catalog with an outdated package: %v %v", apps, err)
	}
	if err := s.VerifyRuntimeIntegrity(); err != nil {
		t.Fatalf("outdated package reported as damaged: %v", err)
	}
	if _, _, err := s.NativeImageInventory(); err != nil {
		t.Fatal(err)
	}
	old, found, err := s.Get("com.example.old")
	if err != nil || !found || old.Status != "broken" || old.Error == "" {
		t.Fatalf("outdated package not reported: %+v %v", old, err)
	}
	if _, err := s.InstallArtifact("new.napp", encodeArtifact(t, testApp("com.example.old"))); err != nil {
		t.Fatalf("outdated package cannot be replaced: %v", err)
	}
	if _, err := s.AppComponent("com.example.old", true); err != nil {
		t.Fatal(err)
	}
}
