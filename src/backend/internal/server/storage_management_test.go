package server

import "context"

import (
	"nelvi/internal/store"
	"testing"
)

func TestStorageManagementUsesActiveOrganizationAndRevocation(t *testing.T) {
	s, db, admin := fileTestServer(t)
	other, err := db.CreateOrganization(context.Background(), "Storage other", "storage-other-test")
	if err != nil {
		t.Fatal(err)
	}
	sourceResult := dispatchFileTest(t, s, admin, "storage.sources.save", map[string]any{"name": "Team SMB", "provider": "smb", "endpoint": "smb.example.invalid"})
	if !sourceResult.OK {
		t.Fatalf("create source: %+v", sourceResult.Error)
	}
	src := sourceResult.Result.(store.StorageSource)
	if src.OrganizationID != admin.OrganizationID {
		t.Fatal("source escaped session organization")
	}
	denied := dispatchFileTest(t, s, admin, "storage.sources.save", map[string]any{"name": "Other SMB", "provider": "smb", "organizationId": other.ID})
	if denied.OK {
		t.Fatal("client-controlled organization was accepted")
	}
	result := dispatchFileTest(t, s, admin, "storage.assignments.create", map[string]any{"principalId": admin.OrganizationID, "targetId": src.ID, "mode": "read"})
	if !result.OK {
		t.Fatalf("assignment: %+v", result.Error)
	}
	grant := result.Result.(store.StorageAssignment)
	user, err := db.CreateUser(context.Background(), "storage-reader", "Storage Reader", "user", "StorageReader123!")
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.SetOrganizationAssignment(context.Background(), admin.OrganizationID, user.ID, "member", nil)
	if err != nil {
		t.Fatal(err)
	}
	member, ok := mustContextualUserRead(t, db, user.ID, admin.OrganizationID)
	if !ok {
		t.Fatal("missing member context")
	}
	assigned := dispatchFileTest(t, s, member, "storage.accessible.list", map[string]any{"userId": admin.ID, "organizationId": other.ID})
	if !assigned.OK {
		t.Fatalf("member access: %+v", assigned.Error)
	}
	visible := assigned.Result.(map[string]any)["items"].([]map[string]any)
	if len(visible) != 1 || visible[0]["id"] != src.ID || visible[0]["readOnly"] != true || visible[0]["available"] != false {
		t.Fatalf("leak or incorrect capabilities: %#v", visible)
	}
	if _, ok = visible[0]["credentialSecretId"]; ok {
		t.Fatal("credential reference leaked")
	}
	if list := dispatchFileTest(t, s, member, "storage.sources.list", map[string]any{}); list.OK {
		t.Fatal("non-admin read admin source configuration")
	}
	revoke := dispatchFileTest(t, s, admin, "storage.assignments.revoke", map[string]any{"id": grant.ID})
	if !revoke.OK {
		t.Fatalf("revoke: %+v", revoke.Error)
	}
	again := dispatchFileTest(t, s, member, "storage.accessible.list", nil)
	if !again.OK || len(again.Result.(map[string]any)["items"].([]map[string]any)) != 0 {
		t.Fatal("revocation not applied")
	}
}
