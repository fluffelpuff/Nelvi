package store

import "context"

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestComposeTemplateRegistryScopesAndPublishedHistory(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, _ := s.CreateOrganization(context.Background(), "Templates", "templates")
	other, _ := s.CreateOrganization(context.Background(), "Different", "different")
	site, err := s.CreateComposeSite(context.Background(), org.ID, "Homepage", "homepage")
	if err != nil {
		t.Fatal(err)
	}
	pageDoc := `{"version":3,"nodes":[{"type":"section","children":[{"type":"heading","text":"Hello","level":1,"template":"heading.sale"},{"type":"button","template":"button.sale","label":"Learn","href":"/"}]}]}`
	if _, err = s.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Home", json.RawMessage(pageDoc)); err != nil {
		t.Fatal(err)
	}
	if _, err = s.BindComposeDomain(context.Background(), org.ID, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	// An unpublished or missing variant must not be silently rendered as system style.
	if _, err = s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision); !errors.Is(err, ErrComposeInvalid) {
		t.Fatalf("missing registry allowed: %v", err)
	}
	orgTemplate := ComposeTemplates{Registry: map[string]ComposeTemplateDefinition{
		"heading.sale": {Kind: "heading", Extends: "heading.hero"},
		"button.sale":  {Kind: "button", Extends: "button.primary"},
	}}
	if _, err = s.UpdateComposeTemplateLibrary(context.Background(), other.ID, "", orgTemplate, 1); err != nil {
		t.Fatal(err)
	}
	if _, err = s.UpdateComposeTemplateLibrary(context.Background(), org.ID, "", orgTemplate, 1); err != nil {
		t.Fatal(err)
	}
	project, err := s.CreateComposeTemplateProject(context.Background(), org.ID, "Website-Projekt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.AssignComposeSiteProject(context.Background(), other.ID, site.ID, project.ProjectID, site.Revision); !errors.Is(err, ErrComposeNotFound) {
		t.Fatalf("cross-tenant assignment: %v", err)
	}
	updated, err := s.AssignComposeSiteProject(context.Background(), org.ID, site.ID, project.ProjectID, site.Revision)
	if err != nil {
		t.Fatal(err)
	}
	projectButton := DefaultComposeButtonPrimary()
	projectButton.Background = "#ab12cd"
	projectTemplates := ComposeTemplates{Registry: map[string]ComposeTemplateDefinition{"button.sale": {Kind: "button", Extends: "button.primary", Button: &projectButton}}}
	p1, err := s.UpdateComposeTemplateLibrary(context.Background(), org.ID, project.ProjectID, projectTemplates, project.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.UpdateComposeTemplateLibrary(context.Background(), org.ID, project.ProjectID, projectTemplates, project.Revision); !errors.Is(err, ErrComposeConflict) {
		t.Fatalf("stale project write: %v", err)
	}
	if _, err = s.UpdateComposeTemplateLibrary(context.Background(), other.ID, project.ProjectID, projectTemplates, p1.Revision); !errors.Is(err, ErrComposeNotFound) {
		t.Fatalf("cross-tenant project write: %v", err)
	}
	pub1, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, updated.Revision)
	if err != nil {
		t.Fatal(err)
	}
	public1 := activeComposeTemplates(t, s)
	if public1.Registry["button.sale"].Button.Background != "#ab12cd" {
		t.Fatalf("project inheritance missing: %+v", public1)
	}
	if public1.Registry["heading.sale"].Preset != "hero" {
		t.Fatalf("transitive org template missing: %+v", public1)
	}
	// Website level wins, without changing the organization's or project's templates.
	siteButton := DefaultComposeButtonPrimary()
	siteButton.Background = "#001122"
	own := ComposeTemplates{Registry: map[string]ComposeTemplateDefinition{"button.sale": {Kind: "button", Extends: "button.primary", Button: &siteButton}}}
	updated, err = s.UpdateComposeSiteTemplates(context.Background(), org.ID, site.ID, own, updated.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if activeComposeTemplates(t, s).Registry["button.sale"].Button.Background != "#ab12cd" {
		t.Fatal("unpublished draft changed live snapshot")
	}
	pub2, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, updated.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if activeComposeTemplates(t, s).Registry["button.sale"].Button.Background != "#001122" {
		t.Fatal("site override not published")
	}
	pub2.Templates.Registry["button.sale"] = ComposeTemplateDefinition{Kind: "button", Preset: "secondary"}
	if activeComposeTemplates(t, s).Registry["button.sale"].Button.Background != "#001122" {
		t.Fatal("caller mutated publication")
	}
	if _, err = s.RestoreComposePublication(context.Background(), org.ID, site.ID, pub1.Revision, pub2.Revision); err != nil {
		t.Fatal(err)
	}
	if activeComposeTemplates(t, s).Registry["button.sale"].Button.Background != "#ab12cd" {
		t.Fatal("rollback did not preserve project style")
	}
}

func TestComposeTemplateRegistryRejectsCyclesAndUnsafePayload(t *testing.T) {
	bad := []ComposeTemplates{
		{Registry: map[string]ComposeTemplateDefinition{"button.sale": {Kind: "button", Extends: "button.sale"}}},
		{Registry: map[string]ComposeTemplateDefinition{"button.a": {Kind: "button", Extends: "button.b"}, "button.b": {Kind: "button", Extends: "button.a"}}},
		{Registry: map[string]ComposeTemplateDefinition{"button.a": {Kind: "button", Extends: "text.body"}}},
		{Registry: map[string]ComposeTemplateDefinition{"button.a": {Kind: "button", Extends: "button.not-present"}}},
		{Registry: map[string]ComposeTemplateDefinition{"button.css": {Kind: "button", Preset: "position:absolute"}}},
		{Registry: map[string]ComposeTemplateDefinition{"button.foo<script>": {Kind: "button", Preset: "primary"}}},
		{Registry: map[string]ComposeTemplateDefinition{"text.bad": {Kind: "text", Button: ptrComposeDefault()}}},
	}
	for i, variant := range bad {
		if _, err := resolveComposeTemplates(variant); !errors.Is(err, ErrComposeInvalid) {
			t.Fatalf("bad variant %d accepted: %v", i, err)
		}
	}
	good, err := resolveComposeTemplates(ComposeTemplates{Registry: map[string]ComposeTemplateDefinition{
		"button.sale": {Kind: "button", Extends: "button.primary"},
		"heading.big": {Kind: "heading", Preset: "hero"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if good.Registry["button.sale"].Button.Background != "#2459b5" || good.Registry["heading.big"].Preset != "hero" {
		t.Fatalf("incorrect resolved defaults: %+v", good)
	}
}

func TestComposeTemplateRevisionsRestorableAndScoped(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, _ := s.CreateOrganization(context.Background(), "History Org", "history-org")
	another, _ := s.CreateOrganization(context.Background(), "History Other", "history-other")
	site, _ := s.CreateComposeSite(context.Background(), org.ID, "Homepage", "homepage")
	v1 := ComposeTemplates{Registry: map[string]ComposeTemplateDefinition{"button.a": {Kind: "button", Extends: "button.primary"}}}
	saved, err := s.UpdateComposeSiteTemplates(context.Background(), org.ID, site.ID, v1, site.Revision)
	if err != nil {
		t.Fatal(err)
	}
	v2 := ComposeTemplates{Registry: map[string]ComposeTemplateDefinition{"button.b": {Kind: "button", Extends: "button.primary"}}}
	saved, err = s.UpdateComposeSiteTemplates(context.Background(), org.ID, site.ID, v2, saved.Revision)
	if err != nil {
		t.Fatal(err)
	}
	versions, err := s.ListComposeTemplateRevisions(context.Background(), org.ID, "", site.ID)
	if err != nil || len(versions) != 2 {
		t.Fatalf("history: %+v %v", versions, err)
	}
	if _, err = s.ListComposeTemplateRevisions(context.Background(), another.ID, "", site.ID); !errors.Is(err, ErrComposeNotFound) {
		t.Fatalf("cross tenant history: %v", err)
	}
	if _, err = s.RestoreComposeTemplateRevision(context.Background(), org.ID, "", site.ID, versions[0].Revision, saved.Revision-1); !errors.Is(err, ErrComposeConflict) {
		t.Fatalf("stale history restore: %v", err)
	}
	restoredAny, err := s.RestoreComposeTemplateRevision(context.Background(), org.ID, "", site.ID, versions[0].Revision, saved.Revision)
	if err != nil {
		t.Fatal(err)
	}
	restored := restoredAny.(ComposeSite)
	if restored.Revision != saved.Revision+1 || restored.Templates.Registry["button.a"].Kind != "button" {
		t.Fatalf("restore lost version: %+v", restored)
	}
	versions, err = s.ListComposeTemplateRevisions(context.Background(), org.ID, "", site.ID)
	if err != nil || len(versions) != 3 || versions[2].Revision != restored.Revision {
		t.Fatalf("new restore revision missing: %+v %v", versions, err)
	}
	versions[0].Templates.Registry["button.a"] = ComposeTemplateDefinition{Kind: "text", Preset: "muted"}
	stable, _ := s.ListComposeTemplateRevisions(context.Background(), org.ID, "", site.ID)
	if stable[0].Templates.Registry["button.a"].Kind != "button" {
		t.Fatal("revision aliased out of store")
	}
}
