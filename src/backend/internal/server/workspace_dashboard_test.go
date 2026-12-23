package server

import "context"

import (
	"testing"
)

func TestDashboardWidgetInputValidation(t *testing.T) {
	for _, ids := range [][]string{{}, {"apps", "apps"}, {"apps", "clock", "active", "account", "extra"}, {"<script>"}, {"https://example.com"}, {"clock", "unknown"}} {
		if validateDashboardWidgetIDs(ids) == nil {
			t.Fatalf("accepted invalid widgets: %q", ids)
		}
	}
	for _, ids := range [][]string{{"apps"}, {"account", "clock"}, {"apps", "active", "clock", "account"}} {
		if err := validateDashboardWidgetIDs(ids); err != nil {
			t.Fatalf("rejected valid widgets %q: %v", ids, err)
		}
	}
}

func TestDashboardModeOrganizationGrantAndUserWidgets(t *testing.T) {
	s, db, admin := fileTestServer(t)
	member, err := db.CreateUserInOrganization(context.Background(), "dashboard-member", "Dashboard Member", "user", "Password123!", nil, admin.OrganizationID, "member", nil)
	if err != nil {
		t.Fatal(err)
	}
	member, ok := mustContextualUserRead(t, db, member.ID, admin.OrganizationID)
	if !ok {
		t.Fatal("organization unavailable")
	}
	call := func(userMode bool, values map[string]any) bool {
		user := admin
		if userMode {
			user = member
		}
		result := dispatchAuthenticatedIdentityTest(t, s, db, user, "settings.update", values)
		return result.OK
	}
	if call(true, map[string]any{"workspaceMode": "dashboard"}) {
		t.Fatal("user bypassed default policy")
	}
	if call(true, map[string]any{"organizationWorkspaceDefault": "dashboard", "organizationWorkspaceAllowed": "dashboard"}) {
		t.Fatal("user modified organization")
	}
	if !call(false, map[string]any{"organizationWorkspaceDefault": "dashboard", "organizationWorkspaceAllowed": "desktop,dashboard"}) {
		t.Fatal("admin cannot grant dashboard")
	}
	if got := mustS1fWorkspaceMode(t, s, member, mustS1fWorkspacePolicy(t, s, member)); got != "dashboard" {
		t.Fatalf("missing dashboard default: %s", got)
	}
	if call(true, map[string]any{"workspaceDashboardWidgets": []string{"apps", "apps"}}) {
		t.Fatal("duplicate widget saved")
	}
	if call(true, map[string]any{"workspaceDashboardWidgets": []string{"<script>"}}) {
		t.Fatal("untrusted widget saved")
	}
	if call(true, map[string]any{"workspaceDashboardWidgets": []string{"account"}, "theme": "dark"}) {
		t.Fatal("mixed dashboard settings saved")
	}
	if !call(true, map[string]any{"workspaceDashboardWidgets": []string{"account", "clock"}}) {
		t.Fatal("valid layout rejected")
	}
	response := dispatchAuthenticatedIdentityTest(t, s, db, member, "settings.get", map[string]any{})
	if !response.OK {
		t.Fatal(response.Error)
	}
	stored := resultObject(t, response.Result)["workspaceDashboardWidgets"]
	ids := stringList(stored)
	if len(ids) != 2 || ids[0] != "account" || ids[1] != "clock" {
		t.Fatalf("layout mismatch: %#v", stored)
	}
	adminResponse := dispatchAuthenticatedIdentityTest(t, s, db, admin, "settings.get", map[string]any{})
	adminIds := stringList(resultObject(t, adminResponse.Result)["workspaceDashboardWidgets"])
	if adminIds[0] != "apps" {
		t.Fatal("other user layout leaked")
	}
	if !call(false, map[string]any{"organizationWorkspaceDefault": "desktop", "organizationWorkspaceAllowed": "desktop"}) {
		t.Fatal("revocation failed")
	}
	if call(true, map[string]any{"workspaceMode": "dashboard"}) {
		t.Fatal("dashboard grant survived revocation")
	}
}
