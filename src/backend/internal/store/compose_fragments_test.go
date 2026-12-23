package store

import "context"

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestComposeReusableFragmentsPublicationAndRollback(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, _ := s.CreateOrganization(context.Background(), "Fragments", "fragments")
	other, _ := s.CreateOrganization(context.Background(), "Other", "other")
	site, _ := s.CreateComposeSite(context.Background(), org.ID, "Portfolio", "portfolio")
	otherSite, _ := s.CreateComposeSite(context.Background(), other.ID, "Elsewhere", "elsewhere")
	raw := json.RawMessage(`{"version":3,"nodes":[{"type":"fragment","fragment":"fragment.hero","overrides":{"0.text":"Individueller Titel","2.label":"Loslegen"}},{"type":"fragment","fragment":"fragment.sale"}]}`)
	if _, err = s.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Home", raw); err != nil {
		t.Fatal(err)
	}
	if _, err = s.BindComposeDomain(context.Background(), org.ID, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision); !errors.Is(err, ErrComposeInvalid) {
		t.Fatalf("missing fragment allowed: %v", err)
	}
	custom := ComposeFragmentDefinition{Name: "Sales", Root: ComposeNode{Type: "section", Template: "section.wide", Children: []ComposeNode{{Type: "heading", Text: "Shared A", Level: 2}}}}
	library := ComposeTemplates{Fragments: map[string]ComposeFragmentDefinition{"fragment.sale": custom}}
	if _, err = s.UpdateComposeTemplateLibrary(context.Background(), org.ID, "", library, 1); err != nil {
		t.Fatal(err)
	}
	if _, err = s.UpdateComposeTemplateLibrary(context.Background(), other.ID, "", ComposeTemplates{Fragments: map[string]ComposeFragmentDefinition{"fragment.private": custom}}, 1); err != nil {
		t.Fatal(err)
	}
	resolved, err := s.ResolveComposeSiteTemplates(context.Background(), org.ID, site.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := resolved.Fragments["fragment.private"]; ok {
		t.Fatal("cross-org fragment leaked")
	}
	pub1, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision)
	if err != nil {
		t.Fatal(err)
	}
	page, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if !ok {
		t.Fatal("missing publication")
	}
	if len(activeComposeTemplates(t, s).Fragments) != 0 {
		t.Fatal("fragment library in the publication")
	}
	if page.Document.Nodes[0].Type != "section" || page.Document.Nodes[0].Children[0].Text != "Individueller Titel" || page.Document.Nodes[0].Children[2].Label != "Loslegen" {
		t.Fatalf("overrides missing: %+v", page.Document.Nodes[0])
	}
	if page.Document.Nodes[1].Children[0].Text != "Shared A" {
		t.Fatal("custom fragment not expanded")
	}
	// A new organization revision never changes the active snapshot.
	custom.Root.Children[0].Text = "Shared B"
	_, err = s.UpdateComposeTemplateLibrary(context.Background(), org.ID, "", ComposeTemplates{Fragments: map[string]ComposeFragmentDefinition{"fragment.sale": custom}}, 2)
	if err != nil {
		t.Fatal(err)
	}
	same, _ := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if same.Document.Nodes[1].Children[0].Text != "Shared A" {
		t.Fatal("published snapshot mutated")
	}
	pub2, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision)
	if err != nil {
		t.Fatal(err)
	}
	newPage, _ := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if newPage.Document.Nodes[1].Children[0].Text != "Shared B" {
		t.Fatal("republish did not update linked fragment")
	}
	newPage.Document.Nodes[1].Children[0].Text = "mutated"
	again, _ := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if again.Document.Nodes[1].Children[0].Text != "Shared B" {
		t.Fatal("public caller changed fragment")
	}
	if _, err = s.RestoreComposePublication(context.Background(), org.ID, site.ID, pub1.Revision, pub2.Revision); err != nil {
		t.Fatal(err)
	}
	rollback, _ := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if rollback.Document.Nodes[1].Children[0].Text != "Shared A" {
		t.Fatal("rollback did not restore exact snapshot")
	}
	if _, err = s.ResolveComposeSiteTemplates(context.Background(), other.ID, site.ID); !errors.Is(err, ErrComposeNotFound) {
		t.Fatal("cross-tenant resolve")
	}
	if _, err = s.AssignComposeSiteProject(context.Background(), org.ID, otherSite.ID, "", 1); !errors.Is(err, ErrComposeNotFound) {
		t.Fatal("cross-tenant association")
	}
}

func TestComposeFragmentSafetyAndFailedPublishPreservesActive(t *testing.T) {
	raw := ComposeFragmentDefinition{Name: "X", Root: ComposeNode{Type: "section", Children: []ComposeNode{{Type: "text", Text: "safe"}}}}
	for name, fragment := range map[string]ComposeFragmentDefinition{
		"bad identifier":  raw,
		"fragment.iframe": {Root: ComposeNode{Type: "section", Children: []ComposeNode{{Type: "iframe"}}}},
		"fragment.app":    {Root: ComposeNode{Type: "section", Children: []ComposeNode{{Type: "app", Template: "app.inline", AppID: "com.example.app", Display: "inline"}}}},
		"fragment.state":  {Root: ComposeNode{Type: "section", Children: []ComposeNode{{Type: "text", Text: "x", StateKey: "private"}}}},
		"fragment.ref":    {Root: ComposeNode{Type: "section", Children: []ComposeNode{{Type: "fragment", Fragment: "fragment.hero"}}}},
	} {
		if _, err := normalizeComposeTemplates(ComposeTemplates{Fragments: map[string]ComposeFragmentDefinition{name: fragment}}); !errors.Is(err, ErrComposeInvalid) {
			t.Fatalf("unsafe fragment %s accepted: %v", name, err)
		}
	}
	base := &ComposeDocument{Version: 3, Nodes: []ComposeNode{{Type: "fragment", Fragment: "fragment.hero", Overrides: map[string]string{"2.href": "javascript:alert(1)"}}}}
	templates, _ := resolveComposeTemplates(ComposeTemplates{})
	if _, err := expandComposeFragments(base, templates); !errors.Is(err, ErrComposeInvalid) {
		t.Fatal("unsafe linked href accepted", err)
	}
	for _, ref := range []string{"fragment.none", "fragment.hero"} {
		invalid := &ComposeDocument{Version: 3, Nodes: []ComposeNode{{Type: "fragment", Fragment: ref, Overrides: map[string]string{"1.href": "/"}}}}
		if _, err := expandComposeFragments(invalid, templates); !errors.Is(err, ErrComposeInvalid) {
			t.Fatal("wrong or missing slot accepted", ref, err)
		}
	}
	s, _, _ := Open(t.TempDir(), "admin", "AdminPass123!")
	org, _ := s.CreateOrganization(context.Background(), "Safe", "safe")
	site, _ := s.CreateComposeSite(context.Background(), org.ID, "S", "s")
	page, _ := s.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Home", json.RawMessage(composeHomeDocument))
	_, _ = s.BindComposeDomain(context.Background(), org.ID, site.ID, "localhost:4300")
	pub, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision)
	if err != nil {
		t.Fatal(err)
	}
	replacement := json.RawMessage(strings.Replace(composeHomeDocument, `"type":"section"`, `"type":"fragment","fragment":"fragment.not-found"`, 1))
	// Use a proper reference document, instead of a poisoned section carrying extra fields.
	replacement = json.RawMessage(`{"version":3,"nodes":[{"type":"fragment","fragment":"fragment.not-found"}]}`)
	if _, err = s.UpdateComposePage(context.Background(), org.ID, site.ID, page.ID, "Home", replacement, page.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err = s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision); !errors.Is(err, ErrComposeInvalid) {
		t.Fatal("invalid publication accepted", err)
	}
	got, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if !ok || got.Document.Nodes[0].Children[0].Text != "Welcome" {
		t.Fatal("failed publish deactivated valid previous publication")
	}
	_ = pub
}
