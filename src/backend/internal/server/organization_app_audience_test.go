package server

import (
	ctxpkg "context"
	"encoding/json"
	"strings"
	"testing"

	"nelvi/internal/config"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

func TestOrganizationAppAudienceCatalogAndAppContext(t *testing.T) {
	dataStore := testStore(t)
	bundleRoot := writeRuntimeBundle(t)
	s, err := newTestServer(t, config.Config{BundleDir: bundleRoot, EventReplayCapacity: 32}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	installRuntimeApp(t, s)
	allowRuntimeBundle(t, dataStore)
	u1, _ := dataStore.CreateUser(ctxpkg.Background(), "audience-unrestricted", "First", "user", "Password123!")
	u2, _ := dataStore.CreateUser(ctxpkg.Background(), "audience-restricted", "Second", "user", "Password123!")
	c1, _ := mustContextualUserRead(t, dataStore, u1.ID, store.DefaultOrganizationID)
	c2, _ := mustContextualUserRead(t, dataStore, u2.ID, store.DefaultOrganizationID)
	hasApp := func(u store.PublicUser) bool {
		catalog, err := s.appCatalog(ctxpkg.Background(), u)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(catalog)
		return strings.Contains(string(raw), `"id":"example.runtime.app"`)
	}
	if !hasApp(c1) || !hasApp(c2) {
		t.Fatal("legacy audience unexpectedly restricted")
	}
	if _, err = dataStore.SetOrganizationBundleAudience(ctxpkg.Background(), store.DefaultOrganizationID, "example.runtime.app", "selected", []string{u1.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if !hasApp(c1) || hasApp(c2) {
		t.Fatal("catalog ignored audience")
	}
	req := protocol.Request{ID: "app-auth", Method: "entities.query", Params: json.RawMessage(`{"type":"example.runtime.item"}`), Context: &protocol.ClientContext{AppID: "example.runtime.app", WindowID: "win"}}
	denied := s.authorizeAppContext(ctxpkg.Background(), req, c2)
	if denied == nil || denied.Error == nil || denied.Error.Code != "APP_ORGANIZATION_DENIED" {
		t.Fatalf("ungranted user allowed app context: %#v", denied)
	}
	if denied = s.authorizeAppContext(ctxpkg.Background(), req, c1); denied != nil {
		t.Fatalf("granted user denied app context: %#v", denied)
	}
	admin, _ := mustContextualUserRead(t, dataStore, mustListUsers(t, dataStore)[0].ID, store.DefaultOrganizationID)
	if !hasApp(admin) {
		t.Fatal("technical admin unable to administer restricted installation")
	}
}

func TestOrganizationAudienceMethodScopes(t *testing.T) {
	s, dataStore, admin := fileTestServer(t)
	if _, err := dataStore.AssignOrganizationBundle(ctxpkg.Background(), store.DefaultOrganizationID, "aud-inst", "test-bundle", true); err != nil {
		t.Fatal(err)
	}
	result := dispatchOrganizationTest(t, s, admin, "organizations.bundles.audience.set", map[string]any{"installationId": "aud-inst", "audienceMode": "selected"})
	if !result.OK {
		t.Fatalf("admin cannot restrict audience: %+v", result.Error)
	}
	viewer, err := dataStore.CreateUser(ctxpkg.Background(), "audience-viewer", "Audience Viewer", "user", "Password123!")
	if err != nil {
		t.Fatal(err)
	}
	context, _ := mustContextualUserRead(t, dataStore, viewer.ID, store.DefaultOrganizationID)
	result = dispatchOrganizationTest(t, s, context, "organizations.bundles.audience.set", map[string]any{"installationId": "aud-inst", "audienceMode": "all"})
	if result.OK || result.Error == nil || result.Error.Code != "PERMISSION_DENIED" {
		t.Fatalf("member changed audience: %+v", result)
	}
}

func TestOrganizationBundleTargetIsScopedToHomeSubtree(t *testing.T) {
	s, dataStore, _ := fileTestServer(t)
	parent, _ := dataStore.CreateOrganization(ctxpkg.Background(), "Scope A", "scope-a-apps")
	child, _ := dataStore.CreateOrganizationUnder(ctxpkg.Background(), "Scope A Child", "scope-a-apps-child", parent.ID)
	sibling, _ := dataStore.CreateOrganization(ctxpkg.Background(), "Scope B", "scope-b-apps")
	manager, err := dataStore.CreateUser(ctxpkg.Background(), "scope-app-manager", "Scope Manager", "user", "Password123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = dataStore.SetOrganizationAssignment(ctxpkg.Background(), parent.ID, manager.ID, "admin", nil); err != nil {
		t.Fatal(err)
	}
	context, ok := mustContextualUserRead(t, dataStore, manager.ID, parent.ID)
	if !ok {
		t.Fatal("missing manager context")
	}
	if _, err = dataStore.AssignOrganizationBundle(ctxpkg.Background(), child.ID, "child-install", "app-child", true); err != nil {
		t.Fatal(err)
	}
	granted := dispatchOrganizationTest(t, s, context, "organizations.bundles.audience.set", map[string]any{"organizationId": child.ID, "installationId": "child-install", "audienceMode": "selected", "allowedUserIds": []string{manager.ID}})
	if !granted.OK {
		t.Fatalf("parent admin cannot manage child bundle: %+v", granted.Error)
	}
	read := dispatchOrganizationTest(t, s, context, "organizations.bundles.list", map[string]any{"organizationId": child.ID})
	if !read.OK {
		t.Fatalf("parent admin cannot list child bundle: %+v", read.Error)
	}
	for _, method := range []string{"organizations.bundles.list", "organizations.bundles.audience.set", "organizations.bundles.unassign"} {
		params := map[string]any{"organizationId": sibling.ID}
		if method != "organizations.bundles.list" {
			params["installationId"] = "child-install"
		}
		if method == "organizations.bundles.audience.set" {
			params["audienceMode"] = "all"
		}
		result := dispatchOrganizationTest(t, s, context, method, params)
		if result.OK || result.Error == nil || result.Error.Code != "PERMISSION_DENIED" {
			t.Fatalf("%s crossed organization subtree: %s %+v", method, result.Error.Code, result.Error)
		}
	}
}
