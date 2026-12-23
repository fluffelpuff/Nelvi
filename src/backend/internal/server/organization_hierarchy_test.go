package server

import "context"

import (
	"testing"

	"nelvi/internal/store"
)

func TestOrganizationCreateSupportsExplicitParent(t *testing.T) {
	s, dataStore, admin := fileTestServer(t)
	parent, err := dataStore.CreateOrganization(context.Background(), "Parent", "parent")
	if err != nil {
		t.Fatal(err)
	}
	response := dispatchOrganizationTest(t, s, admin, "organizations.create", map[string]any{
		"name": "Child", "slug": "child", "parentOrganizationId": parent.ID,
	})
	if !response.OK {
		t.Fatalf("create child failed: %#v error=%+v", response, response.Error)
	}
	result, ok := response.Result.(store.Organization)
	if !ok {
		t.Fatalf("unexpected result type: %#v", response.Result)
	}
	if result.ParentOrganizationID != parent.ID {
		t.Fatalf("parent=%q want %q", result.ParentOrganizationID, parent.ID)
	}
}

func TestOrganizationAdminCannotMoveUserFromSiblingBranch(t *testing.T) {
	s, dataStore, _ := fileTestServer(t)
	orgA, err := dataStore.CreateOrganization(context.Background(), "Org A", "org-a")
	if err != nil {
		t.Fatal(err)
	}
	orgB, err := dataStore.CreateOrganization(context.Background(), "Org B", "org-b")
	if err != nil {
		t.Fatal(err)
	}
	manager, err := dataStore.CreateUser(context.Background(), "manager-a", "Manager A", "user", "ManagerPass123!")
	if err != nil {
		t.Fatal(err)
	}
	victim, err := dataStore.CreateUser(context.Background(), "victim-b", "Victim B", "user", "VictimPass123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.SetOrganizationAssignment(context.Background(), orgA.ID, manager.ID, "admin", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.SetOrganizationAssignment(context.Background(), orgB.ID, victim.ID, "member", nil); err != nil {
		t.Fatal(err)
	}
	managerContext, ok := mustContextualUserRead(t, dataStore, manager.ID, orgA.ID)
	if !ok {
		t.Fatal("manager context missing")
	}

	response := dispatchOrganizationTest(t, s, managerContext, "organizations.assignments.list", map[string]any{
		"organizationId": orgB.ID,
	})
	if response.OK || response.Error == nil || response.Error.Code != "PERMISSION_DENIED" {
		t.Fatalf("sibling assignment visibility was not denied: %#v", response)
	}
	assignment, ok := mustOrganizationAssignmentRead(t, dataStore, victim.ID)
	if !ok || assignment.OrganizationID != orgB.ID {
		t.Fatalf("victim assignment changed: %#v", assignment)
	}
}

func TestOrganizationHierarchyMoveAndLifecycleAPI(t *testing.T) {
	s, dataStore, admin := fileTestServer(t)
	parentA, _ := dataStore.CreateOrganization(context.Background(), "Hierarchy A", "hier-a")
	child, _ := dataStore.CreateOrganizationUnder(context.Background(), "Hierarchy Child", "hier-child", parentA.ID)
	parentB, _ := dataStore.CreateOrganization(context.Background(), "Hierarchy B", "hier-b")

	hierarchy := dispatchOrganizationTest(t, s, admin, "organizations.hierarchy", map[string]any{})
	if !hierarchy.OK {
		t.Fatalf("hierarchy failed: %#v", hierarchy)
	}
	payload, ok := hierarchy.Result.(OrganizationHierarchyView)
	if !ok || len(payload.Items) == 0 {
		t.Fatalf("unexpected hierarchy payload: %#v", hierarchy.Result)
	}

	moved := dispatchOrganizationTest(t, s, admin, "organizations.move", map[string]any{"id": child.ID, "parentOrganizationId": parentB.ID})
	if !moved.OK {
		t.Fatalf("move failed: %#v error=%+v", moved, moved.Error)
	}
	updated, _ := mustOrganizationByIDRead(t, dataStore, child.ID)
	if updated.ParentOrganizationID != parentB.ID {
		t.Fatalf("move parent=%q", updated.ParentOrganizationID)
	}
	cycle := dispatchOrganizationTest(t, s, admin, "organizations.move", map[string]any{"id": parentB.ID, "parentOrganizationId": child.ID})
	if cycle.OK {
		t.Fatalf("cycle move unexpectedly succeeded: %#v", cycle)
	}

	blockedUpdate := dispatchOrganizationTest(t, s, admin, "organizations.update", map[string]any{"id": child.ID, "name": child.Name, "enabled": false})
	if blockedUpdate.OK || blockedUpdate.Error == nil || blockedUpdate.Error.Code != "ORGANIZATION_LIFECYCLE_REQUIRED" {
		t.Fatalf("legacy enabled toggle not blocked: %#v", blockedUpdate)
	}
	archived := dispatchOrganizationTest(t, s, admin, "organizations.archive", map[string]any{"id": child.ID})
	if !archived.OK {
		t.Fatalf("archive failed: %#v error=%+v", archived, archived.Error)
	}
	restored := dispatchOrganizationTest(t, s, admin, "organizations.restore", map[string]any{"id": child.ID})
	if !restored.OK {
		t.Fatalf("restore failed: %#v error=%+v", restored, restored.Error)
	}
}
