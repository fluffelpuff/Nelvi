package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"testing"

	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/narstore"
)

func TestTrustedNativeAPKDeclarations(t *testing.T) {
	s, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), EventReplayCapacity: 32}, testStore(t))
	if err != nil {
		t.Fatal(err)
	}
	source, err := s.repositories.Add("Native", "https://example.org/index.json")
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	doc := nar.NewDocument(nar.FormatApp, "org.example.apk", "1.0.0", "APK")
	doc.Metadata.Publisher = "Publisher"
	doc.Permissions = []string{doc.ID + ".launch", "nelvi.runtime.use"}
	doc.App = &nar.AppSpec{Type: nar.AppTypeNativeLinux, Native: &nar.NativeAppSpec{CPUMilli: 500, MemoryMiB: 512, PIDs: 128, Network: "none", Persistence: "none"}, NativeInstall: &nar.NativeInstallSpec{BaseContract: nar.NativeRuntimeContractV2, Distribution: "alpine:3.22", Repositories: []string{"main"}, Packages: []string{"busybox"}, Launcher: []string{"/usr/bin/example"}}, Targets: []string{"workspace"}, LaunchPermission: doc.Permissions[0], Windows: []nar.WindowDefinition{{ID: "main", Title: "APK", Initial: true}}}
	if err = nar.Sign(doc, priv, "key"); err != nil {
		t.Fatal(err)
	}
	raw, err := nar.Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := narstore.InspectArtifact("native.napp", raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = s.trustedNativeAPKDeclarations(preview, raw, source.ID); err == nil {
		t.Fatal("untrusted publisher accepted")
	}
	if _, err = s.repositories.TrustKey(source.ID, "Publisher", "key", hex.EncodeToString(pub)); err != nil {
		t.Fatal(err)
	}
	declarations, _, scope, err := s.trustedNativeAPKDeclarations(preview, raw, source.ID)
	if err != nil || scope != source.ID || len(declarations) != 1 || declarations[0].ArtifactSHA256 != preview.SHA256 {
		t.Fatal(declarations, scope, err)
	}
	preview.NativeInstallDeclarations[0].Install.Packages[0] = "different"
	if _, _, _, err = s.trustedNativeAPKDeclarations(preview, raw, source.ID); err == nil {
		t.Fatal("unsigned changed declaration accepted")
	}
	preview, err = narstore.InspectArtifact("native.napp", raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.repositories.UntrustKey(source.ID, "Publisher", "key"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = s.trustedNativeAPKDeclarations(preview, raw, source.ID); err == nil {
		t.Fatal("revoked trust accepted")
	}
}
