package server

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

func callTestCenter(t *testing.T, s *Server, user store.PublicUser, method string, payload any) protocol.Response {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	rc := &requestContext{Context: context.Background(), server: s, client: &client{}, request: protocol.Request{ID: "test-center-test", Method: method, Params: b}, startedAt: time.Now()}
	result, handled := s.dispatchTestCenter(rc, user)
	if !handled {
		t.Fatalf("test center did not handle %s", method)
	}
	return result.response
}

func TestTestCenterRootOnlyAndNoArbitraryProfiles(t *testing.T) {
	s, repo, root := fileTestServer(t)
	if !testCenterAccess(root) {
		t.Fatal("root admin denied")
	}
	org, err := repo.CreateOrganization(context.Background(), "Tests Branch", "tests-branch")
	if err != nil {
		t.Fatal(err)
	}
	orgAdmin, err := repo.CreateUser(context.Background(), "tests-orga", "Org Admin", "user", "Password123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SetOrganizationAssignment(context.Background(), org.ID, orgAdmin.ID, "admin", nil); err != nil {
		t.Fatal(err)
	}
	ctx, ok := mustContextualUserRead(t, repo, orgAdmin.ID, org.ID)
	if !ok {
		t.Fatal("org context missing")
	}
	technical := ctx
	technical.Role = "admin" // Technical role outside the platform root must never suffice.
	technical.HomeOrganizationID = org.ID
	for _, denied := range []store.PublicUser{ctx, technical, {Role: "admin", HomeOrganizationID: store.DefaultOrganizationID, Enabled: false}} {
		if testCenterAccess(denied) {
			t.Fatalf("non-root or disabled identity gained access: %+v", denied)
		}
		for _, method := range []string{"system.tests.catalog", "system.tests.run"} {
			resp := callTestCenter(t, s, denied, method, map[string]any{"profile": "quick"})
			if resp.OK {
				t.Fatalf("%s authorized non-root admin", method)
			}
		}
	}
	catalog := callTestCenter(t, s, root, "system.tests.catalog", map[string]any{})
	if !catalog.OK {
		t.Fatalf("catalog denied root: %+v", catalog.Error)
	}
	for _, profile := range []string{"deep", "arbitrary", "", "shell", "quick; rm -rf /"} {
		got := callTestCenter(t, s, root, "system.tests.run", map[string]any{"profile": profile})
		if got.OK {
			t.Fatalf("unsupported profile %q accepted", profile)
		}
	}
	invalidField := callTestCenter(t, s, root, "system.tests.run", map[string]any{"profile": "quick", "shell": "id"})
	if invalidField.OK {
		t.Fatal("unknown parameters accepted")
	}
	got := callTestCenter(t, s, root, "system.tests.run", map[string]any{"profile": "quick"})
	if !got.OK {
		t.Fatalf("valid quick run denied: %+v", got.Error)
	}
	data, ok := got.Result.(map[string]any)
	if !ok || data["readOnly"] != true || data["temporaryDataCreated"] != false {
		t.Fatalf("invalid run response: %#v", got.Result)
	}
	rows, ok := data["results"].([]testCenterResult)
	if !ok || len(rows) != len(quickTests) {
		t.Fatalf("missing results: %#v", data["results"])
	}
}

func TestTestCenterMethodDefinitionsAreAppCallableReadOnly(t *testing.T) {
	for _, name := range []string{"system.tests.catalog", "system.tests.run"} {
		definition, ok := coreMethod(name)
		if !ok || !definition.AppCallable || !definition.ReadOnly || len(definition.Permissions) != 1 || definition.Permissions[0] != "nelvi.system.read" {
			t.Fatalf("unsafe test center core method: %#v, found=%v", definition, ok)
		}
	}
}

func TestAdminCenterDiagnosticAppContextIsRootRestricted(t *testing.T) {
	s, repo, root := fileTestServer(t)
	// Install via exactly the same distribution reconciler used by the Core.
	if err := ensureSystemDistributionArtifacts(s.narStore, "../../../distributions/nelvi"); err != nil {
		t.Fatal(err)
	}
	org, err := repo.CreateOrganization(context.Background(), "Tenant Restriction", "testcenter-tenant")
	if err != nil {
		t.Fatal(err)
	}
	member, err := repo.CreateUser(context.Background(), "testcenter-orgadmin", "Restricted Org Admin", "user", "Password123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = repo.SetOrganizationAssignment(context.Background(), org.ID, member.ID, "admin", nil); err != nil {
		t.Fatal(err)
	}
	restricted, _ := mustContextualUserRead(t, repo, member.ID, org.ID)
	for _, tc := range []struct {
		user store.PublicUser
		want bool
	}{{root, true}, {restricted, false}} {
		catalog, err := s.appCatalog(context.Background(), tc.user)
		if err != nil {
			t.Fatal(err)
		}
		items, _ := catalog["apps"].([]map[string]any)
		visible := false
		for _, item := range items {
			registered, _ := item["app"].(map[string]any)
			def, _ := registered["definition"].(map[string]any)
			if def["id"] == testCenterAppID {
				visible = true
			}
		}
		if !visible {
			t.Fatalf("user %s cannot load Admin Center", tc.user.ID)
		}
		ctx := &protocol.ClientContext{AppID: testCenterAppID, AppInstanceID: "test-center-test"}
		// Admin Center may open for org admins, but diagnostics are root-only.
		denied := s.authorizeAppContext(context.Background(), protocol.Request{ID: "ctx", Method: "system.tests.catalog", Context: ctx}, tc.user)
		if denied != nil {
			t.Fatalf("Admin Center app context denied user %s", tc.user.ID)
		}
		payload, _ := json.Marshal(map[string]any{"profile": "quick"})
		rc := &requestContext{Context: context.Background(), server: s, client: &client{}, request: protocol.Request{ID: "gated", Method: "system.tests.run", Params: payload, Context: ctx}, startedAt: time.Now()}
		result, _ := s.dispatchTestCenter(rc, tc.user)
		if result.response.OK != tc.want {
			t.Fatalf("user %s diagnostics auth expected=%t, got=%+v", tc.user.ID, tc.want, result.response)
		}
	}
}

func TestAdminCenterResourcesRemainAvailableToOrgAdmins(t *testing.T) {
	s, repo, root := fileTestServer(t)
	if err := ensureSystemDistributionArtifacts(s.narStore, "../../../distributions/nelvi"); err != nil {
		t.Fatal(err)
	}
	org, err := repo.CreateOrganization(context.Background(), "Resource Tenant", "resource-tenant")
	if err != nil {
		t.Fatal(err)
	}
	user, err := repo.CreateUser(context.Background(), "resource-org-admin", "Resource Org Admin", "user", "Password123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SetOrganizationAssignment(context.Background(), org.ID, user.ID, "admin", nil); err != nil {
		t.Fatal(err)
	}
	if got := testAppResourceRPC(t, s, root, "apps.resources.get", "nelvi.admin-center", "ui.main"); !got.OK {
		t.Fatalf("root denied: %+v", got.Error)
	}
	tenant, ok := mustContextualUserRead(t, repo, user.ID, org.ID)
	if !ok {
		t.Fatal("tenant user context missing")
	}
	if got := testAppResourceRPC(t, s, tenant, "apps.resources.get", "nelvi.admin-center", "ui.main"); !got.OK {
		t.Fatal("organization administrator cannot load Admin Center UI")
	}
}

func TestRC12117FunctionalSuiteIsolatedAndCleaned(t *testing.T) {
	temporary := t.TempDir()
	t.Setenv("TMPDIR", temporary)
	s, repo, root := fileTestServer(t)
	beforeOrgs := len(mustListOrganizationsRead(t, repo))
	domains, err := repo.ListWorkspaceDomains(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	beforeDomains := len(domains)
	beforeQuotas := len(mustS1eStorageQuotas(t, repo))
	beforeUsers := len(mustListUsers(t, repo))
	catalog := callTestCenter(t, s, root, "system.tests.catalog", map[string]any{})
	if !catalog.OK {
		t.Fatalf("root catalog: %+v", catalog.Error)
	}
	profiles := catalog.Result.(TestCatalogView).Profiles
	if len(profiles) < 2 || profiles[1].ID != "functional" || !profiles[1].Enabled || !profiles[1].Isolated {
		t.Fatalf("functional profile not advertised correctly: %+v", profiles)
	}
	response := callTestCenter(t, s, root, "system.tests.run", map[string]any{"profile": "functional"})
	if !response.OK {
		t.Fatalf("functional run: %+v", response.Error)
	}
	outcome := response.Result.(map[string]any)
	if outcome["isolated"] != true || outcome["readOnly"] != false || outcome["temporaryDataCreated"] != true || outcome["cleanupVerified"] != true {
		t.Fatalf("incorrect sandbox result metadata: %+v", outcome)
	}
	counts := outcome["counts"].(map[string]int)
	if counts["passed"] != len(functionalTests) || counts["failed"] != 0 || counts["warning"] != 0 {
		t.Fatalf("functional cases not passing: %+v / %+v", counts, outcome["results"])
	}
	entries, err := os.ReadDir(temporary)
	if err != nil || len(entries) != 0 {
		t.Fatalf("leftover temporary test data: %v, %+v", err, entries)
	}
	afterDomains, readErr := repo.ListWorkspaceDomains(context.Background())
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(mustListOrganizationsRead(t, repo)) != beforeOrgs || len(afterDomains) != beforeDomains || len(mustS1eStorageQuotas(t, repo)) != beforeQuotas || len(mustListUsers(t, repo)) != beforeUsers {
		t.Fatal("functional suite modified production store")
	}
}

func TestRC12117FunctionalForbiddenForTenantAndNonAdminCenterApps(t *testing.T) {
	s, repo, root := fileTestServer(t)
	org, err := repo.CreateOrganization(context.Background(), "Sandbox tenant", "tc-tenant-117")
	if err != nil {
		t.Fatal(err)
	}
	person, err := repo.CreateUser(context.Background(), "tc-tenant-117", "Tenant", "user", "Password123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = repo.SetOrganizationAssignment(context.Background(), org.ID, person.ID, "admin", nil); err != nil {
		t.Fatal(err)
	}
	restricted, ok := mustContextualUserRead(t, repo, person.ID, org.ID)
	if !ok {
		t.Fatal("tenant missing")
	}
	if got := callTestCenter(t, s, restricted, "system.tests.run", map[string]any{"profile": "functional"}); got.OK {
		t.Fatal("tenant may run sandbox tests")
	}
	payload, _ := json.Marshal(map[string]any{"profile": "functional"})
	rc := &requestContext{Context: context.Background(), server: s, client: &client{}, request: protocol.Request{ID: "app-boundary", Method: "system.tests.run", Params: payload, Context: &protocol.ClientContext{AppID: "nelvi.other-app"}}, startedAt: time.Now()}
	got, _ := s.dispatchTestCenter(rc, root)
	if got.response.OK {
		t.Fatal("arbitrary app may invoke privileged test center")
	}
	if got := callTestCenter(t, s, root, "system.tests.run", map[string]any{"profile": "functional", "command": "sh"}); got.OK {
		t.Fatal("arbitrary command accepted")
	}
}
