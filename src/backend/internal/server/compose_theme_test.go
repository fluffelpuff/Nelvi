package server

import "context"

import (
	"nelvi/internal/store"
	"testing"
)

func TestComposeThemeAPIRequiresScopedWriteAndRevision(t *testing.T) {
	srv, repo, admin := fileTestServer(t)
	org, _ := repo.CreateOrganization(context.Background(), "Design org", "theme-org")
	admin, _ = mustContextualUserRead(t, repo, admin.ID, org.ID)
	site, _ := repo.CreateComposeSite(context.Background(), org.ID, "Home", "home")
	theme := store.ComposeTheme{Background: "#101820", Surface: "#ffffff", Text: "#eeeeee", Accent: "#3273ff", Font: "mono", Spacing: "compact"}
	call := func(user store.PublicUser, revision uint64) bool {
		t.Helper()
		result := dispatchComposeTest(t, srv, user, "compose.sites.theme.update", map[string]any{"siteId": site.ID, "expectedRevision": revision, "theme": theme})
		return result.OK
	}
	if !call(admin, site.Revision) {
		t.Fatal("admin could not save design")
	}
	if call(admin, site.Revision) {
		t.Fatal("stale revision accepted")
	}
	viewer, _ := repo.CreateUser(context.Background(), "theme-viewer", "Theme Viewer", "user", "SomePass12345!")
	repo.SetOrganizationAssignment(context.Background(), org.ID, viewer.ID, "member", nil)
	ctx, _ := mustContextualUserRead(t, repo, viewer.ID, org.ID)
	if call(ctx, site.Revision+1) {
		t.Fatal("viewer could mutate theme")
	}
	other, _ := repo.CreateOrganization(context.Background(), "Elsewhere", "other-theme")
	outsider, _ := repo.CreateUser(context.Background(), "theme-outsider", "Outsider", "user", "SomePass12345!")
	repo.SetOrganizationAssignment(context.Background(), other.ID, outsider.ID, "admin", nil)
	ctx, _ = mustContextualUserRead(t, repo, outsider.ID, other.ID)
	if call(ctx, site.Revision+1) {
		t.Fatal("foreign admin could mutate theme")
	}
}
