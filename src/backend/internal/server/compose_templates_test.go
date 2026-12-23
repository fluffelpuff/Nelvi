package server

import "context"

import (
	"nelvi/internal/store"
	"testing"
)

func TestComposeButtonTemplateAPIRequiresManagedSiteAndStrictTypes(t *testing.T) {
	srv, repo, admin := fileTestServer(t)
	org, err := repo.CreateOrganization(context.Background(), "Styles", "styles")
	if err != nil {
		t.Fatal(err)
	}
	admin, _ = mustContextualUserRead(t, repo, admin.ID, org.ID)
	site, err := repo.CreateComposeSite(context.Background(), org.ID, "Site", "site")
	if err != nil {
		t.Fatal(err)
	}
	visitor, err := repo.CreateUser(context.Background(), "visitor-templates", "Read only", "user", "SomePass12345!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SetOrganizationAssignment(context.Background(), org.ID, visitor.ID, "member", nil); err != nil {
		t.Fatal(err)
	}
	readonly, ok := mustContextualUserRead(t, repo, visitor.ID, org.ID)
	if !ok {
		t.Fatal("visitor context missing")
	}
	primary := store.DefaultComposeButtonPrimary()
	primary.Background = "#dDAA30"
	params := map[string]any{"siteId": site.ID, "expectedRevision": site.Revision, "templates": map[string]any{"buttonPrimary": primary}}
	denied := dispatchComposeTest(t, srv, readonly, "compose.sites.templates.update", params)
	if denied.OK {
		t.Fatal("read-only member modified global design")
	}
	attack := map[string]any{"siteId": site.ID, "expectedRevision": site.Revision, "templates": map[string]any{"buttonPrimary": map[string]any{"background": "#ffffff", "foreground": "#000000", "radius": 10, "paddingX": 20, "paddingY": 10, "fontWeight": 600, "hover": "subtle", "style": "position:fixed"}}}
	result := dispatchComposeTest(t, srv, admin, "compose.sites.templates.update", attack)
	if result.OK {
		t.Fatal("unknown CSS field accepted")
	}
	result = dispatchComposeTest(t, srv, admin, "compose.sites.templates.update", params)
	if !result.OK {
		t.Fatalf("authorized template update failed: %+v", result.Error)
	}
	updated := result.Result.(store.ComposeSite)
	if updated.Revision != site.Revision+1 || updated.Templates.ButtonPrimary == nil || updated.Templates.ButtonPrimary.Background != "#ddaa30" {
		t.Fatalf("template update response %+v", updated)
	}
	result = dispatchComposeTest(t, srv, admin, "compose.sites.templates.update", params)
	if result.OK {
		t.Fatal("stale CAS revision accepted")
	}
}
