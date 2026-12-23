package store

import "context"

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestComposeChromeNavigationPublishingRollbackAndIsolation(t *testing.T) {
	dir := t.TempDir()
	s, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, _ := s.CreateOrganization(context.Background(), "Nav Owner", "nav-owner")
	other, _ := s.CreateOrganization(context.Background(), "Nav Other", "nav-other")
	site, err := s.CreateComposeSite(context.Background(), org.ID, "Original", "original")
	if err != nil {
		t.Fatal(err)
	}
	doc := json.RawMessage(`{"version":3,"nodes":[{"type":"text","template":"text.body","text":"safe"}]}`)
	if _, err = s.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Start", doc); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateComposePage(context.Background(), org.ID, site.ID, "/team", "Team", doc); err != nil {
		t.Fatal(err)
	}
	if _, err = s.BindComposeDomain(context.Background(), org.ID, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	before, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision, 0)
	if err != nil {
		t.Fatal(err)
	}
	old, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if !ok || len(old.Navigation) != 2 {
		t.Fatalf("legacy auto navigation %+v", old)
	}
	chrome := ComposeSiteChrome{Brand: "Example Brand", Footer: "Made by Example", NavigationMode: "custom", Links: []ComposePublicNavigation{{Path: "/team", Title: "Our Team"}, {Path: "/", Title: "Home"}}}
	if _, err = s.UpdateComposeSiteChrome(context.Background(), other.ID, site.ID, chrome, site.Revision); !errors.Is(err, ErrComposeNotFound) {
		t.Fatalf("cross org: %v", err)
	}
	for _, bad := range []ComposeSiteChrome{
		{NavigationMode: "custom", Links: []ComposePublicNavigation{{Path: "//evil.com", Title: "External"}}},
		{NavigationMode: "custom", Links: []ComposePublicNavigation{{Path: "/", Title: "One"}, {Path: "/", Title: "Duplicate"}}},
		{NavigationMode: "auto", Links: []ComposePublicNavigation{{Path: "/", Title: "Forbidden"}}},
		{NavigationMode: "custom", Brand: "<script>\n", Links: []ComposePublicNavigation{{Path: "/", Title: "Home"}}},
	} {
		if _, err = s.UpdateComposeSiteChrome(context.Background(), org.ID, site.ID, bad, site.Revision); !errors.Is(err, ErrComposeInvalid) {
			t.Fatalf("invalid chrome accepted: %+v %v", bad, err)
		}
	}
	edited, err := s.UpdateComposeSiteChrome(context.Background(), org.ID, site.ID, chrome, site.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.UpdateComposeSiteChrome(context.Background(), org.ID, site.ID, chrome, site.Revision); !errors.Is(err, ErrComposeConflict) {
		t.Fatalf("stale save accepted: %v", err)
	}
	if again, _ := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/"); len(again.Navigation) != 2 || again.Chrome.Brand != "" {
		t.Fatalf("draft leaked: %+v", again)
	}
	pub, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, edited.Revision, before.Revision)
	if err != nil {
		t.Fatal(err)
	}
	result, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if !ok || result.Chrome.Brand != "Example Brand" || result.Chrome.Footer != "Made by Example" || result.Navigation[0].Path != "/team" || result.Navigation[0].Title != "Our Team" || result.Navigation[1].Path != "/" {
		t.Fatalf("bad navigation: %+v", result)
	}
	result.Navigation[0].Title = "corrupted"
	result.Chrome.Links[0].Title = "corrupted"
	again, _ := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if again.Navigation[0].Title != "Our Team" || again.Chrome.Links[0].Title != "Our Team" {
		t.Fatal("publication aliasing")
	}
	invalid := ComposeSiteChrome{NavigationMode: "custom", Links: []ComposePublicNavigation{{Path: "/missing", Title: "Missing"}}}
	badSite, err := s.UpdateComposeSiteChrome(context.Background(), org.ID, site.ID, invalid, edited.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.BuildComposePublication(context.Background(), org.ID, site.ID, badSite.Revision, pub.Revision); !errors.Is(err, ErrComposeInvalid) {
		t.Fatalf("missing page not rejected: %v", err)
	}
	unchanged, _ := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if unchanged.Navigation[0].Title != "Our Team" {
		t.Fatal("failed publish changed live site")
	}
	reopened, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	persisted, _ := mustS1fPublicComposePageByHost(t, reopened, "localhost:4300", "/")
	if persisted.Chrome.Brand != "Example Brand" {
		t.Fatal("chrome was not persisted")
	}
	_, err = reopened.RestoreComposePublication(context.Background(), org.ID, site.ID, before.Revision, pub.Revision)
	if err != nil {
		t.Fatal(err)
	}
	restored, _ := mustS1fPublicComposePageByHost(t, reopened, "localhost:4300", "/")
	if restored.Chrome.Brand != "" || len(restored.Navigation) != 2 || restored.Navigation[0].Path != "/" {
		t.Fatalf("rollback changed: %+v", restored)
	}
}
