package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestComposePublicationsImmutableAndFailClosed(t *testing.T) {
	dir := t.TempDir()
	s, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, err := s.CreateOrganization(context.Background(), "Website owner", "owner")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateOrganization(context.Background(), "Other owner", "other")
	if err != nil {
		t.Fatal(err)
	}
	site, err := s.CreateComposeSite(context.Background(), org.ID, "My Website", "website")
	if err != nil {
		t.Fatal(err)
	}
	draft := json.RawMessage(`{"version":3,"nodes":[{"type":"heading","template":"heading.hero","level":1,"text":"Initial"},{"type":"button","template":"button.primary","label":"Open","href":"/about"}]}`)
	home, err := s.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Start", draft)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CreateComposePage(context.Background(), org.ID, site.ID, "/about", "About", json.RawMessage(`{"version":3,"nodes":[{"type":"text","template":"text.body","text":"Safe text"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	domain, err := s.BindComposeDomain(context.Background(), org.ID, site.ID, "localhost:4300")
	if err != nil {
		t.Fatal(err)
	}
	if domain.Status != "verified" {
		t.Fatalf("local domain not verified: %+v", domain)
	}
	if _, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/"); ok {
		t.Fatal("draft leaked before publication")
	}
	if _, err = s.BuildComposePublication(context.Background(), other.ID, site.ID, site.Revision); !errors.Is(err, ErrComposeNotFound) {
		t.Fatalf("cross-tenant publication: %v", err)
	}
	if _, err = s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision+1); !errors.Is(err, ErrComposeConflict) {
		t.Fatalf("stale publication: %v", err)
	}
	pub, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if pub.Revision != 1 || len(pub.Pages) != 2 {
		t.Fatalf("unexpected snapshot: %+v", pub)
	}
	// Published pages are from the snapshot, not writable draft objects.
	updated, err := s.UpdateComposePage(context.Background(), org.ID, site.ID, home.ID, "Start", json.RawMessage(`{"version":3,"nodes":[{"type":"heading","template":"heading.hero","level":1,"text":"New draft"}]}`), home.Revision)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := mustS1fPublicComposePageByHost(t, s, "LOCALHOST:4300", "/")
	if !ok || got.Document.Nodes[0].Text != "Initial" {
		t.Fatalf("draft exposed after edit: %+v", got)
	}
	got.Document.Nodes[0].Text = "tampered"
	if got2, _ := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/"); got2.Document.Nodes[0].Text != "Initial" {
		t.Fatal("public snapshot aliasing")
	}
	if _, ok = mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/draft"); ok {
		t.Fatal("unknown path resolved")
	}
	if _, ok = mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/../about"); ok {
		t.Fatal("path traversal resolved")
	}
	if _, ok = mustS1fPublicComposePageByHost(t, s, "other.example.test", "/"); ok {
		t.Fatal("unverified host resolved")
	}
	// Restart must preserve exactly the immutable published bytes.
	reopened, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	persisted, ok := mustS1fPublicComposePageByHost(t, reopened, "localhost:4300", "/")
	if !ok || persisted.Document.Nodes[0].Text != "Initial" {
		t.Fatalf("publication persistence: %+v", persisted)
	}
	if _, err = reopened.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	changed, ok := mustS1fPublicComposePageByHost(t, reopened, "localhost:4300", "/")
	if !ok || changed.Document.Nodes[0].Text != "New draft" {
		t.Fatalf("republish failed: %+v", changed)
	}
	if err := reopened.mu.AcquireRead(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(reopened.data.ComposePublications) != 2 || reopened.data.ComposePublications[0].Active || !reopened.data.ComposePublications[1].Active {
		t.Fatalf("history not retained or active pointer incorrect: %+v", reopened.data.ComposePublications)
	}
	reopened.mu.RUnlock()
	// Archival removes domain access as well as publication snapshots.
	if _, err = reopened.UpdateComposeSite(context.Background(), org.ID, site.ID, "", site.Revision, true); err != nil {
		t.Fatal(err)
	}
	if _, ok = mustS1fPublicComposePageByHost(t, reopened, "localhost:4300", "/"); ok {
		t.Fatal("archived site published")
	}
	_ = updated
}
func TestComposePublicationRejectsExecutableAndMalformedDocuments(t *testing.T) {
	for _, raw := range []string{
		`{"version":3,"nodes":[{"type":"html","text":"<script>alert(1)</script>"}]}`,
		`{"version":3,"nodes":[{"type":"button","template":"button.primary","label":"Run","href":"javascript:alert(1)"}]}`,
		`{"version":3,"nodes":[{"type":"button","template":"button.primary","label":"Unsafe","href":"//evil.test/"}]}`,
		`{"version":3,"nodes":[{"type":"button","template":"button.primary","label":"Redirect","href":"https://user@evil.test/"}]}`,
		`{"version":3,"nodes":[{"type":"heading","template":"heading.section","text":"Oops","level":7}]}`,
		`{"version":3,"nodes":[],"script":"alert(1)"}`,
		`{"version":0,"nodes":[]}`,
		`{"version":3,"nodes":[{"type":"text","template":"text.body","text":"hello","css":"color:red"}]}`,
	} {
		if _, err := parseComposeDocument(json.RawMessage(raw)); !errors.Is(err, ErrComposeInvalid) {
			t.Errorf("dangerous doc accepted: %s", raw)
		}
	}
	if _, err := parseComposeDocument(json.RawMessage(`{"version":3,"nodes":[{"type":"button","template":"button.primary","label":"Good","href":"https://example.com/path"}]}`)); err != nil {
		t.Fatal(err)
	}
}
