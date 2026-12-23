package server

import "context"

import (
	"testing"

	"nelvi/internal/protocol"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/store"
)

func createScopedPlatformAdmin(t *testing.T, dataStore *store.Store, organizationID, username string) store.PublicUser {
	t.Helper()
	created, err := dataStore.CreateUser(context.Background(), username, username, "admin", "ScopedAdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.SetOrganizationAssignment(context.Background(), organizationID, created.ID, "admin", nil); err != nil {
		t.Fatal(err)
	}
	contextual, ok := mustContextualUserRead(t, dataStore, created.ID, organizationID)
	if !ok {
		t.Fatal("scoped platform admin context missing")
	}
	return contextual
}

func TestPlatformAdminRoleDoesNotBypassOrganizationTree(t *testing.T) {
	s, dataStore, _ := fileTestServer(t)
	orgA, _ := dataStore.CreateOrganization(context.Background(), "Scope A", "scope-a")
	childA, _ := dataStore.CreateOrganizationUnder(context.Background(), "Scope A Child", "scope-a-child", orgA.ID)
	orgB, _ := dataStore.CreateOrganization(context.Background(), "Scope B", "scope-b")
	scopedAdmin := createScopedPlatformAdmin(t, dataStore, orgA.ID, "scope-platform-admin")

	sibling, err := dataStore.CreateUser(context.Background(), "scope-sibling", "Scope Sibling", "user", "SiblingPass123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.SetOrganizationAssignment(context.Background(), orgB.ID, sibling.ID, "member", nil); err != nil {
		t.Fatal(err)
	}

	response := dispatchAuthenticatedIdentityTest(t, s, dataStore, scopedAdmin, "organizations.list", map[string]any{})
	if !response.OK {
		t.Fatalf("organizations.list failed: %#v", response.Error)
	}
	payload, ok := response.Result.(map[string]any)
	if !ok {
		t.Fatalf("unexpected organizations.list payload: %#v", response.Result)
	}
	items, ok := payload["items"].([]store.Organization)
	if !ok {
		t.Fatalf("unexpected organization items: %#v", payload["items"])
	}
	seen := map[string]bool{}
	for _, item := range items {
		seen[item.ID] = true
	}
	if !seen[orgA.ID] || !seen[childA.ID] {
		t.Fatalf("own subtree missing from organization list: %#v", seen)
	}
	if seen[orgB.ID] || seen[store.DefaultOrganizationID] {
		t.Fatalf("sibling or parent leaked into organization list: %#v", seen)
	}

	deniedPath := dispatchAuthenticatedIdentityTest(t, s, dataStore, scopedAdmin, "organizations.path", map[string]any{"id": orgB.ID})
	if deniedPath.OK || deniedPath.Error == nil || deniedPath.Error.Code != "PERMISSION_DENIED" {
		t.Fatalf("sibling path was not denied: %#v", deniedPath)
	}

	usersResponse := dispatchAuthenticatedIdentityTest(t, s, dataStore, scopedAdmin, "users.list", map[string]any{})
	if !usersResponse.OK {
		t.Fatalf("users.list failed: %#v", usersResponse.Error)
	}
	page, ok := usersResponse.Result.(listPage[store.PublicUser])
	if !ok {
		t.Fatalf("unexpected users.list result: %#v", usersResponse.Result)
	}
	for _, item := range page.Items {
		if item.ID == sibling.ID {
			t.Fatalf("sibling user leaked into users.list: %#v", item)
		}
	}

	deniedUpdate := dispatchAuthenticatedIdentityTest(t, s, dataStore, scopedAdmin, "users.update", map[string]any{
		"id": sibling.ID, "displayName": "Should Not Change", "role": "user", "enabled": true, "groupIds": []string{"nelvi-users"},
	})
	if deniedUpdate.OK || deniedUpdate.Error == nil || deniedUpdate.Error.Code != "PERMISSION_DENIED" {
		t.Fatalf("sibling user update was not denied: %#v", deniedUpdate)
	}
}

func TestScopeHelpersRejectSiblingRuntimeAndSettingsTargets(t *testing.T) {
	s, dataStore, _ := fileTestServer(t)
	orgA, _ := dataStore.CreateOrganization(context.Background(), "Runtime A", "runtime-a")
	childA, _ := dataStore.CreateOrganizationUnder(context.Background(), "Runtime A Child", "runtime-a-child", orgA.ID)
	orgB, _ := dataStore.CreateOrganization(context.Background(), "Runtime B", "runtime-b")
	scopedAdmin := createScopedPlatformAdmin(t, dataStore, orgA.ID, "runtime-scope-admin")

	sessions := []runtimeprovider.Session{
		{ID: "a", OrganizationID: orgA.ID, UserID: scopedAdmin.ID},
		{ID: "child", OrganizationID: childA.ID, UserID: scopedAdmin.ID},
		{ID: "b", OrganizationID: orgB.ID, UserID: "other"},
	}
	filtered := mustRuntimeSessionsRead(t, s, scopedAdmin, sessions)
	if len(filtered) != 2 {
		t.Fatalf("runtime scope filter returned %d sessions: %#v", len(filtered), filtered)
	}
	for _, item := range filtered {
		if item.OrganizationID == orgB.ID {
			t.Fatalf("sibling runtime session leaked: %#v", item)
		}
	}

	request := protocol.Request{ID: "settings-scope", Method: "settings.get"}
	if _, _, err := s.resolveSettingOwner(request, scopedAdmin, store.SettingScopeOrganization, childA.ID); err != nil {
		t.Fatalf("descendant organization setting unexpectedly denied: %v", err)
	}
	if _, _, err := s.resolveSettingOwner(request, scopedAdmin, store.SettingScopeOrganization, orgB.ID); err == nil {
		t.Fatal("sibling organization setting scope unexpectedly allowed")
	}
}

func TestRuntimeStatusForScopedPlatformAdminUsesActiveOrganization(t *testing.T) {
	s, dataStore, _ := fileTestServer(t)
	orgA, _ := dataStore.CreateOrganization(context.Background(), "Status A", "status-a")
	scopedAdmin := createScopedPlatformAdmin(t, dataStore, orgA.ID, "status-scope-admin")

	status := mustRuntimeStatusRead(t, s, scopedAdmin)
	if got, _ := status["organizationId"].(string); got != orgA.ID {
		t.Fatalf("runtime status organization=%q want %q", got, orgA.ID)
	}
	if _, ok := status["connections"]; ok {
		t.Fatal("tenant-scoped runtime status leaked global connection count")
	}
}
