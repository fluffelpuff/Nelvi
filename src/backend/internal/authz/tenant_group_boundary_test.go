package authz

import (
	ctxpkg "context"
	"testing"

	"nelvi/internal/store"
)

func TestPlatformAdministratorGroupCannotBecomeTenantGrant(t *testing.T) {
	db, _, err := store.Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	user, err := db.CreateUser(ctxpkg.Background(), "org-member-hardening", "Member", "user", "Password123!")
	if err != nil {
		t.Fatal(err)
	}
	// Even in the root tenant, the platform administrators group is not an
	// organization grant. Do not allow it in a persisted membership.
	assignment, err := db.SetOrganizationAssignment(ctxpkg.Background(), store.DefaultOrganizationID, user.ID, "member", []string{"nelvi-administrators"})
	if err != nil {
		t.Fatal(err)
	}
	if len(assignment.GroupIDs) != 0 {
		t.Fatalf("technical group assigned as organization membership: %#v", assignment.GroupIDs)
	}
	context, ok := mustContextualUserRead(t, db, user.ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("context missing")
	}
	context.OrganizationGroupIDs = []string{"nelvi-administrators"} // simulate legacy snapshot
	context.GroupIDs = append(context.GroupIDs, "nelvi-administrators")
	engine := New(db)
	if testCan(t, engine, context, "nelvi.users.manage") || testCan(t, engine, context, "unregistered.future.permission") {
		t.Fatal("persisted platform group granted organization-level privilege")
	}
	permissions, readErr := engine.Effective(ctxpkg.Background(), context)
	if readErr != nil {
		t.Fatal(readErr)
	}
	for _, value := range permissions {
		if value == "*" || value == "nelvi.users.manage" {
			t.Fatalf("platform permissions leaked through org group: %q", value)
		}
	}
}

// Simulates an older persisted tenant group whose permissions were not
// normalized by the current write path. Authorization must still fail closed.
type legacyWildcardGroupStore struct {
	*store.Store
	group store.Group
}

func (s *legacyWildcardGroupStore) AuthorizationSnapshot(ctx ctxpkg.Context, userID, orgID, bundleID string) (store.AuthorizationSnapshot, error) {
	result, err := s.Store.AuthorizationSnapshot(ctx, userID, orgID, bundleID)
	if err == nil && result.Found {
		result.Groups = append(result.Groups, s.group)
		result.User.OrganizationGroupIDs = append(result.User.OrganizationGroupIDs, s.group.ID)
	}
	return result, err
}

func TestLegacyOrganizationWildcardDoesNotGrantPlatformAccess(t *testing.T) {
	db, _, err := store.Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	user, err := db.CreateUser(ctxpkg.Background(), "legacy-wildcard", "Legacy", "user", "Password123!")
	if err != nil {
		t.Fatal(err)
	}
	contextual, ok := mustContextualUserRead(t, db, user.ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("context missing")
	}
	contextual.OrganizationGroupIDs = []string{"legacy-wildcard-group"}
	legacy := &legacyWildcardGroupStore{Store: db, group: store.Group{
		ID: "legacy-wildcard-group", OrganizationID: store.DefaultOrganizationID,
		Permissions: []string{"*", "nelvi.files.use"},
	}}
	engine := New(legacy)
	if testCan(t, engine, contextual, "nelvi.users.manage") || testCan(t, engine, contextual, "platform.future") {
		t.Fatal("wildcard in persisted tenant group authorized platform action")
	}
	if !testCan(t, engine, contextual, "nelvi.files.use") {
		t.Fatal("legitimate scoped tenant permission was lost")
	}
	permissions, readErr := engine.Effective(ctxpkg.Background(), contextual)
	if readErr != nil {
		t.Fatal(readErr)
	}
	for _, value := range permissions {
		if value == "*" {
			t.Fatal("legacy organization wildcard appeared in effective permissions")
		}
	}
}
