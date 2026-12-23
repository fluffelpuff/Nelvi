package authz

import ctxpkg "context"

import (
	"nelvi/internal/registry"
	"nelvi/internal/store"
	"testing"
)

func TestPermissionEvaluation(t *testing.T) {
	s, _, err := store.Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	group, err := s.CreateOrganizationGroup(ctxpkg.Background(), store.DefaultOrganizationID, "Registry Readers", "", []string{"nelvi.registry.read"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := s.CreateUser(ctxpkg.Background(), "u", "U", "user", "UserPass123!")
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.SetOrganizationAssignment(ctxpkg.Background(), store.DefaultOrganizationID, user.ID, "member", []string{group.ID})
	if err != nil {
		t.Fatal(err)
	}
	user, _ = mustContextualUserRead(t, s, user.ID, store.DefaultOrganizationID)
	engine := New(s)
	if !testCan(t, engine, user, "nelvi.registry.read") {
		t.Fatal("granted permission denied")
	}
	if testCan(t, engine, user, "nelvi.users.manage") {
		t.Fatal("missing permission allowed")
	}
	admin, _, readErr34 := s.Authenticate(ctxpkg.Background(), "admin", "AdminPass123!")
	if readErr34 != nil {
		t.Fatal(readErr34)
	}
	if !testCan(t, engine, admin, "anything.future") {
		t.Fatal("admin wildcard denied")
	}
	valid, unknown := engine.ValidateAssignments([]string{"nelvi.registry.read", "missing"}, registry.New())
	if len(valid) != 1 || len(unknown) != 1 {
		t.Fatalf("assignment validation unexpected %#v %#v", valid, unknown)
	}
}

func TestDecisionExplainsGrantSource(t *testing.T) {
	s, _, err := store.Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	group, err := s.CreateOrganizationGroup(ctxpkg.Background(), store.DefaultOrganizationID, "Readers", "", []string{"nelvi.registry.read"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := s.CreateUser(ctxpkg.Background(), "reader", "Reader", "user", "ReaderPass123!")
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.SetOrganizationAssignment(ctxpkg.Background(), store.DefaultOrganizationID, user.ID, "member", []string{group.ID})
	if err != nil {
		t.Fatal(err)
	}
	user, _ = mustContextualUserRead(t, s, user.ID, store.DefaultOrganizationID)
	decision, readErr := New(s).Decide(ctxpkg.Background(), user, "nelvi.registry.read")
	if readErr != nil {
		t.Fatal(readErr)
	}
	found := false
	for _, source := range decision.Sources {
		if source.ID == group.ID {
			found = true
		}
	}
	if !decision.Allowed || !found {
		t.Fatalf("unexpected decision: %#v", decision)
	}
}

// RC10.22: platform grants must survive contextualization, while organization
// grants remain restricted to the identity's single home-organization.
func TestContextualServicePrincipalRetainsBothGroupDomains(t *testing.T) {
	s, _, err := store.Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	platform, err := s.CreateGroup(ctxpkg.Background(), "Automation Platform", "", []string{"nelvi.registry.read"})
	if err != nil {
		t.Fatal(err)
	}
	orgGroup, err := s.CreateOrganizationGroup(ctxpkg.Background(), store.DefaultOrganizationID, "Automation Files", "", []string{"nelvi.files.use"})
	if err != nil {
		t.Fatal(err)
	}
	principal, err := s.CreateServiceAccountInOrganization(ctxpkg.Background(), "svc-rc1022", "Automation", []string{platform.ID}, store.DefaultOrganizationID, "member", []string{orgGroup.ID})
	if err != nil {
		t.Fatal(err)
	}
	context, ok := mustContextualUserRead(t, s, principal.ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("service principal not contextualized")
	}
	if len(context.GlobalGroupIDs) == 0 || len(context.OrganizationGroupIDs) != 1 {
		t.Fatalf("group domains not preserved: %+v", context)
	}
	e := New(s)
	for _, permission := range []string{"nelvi.registry.read", "nelvi.files.use"} {
		if !testCan(t, e, context, permission) {
			t.Fatalf("expected permission %s", permission)
		}
	}
	if testCan(t, e, context, "nelvi.users.manage") {
		t.Fatal("unassigned platform permission leaked")
	}
	source, readErr := e.Decide(ctxpkg.Background(), context, "nelvi.registry.read")
	if readErr != nil {
		t.Fatal(readErr)
	}
	found := false
	for _, item := range source.Sources {
		if item.ID == platform.ID && item.Kind == "global-group" {
			found = true
		}
	}
	if !found {
		t.Fatalf("platform source not explained: %+v", source)
	}
}

func TestContextualUserDoesNotTreatForeignOrgGroupAsGlobal(t *testing.T) {
	s, _, err := store.Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	user, err := s.CreateUser(ctxpkg.Background(), "rc1022-user", "RC User", "user", "Password123!")
	if err != nil {
		t.Fatal(err)
	}
	context, ok := mustContextualUserRead(t, s, user.ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("user not contextualized")
	}
	if len(context.GlobalGroupIDs) == 0 {
		t.Fatal("lost global baseline")
	}
	if testCan(t, New(s), context, "nelvi.users.manage") {
		t.Fatal("privilege escalation")
	}
}

func TestS1FinalAuthorizationRejectsStaleMembership(t *testing.T) {
	db, _, err := store.Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	user, err := db.CreateUser(ctxpkg.Background(), "snapshot-member", "Snapshot Member", "user", "Password123!")
	if err != nil {
		t.Fatal(err)
	}
	group, err := db.CreateOrganizationGroup(ctxpkg.Background(), store.DefaultOrganizationID, "snapshot grant", "", []string{"snapshot.test.read"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.SetOrganizationAssignment(ctxpkg.Background(), store.DefaultOrganizationID, user.ID, "member", []string{group.ID}); err != nil {
		t.Fatal(err)
	}
	ctx := ctxpkg.Background()
	old, found, err := db.ContextualUser(ctx, user.ID, store.DefaultOrganizationID)
	if err != nil || !found {
		t.Fatal(err)
	}
	e := New(db)
	if !testCan(t, e, old, "snapshot.test.read") {
		t.Fatal("initial permission denied")
	}
	if _, err = db.SetOrganizationAssignment(ctxpkg.Background(), store.DefaultOrganizationID, user.ID, "member", nil); err != nil {
		t.Fatal(err)
	}
	if testCan(t, e, old, "snapshot.test.read") {
		t.Fatal("stale membership authorized")
	}
	old.Role = "admin"
	if testCan(t, e, old, "nelvi.users.manage") {
		t.Fatal("stale admin role authorized")
	}
}

func testCan(t *testing.T, engine *Engine, user store.PublicUser, permission string) bool {
	t.Helper()
	decision, err := engine.Decide(ctxpkg.Background(), user, permission)
	if err != nil {
		t.Fatalf("authorization unavailable: %v", err)
	}
	return decision.Allowed
}
