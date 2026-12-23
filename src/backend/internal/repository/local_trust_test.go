package repository

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalPublisherConsentAndRevocation(t *testing.T) {
	svc, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	raw, entry := makeSignedApp(t, "Publisher", "local-key", priv)
	digest := sha256.Sum256(raw)
	fp := sha256.Sum256(pub)
	sha, fingerprint := hex.EncodeToString(digest[:]), hex.EncodeToString(fp[:])
	before := len(svc.Sources())
	p, err := svc.PreviewLocalPublisher(raw)
	if err != nil || p.Status != "confirmation-required" || p.Fingerprint != fingerprint || p.Publisher != "Publisher" || p.KeyID != "local-key" {
		t.Fatal(p, err)
	}
	if _, _, err = svc.NativePublisherTrust(raw, ""); err == nil {
		t.Fatal("preview trusted the key")
	}
	if err = svc.ConfirmLocalPublisher(raw, strings.Repeat("a", 64), fingerprint); !errors.Is(err, ErrLocalPublisherConfirmation) {
		t.Fatal(err)
	}
	if err = svc.ConfirmLocalPublisher(raw, sha, strings.Repeat("b", 64)); !errors.Is(err, ErrLocalPublisherConfirmation) {
		t.Fatal(err)
	}
	if err = svc.ConfirmLocalPublisher(raw, sha, fingerprint); err != nil {
		t.Fatal(err)
	}
	if len(svc.Sources()) != before || len(svc.LocalPublisherSource().TrustedKeys) != 1 {
		t.Fatal("a repository was created or trust missing")
	}
	svc, err = New(filepath.Dir(svc.path))
	if err != nil {
		t.Fatal(err)
	}
	key, scope, err := svc.NativePublisherTrust(raw, "")
	if err != nil || scope != LocalPublisherScope || key.Fingerprint != fingerprint || !svc.NativePublisherKeyCurrent(scope, key.Publisher, key.Fingerprint) {
		t.Fatal(key, scope, err)
	}
	// Local consent must not establish catalog trust.
	remote, err := svc.Add("remote", "https://example.org/index.json")
	if err != nil {
		t.Fatal(err)
	}
	entry.RepositoryID = remote.ID
	if svc.VerifyArtifact(entry, raw) == nil {
		t.Fatal("local consent leaked into remote trust")
	}
	if _, _, err = svc.NativePublisherTrust(raw, remote.ID); err == nil {
		t.Fatal("local consent leaked into remote image trust")
	}
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	collision, _ := makeSignedApp(t, "Publisher", "local-key", other)
	p, err = svc.PreviewLocalPublisher(collision)
	if err != nil || p.Status != "blocked" {
		t.Fatal(p, err)
	}
	bad := append([]byte(nil), raw...)
	bad[len(bad)-1] ^= 1
	if _, err = svc.PreviewLocalPublisher(bad); err == nil {
		t.Fatal("tampered artifact accepted")
	}
	if _, err = svc.UntrustKey(LocalPublisherScope, "Publisher", "local-key"); err != nil {
		t.Fatal(err)
	}
	svc, err = New(filepath.Dir(svc.path))
	if err != nil {
		t.Fatal(err)
	}
	if svc.NativePublisherKeyCurrent(scope, key.Publisher, key.Fingerprint) || len(svc.LocalPublisherSource().TrustedKeys) != 0 {
		t.Fatal("revoked local trust survived")
	}
	if err = svc.ConfirmLocalPublisher(raw, sha, fingerprint); !errors.Is(err, ErrLocalPublisherRejected) {
		t.Fatal("revoked key reapproved", err)
	}
	alias, _ := makeSignedApp(t, "Another publisher", "another-key", priv)
	p, err = svc.PreviewLocalPublisher(alias)
	if err != nil || p.Status != "blocked" {
		t.Fatal("revoked fingerprint bypassed", p, err)
	}
}

func TestLocalPublisherRejectsRepositoryCollisionAndRevocation(t *testing.T) {
	svc, _ := New(t.TempDir())
	source, _ := svc.Add("remote", "https://example.org/index.json")
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := svc.TrustKey(source.ID, "Publisher", "key", hex.EncodeToString(pub)); err != nil {
		t.Fatal(err)
	}
	raw, _ := makeSignedApp(t, "Publisher", "key", other)
	p, err := svc.PreviewLocalPublisher(raw)
	if err != nil || p.Status != "blocked" {
		t.Fatal(p, err)
	}
	raw, _ = makeSignedApp(t, "Publisher", "key", priv)
	p, err = svc.PreviewLocalPublisher(raw)
	if err != nil || p.Status != "trusted" {
		t.Fatal(p, err)
	}
	if _, err = svc.UntrustKey(source.ID, "Publisher", "key"); err != nil {
		t.Fatal(err)
	}
	p, err = svc.PreviewLocalPublisher(raw)
	if err != nil || p.Status != "blocked" {
		t.Fatal(p, err)
	}
}
