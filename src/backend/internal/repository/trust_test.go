package repository

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nelvi/internal/nar"
)

func makeSignedApp(t *testing.T, publisher, keyID string, priv ed25519.PrivateKey) ([]byte, Entry) {
	t.Helper()
	d := nar.NewDocument(nar.FormatApp, "org.example.notes", "1.0.0", "Notes")
	d.Metadata.Publisher = publisher
	d.Resources = []nar.Resource{nar.NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	d.App = &nar.AppSpec{Windows: []nar.WindowDefinition{{ID: "main", Title: "Notes", UI: "ui.main", Initial: true, Width: 800, Height: 600}}}
	if priv != nil {
		if err := nar.Sign(d, priv, keyID); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := nar.Encode(d)
	if err != nil {
		t.Fatal(err)
	}
	return raw, Entry{ID: d.ID, Version: d.Version, Kind: "app", Publisher: publisher}
}

func TestPublisherVerificationAndRotation(t *testing.T) {
	svc, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	src, err := svc.Add("external", "https://example.org/index.json")
	if err != nil {
		t.Fatal(err)
	}
	if src.TrustMode != TrustRequired {
		t.Fatalf("new repository not strict: %s", src.TrustMode)
	}
	pub1, private1, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw, entry := makeSignedApp(t, "Nelvi Team", "nelvi-2026", private1)
	entry.RepositoryID = src.ID
	if err := svc.VerifyArtifact(entry, raw); err == nil || !strings.Contains(err.Error(), "no trusted") {
		t.Fatalf("untrusted self-signature accepted: %v", err)
	}
	if _, err = svc.TrustKey(src.ID, "Nelvi Team", "nelvi-2026", hex.EncodeToString(pub1)); err != nil {
		t.Fatal(err)
	}
	if err := svc.VerifyArtifact(entry, raw); err != nil {
		t.Fatalf("trusted signature rejected: %v", err)
	}
	if _, err = svc.TrustKey(src.ID, "Nelvi Team", "nelvi-2026", hex.EncodeToString(pub1)); err != nil {
		t.Fatal(err)
	}
	pub2, private2, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.TrustKey(src.ID, "Nelvi Team", "nelvi-2026", hex.EncodeToString(pub2)); err == nil {
		t.Fatal("silent key substitution accepted")
	}
	raw2, entry2 := makeSignedApp(t, "Nelvi Team", "nelvi-2027", private2)
	entry2.RepositoryID = src.ID
	if err := svc.VerifyArtifact(entry2, raw2); err == nil {
		t.Fatal("untrusted rotated key accepted")
	}
	if _, err = svc.TrustKey(src.ID, "Nelvi Team", "nelvi-2027", hex.EncodeToString(pub2)); err != nil {
		t.Fatal(err)
	}
	if err := svc.VerifyArtifact(entry2, raw2); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.UntrustKey(src.ID, "Nelvi Team", "nelvi-2026"); err != nil {
		t.Fatal(err)
	}
	if err := svc.VerifyArtifact(entry, raw); err == nil {
		t.Fatal("revoked key accepted")
	}
	if err := svc.VerifyArtifact(entry2, raw2); err != nil {
		t.Fatal("rotation broke new key", err)
	}
	reloaded, err := New(filepath.Dir(svc.path))
	if err != nil {
		t.Fatal(err)
	}
	if err := reloaded.VerifyArtifact(entry2, raw2); err != nil {
		t.Fatalf("trusted key not persisted: %v", err)
	}
}

func TestUnsignedInvalidPublisherAndLegacy(t *testing.T) {
	svc, _ := New(t.TempDir())
	src, _ := svc.Add("external", "https://example.org/index.json")
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	raw, entry := makeSignedApp(t, "Example", "release-1", priv)
	entry.RepositoryID = src.ID
	unsigned, _ := makeSignedApp(t, "Example", "", nil)
	if err := svc.VerifyArtifact(entry, unsigned); err == nil {
		t.Fatal("unsigned strict artifact accepted")
	}
	if _, err := svc.TrustKey(src.ID, "Example", "release-1", hex.EncodeToString(pub)); err != nil {
		t.Fatal(err)
	}
	if err := svc.VerifyArtifact(entry, unsigned); err == nil {
		t.Fatal("unsigned artifact accepted even with pin")
	}
	other := entry
	other.Publisher = "Someone Else"
	if err := svc.VerifyArtifact(other, raw); err == nil {
		t.Fatal("publisher mismatch accepted")
	}
	mutated := append([]byte(nil), raw...)
	mutated[len(mutated)-1] ^= 1
	if err := svc.VerifyArtifact(entry, mutated); err == nil {
		t.Fatal("tampered artifact accepted")
	}
	if _, err := svc.SetTrustMode(src.ID, TrustLegacy); err != nil {
		t.Fatal(err)
	}
	// Legacy mode is not an override for a pinned publisher.
	if err := svc.VerifyArtifact(entry, unsigned); err == nil {
		t.Fatal("legacy bypassed a pinned publisher")
	}
	unsignedOther, legacy := makeSignedApp(t, "Other", "", nil)
	legacy.RepositoryID = src.ID
	if err := svc.VerifyArtifact(legacy, unsignedOther); err != nil {
		t.Fatal("legacy compatibility failed", err)
	}
	if _, err := svc.SetTrustMode(src.ID, "disabled"); err == nil {
		t.Fatal("invalid trust policy accepted")
	}
}

func TestLegacyMigrationPreservesOldSources(t *testing.T) {
	dir := t.TempDir()
	old := map[string]any{"version": 1, "sources": []map[string]any{{"id": "old", "name": "Old", "provider": "http-index", "url": "https://example.org/index.json", "enabled": true}}, "cached": map[string]any{}}
	raw, _ := json.Marshal(old)
	if err := os.WriteFile(filepath.Join(dir, "repositories.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	svc, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range svc.Sources() {
		if src.ID == "old" && src.TrustMode != TrustLegacy {
			t.Fatalf("migration changed policy: %q", src.TrustMode)
		}
	}
}

func TestNativePublisherTrustStrict(t *testing.T) {
	svc, _ := New(t.TempDir())
	source, _ := svc.Add("external", "https://example.org/index.json")
	other, _ := svc.Add("other", "https://example.net/index.json")
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	raw, _ := makeSignedApp(t, "Publisher", "native-1", priv)
	if _, _, err := svc.NativePublisherTrust(raw, source.ID); err == nil {
		t.Fatal("self signature trusted")
	}
	if _, err := svc.TrustKey(source.ID, "Publisher", "native-1", hex.EncodeToString(pub)); err != nil {
		t.Fatal(err)
	}
	key, repo, err := svc.NativePublisherTrust(raw, source.ID)
	if err != nil || repo != source.ID || !svc.NativePublisherKeyCurrent(repo, key.Publisher, key.Fingerprint) {
		t.Fatal("trusted publisher rejected", err)
	}
	if _, _, err = svc.NativePublisherTrust(raw, other.ID); err == nil {
		t.Fatal("cross-repository trust accepted")
	}
	if _, _, err = svc.NativePublisherTrust(raw, ""); err != nil {
		t.Fatal("trusted file rejected", err)
	}
	if _, err = svc.SetTrustMode(source.ID, TrustLegacy); err != nil {
		t.Fatal(err)
	}
	if _, _, err = svc.NativePublisherTrust(raw, source.ID); err == nil || svc.NativePublisherKeyCurrent(repo, key.Publisher, key.Fingerprint) {
		t.Fatal("legacy trust accepted")
	}
}
