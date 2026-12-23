package server

import "context"

import (
	"nelvi/internal/store"
	"testing"
)

func TestComposeScopedTemplateMethodsAreTenantGuarded(t *testing.T) {
	srv, repo, admin := fileTestServer(t)
	org, _ := repo.CreateOrganization(context.Background(), "Design Org", "design-org")
	other, _ := repo.CreateOrganization(context.Background(), "Other Design Org", "other-design-org")
	admin, _ = mustContextualUserRead(t, repo, admin.ID, org.ID)
	site, err := repo.CreateComposeSite(context.Background(), org.ID, "Homepage", "home")
	if err != nil {
		t.Fatal(err)
	}
	member, err := repo.CreateUser(context.Background(), "member-registry", "Design Reader", "user", "SomePass12345!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = repo.SetOrganizationAssignment(context.Background(), org.ID, member.ID, "member", nil); err != nil {
		t.Fatal(err)
	}
	readonly, ok := mustContextualUserRead(t, repo, member.ID, org.ID)
	if !ok {
		t.Fatal("member context missing")
	}
	create := map[string]any{"organizationId": org.ID, "name": "Landingpages"}
	if got := dispatchComposeTest(t, srv, readonly, "compose.templates.projects.create", create); got.OK {
		t.Fatal("read-only member can create project")
	}
	result := dispatchComposeTest(t, srv, admin, "compose.templates.projects.create", create)
	if !result.OK {
		t.Fatalf("create project denied: %+v", result.Error)
	}
	project := result.Result.(store.ComposeTemplateLibrary)
	if project.OrganizationID != org.ID || project.ProjectID == "" {
		t.Fatal("project scope inconsistent")
	}
	if got := dispatchComposeTest(t, srv, admin, "compose.sites.project.assign", map[string]any{"siteId": site.ID, "projectId": project.ProjectID, "expectedRevision": site.Revision}); !got.OK {
		t.Fatalf("assign project denied: %+v", got.Error)
	}
	if got := dispatchComposeTest(t, srv, admin, "compose.templates.libraries.list", map[string]any{"organizationId": other.ID}); got.OK {
		t.Fatal("other organization libraries exposed without session switch")
	}
	if got := dispatchComposeTest(t, srv, readonly, "compose.templates.libraries.list", map[string]any{"organizationId": other.ID}); got.OK {
		t.Fatal("member read another tenant's libraries")
	}
	payload := map[string]any{"organizationId": org.ID, "projectId": project.ProjectID, "expectedRevision": project.Revision, "templates": map[string]any{"registry": map[string]any{"button.aktion": map[string]any{"kind": "button", "extends": "button.primary"}}}}
	if got := dispatchComposeTest(t, srv, readonly, "compose.templates.libraries.update", payload); got.OK {
		t.Fatal("member modified library")
	}
	if got := dispatchComposeTest(t, srv, admin, "compose.templates.libraries.update", payload); !got.OK {
		t.Fatalf("admin variant update failed: %+v", got.Error)
	}
	// Reject unknown attribute names even when nested several levels deep.
	payload["expectedRevision"] = float64(project.Revision + 1)
	payload["templates"] = map[string]any{"registry": map[string]any{"button.aktion": map[string]any{"kind": "button", "extends": "button.primary", "css": "position:fixed"}}}
	if got := dispatchComposeTest(t, srv, admin, "compose.templates.libraries.update", payload); got.OK {
		t.Fatal("CSS smuggled into template definition")
	}
	if got := dispatchComposeTest(t, srv, admin, "compose.sites.templates.resolve", map[string]any{"siteId": site.ID}); !got.OK {
		t.Fatalf("resolve after project update denied: %+v", got.Error)
	}
}
