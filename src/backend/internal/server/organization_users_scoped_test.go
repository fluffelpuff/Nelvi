package server

import "context"

import (
	"nelvi/internal/store"
	"testing"
)

func TestOrganizationUsersScopedToActiveOrganization(t *testing.T) {
	s, dataStore, _ := fileTestServer(t)
	parent, err := dataStore.CreateOrganization(context.Background(), "Tenant A", "tenant-a-scoped-users")
	if err != nil {
		t.Fatal(err)
	}
	child, err := dataStore.CreateOrganizationUnder(context.Background(), "Tenant A Child", "tenant-a-child-scoped-users", parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	sibling, err := dataStore.CreateOrganization(context.Background(), "Tenant B", "tenant-b-scoped-users")
	if err != nil {
		t.Fatal(err)
	}
	admin := createScopedPlatformAdmin(t, dataStore, parent.ID, "scoped-tenant-admin-identity")
	created := dispatchAuthenticatedIdentityTest(t, s, dataStore, admin, "organizations.users.create", map[string]any{"username": "tenant-local-user", "password": "SomePassword123!", "organizationRole": "member"})
	if !created.OK {
		t.Fatalf("create failed: %+v", created.Error)
	}
	local, ok, readErr27 := dataStore.UserByUsername(context.Background(), "tenant-local-user")
	if readErr27 != nil {
		t.Fatal(readErr27)
	}
	if !ok {
		t.Fatal("user not created")
	}
	assignment, _ := mustOrganizationAssignmentRead(t, dataStore, local.ID)
	if assignment.OrganizationID != parent.ID {
		t.Fatalf("user is not local: %#v", assignment)
	}
	for _, target := range []string{child.ID, sibling.ID} {
		result := dispatchAuthenticatedIdentityTest(t, s, dataStore, admin, "organizations.users.create", map[string]any{"username": "cross-org-" + target, "password": "SomePassword123!", "organizationId": target})
		if result.OK {
			t.Fatalf("cross-org creation allowed: %s", target)
		}
	}
	childUser, err := dataStore.CreateUserInOrganization(context.Background(), "scoped-child-user", "Child user", "user", "SomePassword123!", nil, child.ID, "member", nil)
	if err != nil {
		t.Fatal(err)
	}
	list := dispatchAuthenticatedIdentityTest(t, s, dataStore, admin, "organizations.users.list", map[string]any{})
	if !list.OK {
		t.Fatalf("list: %+v", list.Error)
	}
	page, ok := list.Result.(listPage[store.PublicUser])
	if !ok {
		t.Fatalf("unexpected page %#v", list.Result)
	}
	foundLocal := false
	for _, u := range page.Items {
		if u.ID == local.ID {
			foundLocal = true
		}
		if u.ID == childUser.ID {
			t.Fatalf("child user leaked into local list: %+v", u)
		}
	}
	if !foundLocal {
		t.Fatal("active user was not listed")
	}
	for _, method := range []string{"organizations.users.update", "organizations.users.password", "organizations.users.delete", "organizations.users.assignment.update"} {
		result := dispatchAuthenticatedIdentityTest(t, s, dataStore, admin, method, map[string]any{"id": childUser.ID, "displayName": "Invalid", "password": "SomePassword123!", "organizationRole": "admin"})
		if result.OK {
			t.Fatalf("cross-organization method %s allowed", method)
		}
	}
	for _, params := range []map[string]any{
		{"username": "privileged-local", "password": "SomePassword123!", "role": "admin"},
		{"username": "privileged-group-local", "password": "SomePassword123!", "groupIds": []string{"nelvi-administrators"}},
	} {
		result := dispatchAuthenticatedIdentityTest(t, s, dataStore, admin, "organizations.users.create", params)
		if result.OK {
			t.Fatalf("global privilege escalation allowed for %+v", params)
		}
	}
	changed := dispatchAuthenticatedIdentityTest(t, s, dataStore, admin, "organizations.users.update", map[string]any{"id": local.ID, "displayName": "Changed", "role": "admin", "enabled": true})
	if changed.OK {
		t.Fatal("global role escalation accepted")
	}
	updated := dispatchAuthenticatedIdentityTest(t, s, dataStore, admin, "organizations.users.update", map[string]any{"id": local.ID, "displayName": "Updated Local User", "enabled": true})
	if !updated.OK {
		t.Fatalf("ordinary local update failed: %+v", updated.Error)
	}
	changedUser, _, identityErr := dataStore.UserByID(context.Background(), local.ID)
	if identityErr != nil {
		t.Fatal(identityErr)
	}
	if changedUser.DisplayName != "Updated Local User" {
		t.Fatalf("update lost: %#v", changedUser)
	}
}
