package store

import "context"

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestComposeRC12111SEOPublicationAndMediaIsolation(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	owner, err := s.CreateOrganization(context.Background(), "Author", "author")
	if err != nil {
		t.Fatal(err)
	}
	outsider, err := s.CreateOrganization(context.Background(), "Other", "other")
	if err != nil {
		t.Fatal(err)
	}
	site, err := s.CreateComposeSite(context.Background(), owner.ID, "Website", "website")
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.CreateComposePage(context.Background(), owner.ID, site.ID, "/", "Start", json.RawMessage(`{"version":3,"nodes":[{"type":"heading","template":"heading.hero","text":"Hello","level":1}]}`))
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.BindComposeDomain(context.Background(), owner.ID, site.ID, "localhost:4300")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.UpdateComposePageSEO(context.Background(), outsider.ID, site.ID, page.ID, ComposeSEO{Title: "Cross tenant"}, page.Revision); !errors.Is(err, ErrComposeNotFound) {
		t.Fatalf("cross-tenant SEO: %v", err)
	}
	if _, err = s.UpdateComposePageSEO(context.Background(), owner.ID, site.ID, page.ID, ComposeSEO{Title: "<script>\n"}, page.Revision); !errors.Is(err, ErrComposeInvalid) {
		t.Fatalf("invalid SEO: %v", err)
	}
	initial, err := s.BuildComposePublication(context.Background(), owner.ID, site.ID, site.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if initial.Pages[0].SEO.Title != "" {
		t.Fatal("unexpected initial metadata")
	}
	seo := ComposeSEO{Title: "Custom Page Title", Description: "A concise page summary", NoIndex: true}
	updated, err := s.UpdateComposePageSEO(context.Background(), owner.ID, site.ID, page.ID, seo, page.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Revision != page.Revision+1 {
		t.Fatal("SEO update must create revision")
	}
	if _, err = s.UpdateComposePageSEO(context.Background(), owner.ID, site.ID, page.ID, seo, page.Revision); !errors.Is(err, ErrComposeConflict) {
		t.Fatalf("stale SEO write: %v", err)
	}
	rev := mustS1fListComposePageRevisions(t, s, owner.ID, site.ID, page.ID)
	if len(rev) != 2 || rev[0].SEO.Title != "" || rev[1].SEO.Title != seo.Title {
		t.Fatalf("revisions not isolated: %+v", rev)
	}
	old, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if !ok || old.SEO.Title != "" {
		t.Fatalf("SEO draft leaked into public snapshot: %+v", old)
	}
	next, err := s.BuildComposePublication(context.Background(), owner.ID, site.ID, site.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if next.Pages[0].SEO != seo {
		t.Fatalf("SEO missing from new publication: %+v", next.Pages[0].SEO)
	}
	published, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if !ok || published.SEO != seo {
		t.Fatalf("bad public SEO: %+v", published.SEO)
	}
	valid := []ComposeMediaAsset{{URL: "https://assets.example.test/hero.png", Label: "Hero", Alt: "A skyline"}}
	if _, err = s.UpdateComposeMediaCatalog(context.Background(), outsider.ID, site.ID, valid, site.Revision); !errors.Is(err, ErrComposeNotFound) {
		t.Fatalf("cross tenant media: %v", err)
	}
	for _, bad := range [][]ComposeMediaAsset{{{URL: "http://assets.example.test/a", Label: "A"}}, {{URL: "https://user:secret@assets.example.test/a", Label: "A"}}, {{URL: "https://assets.example.test/a#x", Label: "A"}}, {{URL: "https:///invalid", Label: "A"}}} {
		if _, err = s.UpdateComposeMediaCatalog(context.Background(), owner.ID, site.ID, bad, site.Revision); !errors.Is(err, ErrComposeInvalid) {
			t.Fatalf("accepted invalid media %v (%v)", bad, err)
		}
	}
	changed, err := s.UpdateComposeMediaCatalog(context.Background(), owner.ID, site.ID, valid, site.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.UpdateComposeMediaCatalog(context.Background(), owner.ID, site.ID, nil, site.Revision); !errors.Is(err, ErrComposeConflict) {
		t.Fatalf("stale media write: %v", err)
	}
	changed.Media[0].Label = "tampered"
	fetched, ok := mustS1fComposeSiteByID(t, s, site.ID)
	if !ok || len(fetched.Media) != 1 || fetched.Media[0].Label != "Hero" {
		t.Fatalf("mutable media alias: %+v", fetched.Media)
	}
	if doc, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/"); !ok || doc.SEO != seo {
		t.Fatal("media catalog must not alter public snapshot")
	}
}
