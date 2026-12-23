package server

import "context"

import (
	"nelvi/internal/store"
	"testing"
)

func TestComposeChromeAPIRequiresManageAndCAS(t *testing.T) {
	srv, repo, admin := fileTestServer(t)
	org, _ := repo.CreateOrganization(context.Background(), "Chrome org", "chrome-org")
	admin, _ = mustContextualUserRead(t, repo, admin.ID, org.ID)
	site, _ := repo.CreateComposeSite(context.Background(), org.ID, "Home", "home")
	chrome := store.ComposeSiteChrome{Brand: "Brand", Footer: "Contact", NavigationMode: "custom", Links: []store.ComposePublicNavigation{{Path: "/", Title: "Home"}}}
	call := func(user store.PublicUser, rev uint64) bool {
		result := dispatchComposeTest(t, srv, user, "compose.sites.chrome.update", map[string]any{"siteId": site.ID, "expectedRevision": rev, "chrome": chrome})
		return result.OK
	}
	if !call(admin, site.Revision) {
		t.Fatal("admin denied")
	}
	if call(admin, site.Revision) {
		t.Fatal("stale write accepted")
	}
	viewer, _ := repo.CreateUser(context.Background(), "chrome-viewer", "Chrome Viewer", "user", "SomePass12345!")
	repo.SetOrganizationAssignment(context.Background(), org.ID, viewer.ID, "member", nil)
	user, _ := mustContextualUserRead(t, repo, viewer.ID, org.ID)
	if call(user, site.Revision+1) {
		t.Fatal("read-only user mutated site")
	}
	other, _ := repo.CreateOrganization(context.Background(), "Another", "chrome-another")
	outsider, _ := repo.CreateUser(context.Background(), "chrome-outsider", "Chrome Outsider", "user", "SomePass12345!")
	repo.SetOrganizationAssignment(context.Background(), other.ID, outsider.ID, "admin", nil)
	user, _ = mustContextualUserRead(t, repo, outsider.ID, other.ID)
	if call(user, site.Revision+1) {
		t.Fatal("other org mutated site")
	}
}
