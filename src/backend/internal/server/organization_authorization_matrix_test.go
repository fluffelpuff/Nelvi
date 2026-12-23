package server

import "context"

import (
	"testing"

	"nelvi/internal/store"
)

func TestRC104OrganizationAuthorizationMatrix(t *testing.T) {
	s, dataStore, rootAdmin := fileTestServer(t)
	branchA, err := dataStore.CreateOrganization(context.Background(), "Branch A", "matrix-a")
	if err != nil {
		t.Fatal(err)
	}
	branchAChild, err := dataStore.CreateOrganizationUnder(context.Background(), "Branch A Child", "matrix-a-child", branchA.ID)
	if err != nil {
		t.Fatal(err)
	}
	branchB, err := dataStore.CreateOrganization(context.Background(), "Branch B", "matrix-b")
	if err != nil {
		t.Fatal(err)
	}

	manager, err := dataStore.CreateUser(context.Background(), "matrix-manager", "Matrix Manager", "user", "MatrixManagerPass123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.SetOrganizationAssignment(context.Background(), branchA.ID, manager.ID, "admin", nil); err != nil {
		t.Fatal(err)
	}
	managerContext, ok := mustContextualUserRead(t, dataStore, manager.ID, branchA.ID)
	if !ok {
		t.Fatal("manager context missing")
	}

	member, err := dataStore.CreateUser(context.Background(), "matrix-member", "Matrix Member", "user", "MatrixMemberPass123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.SetOrganizationAssignment(context.Background(), branchA.ID, member.ID, "member", nil); err != nil {
		t.Fatal(err)
	}
	memberContext, ok := mustContextualUserRead(t, dataStore, member.ID, branchA.ID)
	if !ok {
		t.Fatal("member context missing")
	}

	technical, err := dataStore.CreateUser(context.Background(), "matrix-technical", "Matrix Technical", "admin", "MatrixTechnicalPass123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.SetOrganizationAssignment(context.Background(), branchA.ID, technical.ID, "admin", nil); err != nil {
		t.Fatal(err)
	}
	technicalContext, ok := mustContextualUserRead(t, dataStore, technical.ID, branchA.ID)
	if !ok {
		t.Fatal("technical context missing")
	}

	type matrixCase struct {
		name    string
		user    store.PublicUser
		allowed map[string]bool
	}
	cases := []matrixCase{
		{name: "root-admin", user: rootAdmin, allowed: map[string]bool{store.DefaultOrganizationID: true, branchA.ID: true, branchAChild.ID: true, branchB.ID: true}},
		{name: "branch-manager", user: managerContext, allowed: map[string]bool{store.DefaultOrganizationID: false, branchA.ID: true, branchAChild.ID: true, branchB.ID: false}},
		{name: "branch-member", user: memberContext, allowed: map[string]bool{store.DefaultOrganizationID: false, branchA.ID: true, branchAChild.ID: true, branchB.ID: false}},
		{name: "branch-technical", user: technicalContext, allowed: map[string]bool{store.DefaultOrganizationID: false, branchA.ID: true, branchAChild.ID: true, branchB.ID: false}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for organizationID, want := range tc.allowed {
				_, got := mustCanAccessOrganizationRead(t, dataStore, tc.user.ID, organizationID)
				if got != want {
					t.Fatalf("CanAccessOrganization(%s)=%v want %v", organizationID, got, want)
				}
			}
		})
	}

	if response := dispatchOrganizationTest(t, s, managerContext, "organizations.create", map[string]any{"name": "Managed Child", "slug": "matrix-managed-child", "parentOrganizationId": branchAChild.ID}); !response.OK {
		t.Fatalf("branch manager could not manage descendant: %#v", response)
	}
	if response := dispatchOrganizationTest(t, s, managerContext, "organizations.create", map[string]any{"name": "Sibling Escape", "slug": "matrix-sibling-escape", "parentOrganizationId": branchB.ID}); response.OK {
		t.Fatalf("branch manager escaped into sibling branch: %#v", response)
	}
	if response := dispatchOrganizationTest(t, s, technicalContext, "organizations.create", map[string]any{"name": "Technical Escape", "slug": "matrix-technical-escape", "parentOrganizationId": branchB.ID}); response.OK {
		t.Fatalf("technical admin escaped into sibling branch: %#v", response)
	}
	if response := dispatchOrganizationTest(t, s, memberContext, "organizations.create", map[string]any{"name": "Member Child", "slug": "matrix-member-child", "parentOrganizationId": branchAChild.ID}); response.OK {
		t.Fatalf("organization member gained manage permission: %#v", response)
	}
}

func TestRC104MigrationReportIsRootTechnicalOnly(t *testing.T) {
	s, dataStore, rootAdmin := fileTestServer(t)
	response := dispatchOrganizationTest(t, s, rootAdmin, "organizations.migration.report", map[string]any{})
	if !response.OK {
		t.Fatalf("root technical admin could not read migration report: %#v", response)
	}
	branch, err := dataStore.CreateOrganization(context.Background(), "Report Branch", "report-branch")
	if err != nil {
		t.Fatal(err)
	}
	technical, err := dataStore.CreateUser(context.Background(), "report-technical", "Report Technical", "admin", "ReportTechnicalPass123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.SetOrganizationAssignment(context.Background(), branch.ID, technical.ID, "admin", nil); err != nil {
		t.Fatal(err)
	}
	branchContext, ok := mustContextualUserRead(t, dataStore, technical.ID, branch.ID)
	if !ok {
		t.Fatal("branch technical context missing")
	}
	response = dispatchOrganizationTest(t, s, branchContext, "organizations.migration.report", map[string]any{})
	if response.OK {
		t.Fatalf("branch technical admin could read global migration report: %#v", response)
	}
}
