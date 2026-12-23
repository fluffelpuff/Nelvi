package store

import "context"

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestComposeSiteButtonTemplateSnapshots(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, err := s.CreateOrganization(context.Background(), "Design org", "design-org")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateOrganization(context.Background(), "Other org", "other-org")
	if err != nil {
		t.Fatal(err)
	}
	site, err := s.CreateComposeSite(context.Background(), org.ID, "Website", "website")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/about"} {
		if _, err := s.CreateComposePage(context.Background(), org.ID, site.ID, path, "Page", json.RawMessage(composeHomeDocument)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.BindComposeDomain(context.Background(), org.ID, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	before, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if baseline := activeComposeTemplates(t, s); baseline.ButtonPrimary == nil || baseline.ButtonPrimary.Background != "#2459b5" {
		t.Fatalf("default primary template: %+v", baseline)
	}
	override := DefaultComposeButtonPrimary()
	override.Background = "#fDAa31"
	override.Foreground = "#101010"
	override.Radius = 18
	override.PaddingX = 30
	override.PaddingY = 15
	override.Hover = "strong"
	if _, err := s.UpdateComposeSiteTemplates(context.Background(), other.ID, site.ID, ComposeTemplates{ButtonPrimary: &override}, site.Revision); !errors.Is(err, ErrComposeNotFound) {
		t.Fatalf("cross-tenant write: %v", err)
	}
	for _, attack := range []ComposeButtonTemplate{{Background: "url(javascript:alert(1))", Foreground: "#ffffff", Radius: 1, PaddingX: 10, PaddingY: 10, FontWeight: 600, Hover: "subtle"}, {Background: "#ff0000", Foreground: "#fff", Radius: 1, PaddingX: 10, PaddingY: 10, FontWeight: 600, Hover: "subtle"}, {Background: "#ff0000", Foreground: "#ffffff", Radius: 900, PaddingX: 10, PaddingY: 10, FontWeight: 600, Hover: "subtle"}, {Background: "#ff0000", Foreground: "#ffffff", Radius: 5, PaddingX: 10, PaddingY: 10, FontWeight: 600, Hover: "eval"}} {
		if _, err := s.UpdateComposeSiteTemplates(context.Background(), org.ID, site.ID, ComposeTemplates{ButtonPrimary: &attack}, site.Revision); !errors.Is(err, ErrComposeInvalid) {
			t.Fatalf("unsafe input accepted: %v", err)
		}
	}
	updated, err := s.UpdateComposeSiteTemplates(context.Background(), org.ID, site.ID, ComposeTemplates{ButtonPrimary: &override}, site.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Revision != site.Revision+1 || updated.Templates.ButtonPrimary.Background != "#fdaa31" {
		t.Fatalf("revision/normalization: %+v", updated)
	}
	if _, err := s.UpdateComposeSiteTemplates(context.Background(), org.ID, site.ID, ComposeTemplates{}, site.Revision); !errors.Is(err, ErrComposeConflict) {
		t.Fatalf("stale template mutation: %v", err)
	}
	if activeComposeTemplates(t, s).ButtonPrimary.Background != "#2459b5" {
		t.Fatal("unpublished template leaked")
	}
	second, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, updated.Revision)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/about"} {
		if _, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", path); !ok {
			t.Fatalf("page %s is not public", path)
		}
	}
	if templates := activeComposeTemplates(t, s); templates.ButtonPrimary.Background != "#fdaa31" || templates.ButtonPrimary.Radius != 18 {
		t.Fatalf("site global override failed: %+v", templates)
	}
	// The returned publication must not alias the stored one.
	second.Templates.ButtonPrimary.Background = "#000000"
	if activeComposeTemplates(t, s).ButtonPrimary.Background != "#fdaa31" {
		t.Fatal("mutable snapshot")
	}
	reset, err := s.UpdateComposeSiteTemplates(context.Background(), org.ID, site.ID, ComposeTemplates{}, updated.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if reset.Templates.ButtonPrimary != nil {
		t.Fatal("empty override must return to system inheritance")
	}
	if _, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, reset.Revision); err != nil {
		t.Fatal(err)
	}
	if activeComposeTemplates(t, s).ButtonPrimary.Background != "#2459b5" {
		t.Fatal("reset not published")
	}
	restored, err := s.RestoreComposePublication(context.Background(), org.ID, site.ID, second.Revision, 3)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Revision != 4 {
		t.Fatalf("restore revision %d", restored.Revision)
	}
	if activeComposeTemplates(t, s).ButtonPrimary.Background != "#fdaa31" {
		t.Fatal("snapshot rollback lost site template")
	}
	_ = before
}
