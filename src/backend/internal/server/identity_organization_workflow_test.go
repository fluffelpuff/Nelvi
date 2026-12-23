package server

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

func dispatchAuthenticatedIdentityTest(t *testing.T, s *Server, dataStore *store.Store, user store.PublicUser, method string, params any) protocol.Response {
	t.Helper()
	token, session, err := dataStore.CreateSession(context.Background(), user.ID, "identity-test", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	contextual, ok := mustContextualUserRead(t, dataStore, user.ID, session.OrganizationID)
	if !ok {
		t.Fatal("contextual user missing")
	}
	raw, _ := json.Marshal(params)
	c := &client{clientName: "test", clientInfo: protocol.ClientInfo{Name: "test", Version: "1", Kind: "web"}}
	c.setAuth(contextual, token, session)
	rc := &requestContext{Context: context.Background(), server: s, client: c, request: protocol.Request{ID: "identity-test", Method: method, Params: raw}, traceID: "trace", startedAt: time.Now().UTC()}
	return s.dispatch(rc).response
}

func TestUsersCreateTargetsOrganizationWithoutRootHop(t *testing.T) {
	s, dataStore, admin := fileTestServer(t)
	org, err := dataStore.CreateOrganization(context.Background(), "Customer A", "customer-a")
	if err != nil {
		t.Fatal(err)
	}
	response := dispatchAuthenticatedIdentityTest(t, s, dataStore, admin, "users.create", map[string]any{
		"username": "created-in-customer", "displayName": "Created In Customer", "password": "CustomerPass123!",
		"role": "user", "organizationId": org.ID, "organizationRole": "admin",
	})
	if !response.OK {
		t.Fatalf("users.create failed: %#v error=%+v", response, response.Error)
	}
	created, ok, readErr43 := dataStore.UserByUsername(context.Background(), "created-in-customer")
	if readErr43 != nil {
		t.Fatal(readErr43)
	}
	if !ok {
		t.Fatal("created user missing")
	}
	assignment, ok := mustOrganizationAssignmentRead(t, dataStore, created.ID)
	if !ok || assignment.OrganizationID != org.ID || assignment.Role != "admin" {
		t.Fatalf("unexpected created assignment: %#v ok=%v", assignment, ok)
	}
}

func TestOrganizationManagerCreateAndMoveStayInsideManagedSubtree(t *testing.T) {
	s, dataStore, _ := fileTestServer(t)
	orgA, _ := dataStore.CreateOrganization(context.Background(), "Org A", "org-a-workflow")
	childA, _ := dataStore.CreateOrganizationUnder(context.Background(), "Org A Child", "org-a-child-workflow", orgA.ID)
	orgB, _ := dataStore.CreateOrganization(context.Background(), "Org B", "org-b-workflow")
	manager, err := dataStore.CreateUser(context.Background(), "workflow-manager", "Workflow Manager", "user", "ManagerPass123!")
	if err != nil {
		t.Fatal(err)
	}
	manageGroup, err := dataStore.CreateOrganizationGroup(context.Background(), orgA.ID, "Identity Managers", "", []string{"nelvi.users.manage"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.SetOrganizationAssignment(context.Background(), orgA.ID, manager.ID, "admin", []string{manageGroup.ID}); err != nil {
		t.Fatal(err)
	}

	// A tenant group cannot delegate platform IAM permissions. Grant the
	// explicit global permission before exercising the organization subtree.
	forbidden := dispatchAuthenticatedIdentityTest(t, s, dataStore, manager, "users.create", map[string]any{
		"username": "unauthorized-child", "displayName": "Unauthorized Child", "password": "ChildUserPass123!", "role": "user", "organizationId": childA.ID,
	})
	if forbidden.OK || forbidden.Error == nil || forbidden.Error.Code != "PERMISSION_DENIED" {
		t.Fatalf("tenant grant acquired platform IAM: %+v", forbidden)
	}
	globalGroup, err := dataStore.CreateGroup(context.Background(), "Platform Identity Managers", "", []string{"nelvi.users.manage"})
	if err != nil {
		t.Fatal(err)
	}
	manager, err = dataStore.UpdateUser(context.Background(), manager.ID, manager.DisplayName, "user", true, []string{globalGroup.ID})
	if err != nil {
		t.Fatal(err)
	}

	allowed := dispatchAuthenticatedIdentityTest(t, s, dataStore, manager, "users.create", map[string]any{
		"username": "child-user", "displayName": "Child User", "password": "ChildUserPass123!", "role": "user", "organizationId": childA.ID,
	})
	if !allowed.OK {
		t.Fatalf("create in descendant denied: %#v error=%+v", allowed, allowed.Error)
	}
	created, _, readErr76 := dataStore.UserByUsername(context.Background(), "child-user")
	if readErr76 != nil {
		t.Fatal(readErr76)
	}
	assignment, _ := mustOrganizationAssignmentRead(t, dataStore, created.ID)
	if assignment.OrganizationID != childA.ID {
		t.Fatalf("descendant create assignment=%q want %q", assignment.OrganizationID, childA.ID)
	}

	deniedCreate := dispatchAuthenticatedIdentityTest(t, s, dataStore, manager, "users.create", map[string]any{
		"username": "sibling-user", "displayName": "Sibling User", "password": "SiblingPass123!", "role": "user", "organizationId": orgB.ID,
	})
	if deniedCreate.OK {
		t.Fatalf("create in sibling branch unexpectedly succeeded: %#v", deniedCreate)
	}
	if _, ok, readErr88 := dataStore.UserByUsername(context.Background(), "sibling-user"); readErr88 != nil || (ok) {
		t.Fatal("denied sibling creation left a user behind")
	}

	victim, err := dataStore.CreateUser(context.Background(), "workflow-victim", "Workflow Victim", "user", "VictimPass123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.SetOrganizationAssignment(context.Background(), orgB.ID, victim.ID, "member", nil); err != nil {
		t.Fatal(err)
	}
	deniedMove := dispatchAuthenticatedIdentityTest(t, s, dataStore, manager, "users.organization.move", map[string]any{
		"userId": victim.ID, "organizationId": childA.ID, "role": "member",
	})
	if deniedMove.OK || deniedMove.Error == nil || deniedMove.Error.Code != "ORGANIZATION_REASSIGN_SOURCE_DENIED" {
		t.Fatalf("cross-sibling move not denied correctly: %#v", deniedMove)
	}
	victimAssignment, _ := mustOrganizationAssignmentRead(t, dataStore, victim.ID)
	if victimAssignment.OrganizationID != orgB.ID {
		t.Fatalf("denied move changed victim assignment: %#v", victimAssignment)
	}
}

func TestServiceAccountCreateTargetsOrganization(t *testing.T) {
	s, dataStore, admin := fileTestServer(t)
	org, err := dataStore.CreateOrganization(context.Background(), "Automation Customer", "automation-customer")
	if err != nil {
		t.Fatal(err)
	}
	response := dispatchAuthenticatedIdentityTest(t, s, dataStore, admin, "service-accounts.create", map[string]any{
		"username": "automation-customer-bot", "displayName": "Automation Customer Bot", "organizationId": org.ID, "organizationRole": "member",
	})
	if !response.OK {
		t.Fatalf("service-accounts.create failed: %#v error=%+v", response, response.Error)
	}
	service, ok, readErr123 := dataStore.UserByUsername(context.Background(), "automation-customer-bot")
	if readErr123 != nil {
		t.Fatal(readErr123)
	}
	if !ok || service.Kind != store.PrincipalService {
		t.Fatalf("service account missing: %#v ok=%v", service, ok)
	}
	assignment, ok := mustOrganizationAssignmentRead(t, dataStore, service.ID)
	if !ok || assignment.OrganizationID != org.ID {
		t.Fatalf("service assignment=%#v ok=%v", assignment, ok)
	}
}
