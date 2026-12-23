package server

import "context"

import (
	"nelvi/internal/store"
	"testing"
)

func TestWorkspacePolicyValidation(t *testing.T) {
	for _, policy := range []workspacePolicy{
		{DefaultMode: "single", AllowedModes: []string{"desktop"}, SingleAppID: "nelvi.files"},
		{DefaultMode: "single", AllowedModes: []string{"single"}},
		{DefaultMode: "desktop", AllowedModes: []string{"desktop", "desktop"}},
		{DefaultMode: "desktop", AllowedModes: []string{"dashboard"}},
		{DefaultMode: "desktop", AllowedModes: []string{}},
		{DefaultMode: "desktop", AllowedModes: []string{"desktop", "single"}, SingleAppID: "app id"},
		{DefaultMode: "desktop", AllowedModes: []string{"desktop", "tabs", "tabs"}},
	} {
		if err := validateWorkspacePolicy(policy); err == nil {
			t.Fatalf("accepted invalid workspace policy: %+v", policy)
		}
	}
	for _, policy := range []workspacePolicy{
		defaultWorkspacePolicy(),
		{DefaultMode: "single", AllowedModes: []string{"desktop", "single"}, SingleAppID: "nelvi.files"},
		{DefaultMode: "single", AllowedModes: []string{"single"}, SingleAppID: "nelvi.files"},
		{DefaultMode: "tabs", AllowedModes: []string{"tabs"}},
		{DefaultMode: "dashboard", AllowedModes: []string{"dashboard"}},
		{DefaultMode: "desktop", AllowedModes: []string{"desktop", "tabs"}},
		{DefaultMode: "tabs", AllowedModes: []string{"desktop", "single", "tabs"}, SingleAppID: "nelvi.files"},
	} {
		if err := validateWorkspacePolicy(policy); err != nil {
			t.Fatalf("rejected valid policy %+v: %v", policy, err)
		}
	}
}
func TestWorkspacePolicyServerAuthorizesOrganizationAndUserModes(t *testing.T) {
	s, db, admin := fileTestServer(t)
	catalog, err := s.appCatalog(context.Background(), admin)
	if err != nil {
		t.Fatal(err)
	}
	appID := ""
	if apps, ok := catalog["apps"].([]map[string]any); ok {
		for _, entry := range apps {
			if app, ok := entry["app"].(map[string]any); ok {
				if def, ok := app["definition"].(map[string]any); ok {
					appID, _ = def["id"].(string)
				}
			}
			if appID != "" {
				break
			}
		}
	}
	if appID == "" {
		t.Fatal("no installed app available for single view test")
	}
	denied := func(user store.PublicUser, method string, params map[string]any) {
		t.Helper()
		result := dispatchAuthenticatedIdentityTest(t, s, db, user, method, params)
		if result.OK {
			t.Fatalf("unauthorized %s accepted: %#v", method, params)
		}
	}
	member, err := db.CreateUserInOrganization(context.Background(), "workspace-regular", "Regular", "user", "Password123!", nil, admin.OrganizationID, "member", nil)
	if err != nil {
		t.Fatal(err)
	}
	member, validMember := mustContextualUserRead(t, db, member.ID, admin.OrganizationID)
	if !validMember {
		t.Fatal("member has no organization")
	}
	denied(member, "settings.update", map[string]any{"organizationWorkspaceDefault": "single", "organizationWorkspaceAllowed": "single", "organizationSingleAppId": appID})
	denied(member, "settings.update", map[string]any{"workspaceMode": "single"})
	denied(admin, "settings.update", map[string]any{"scope": "organization", "namespace": "workspace", "key": "policy", "value": map[string]any{"defaultMode": "single"}})
	denied(member, "settings.update", map[string]any{"scope": "user", "namespace": "workspace", "key": "mode", "value": "single"})
	denied(admin, "settings.update", map[string]any{"theme": "dark", "organizationWorkspaceAllowed": "single"})
	if _, ok := mustS1fSetting(t, db, store.SettingScopeUser, admin.ID, "ui", "theme"); ok {
		t.Fatal("mixed workspace update wrote theme")
	}
	changed := dispatchAuthenticatedIdentityTest(t, s, db, admin, "settings.update", map[string]any{
		"organizationWorkspaceDefault": "single", "organizationWorkspaceAllowed": "desktop,single", "organizationSingleAppId": appID,
	})
	if !changed.OK {
		t.Fatalf("admin workspace policy rejected: %+v", changed.Error)
	}
	userSetting := dispatchAuthenticatedIdentityTest(t, s, db, member, "settings.get", map[string]any{})
	if !userSetting.OK {
		t.Fatalf("member workspace policy read denied: %+v", userSetting.Error)
	}
	settings := resultObject(t, userSetting.Result)
	if settings["workspaceMode"] != "single" || settings["workspaceSingleAppId"] != appID {
		t.Fatalf("missing org defaults: %#v", settings)
	}
	choose := dispatchAuthenticatedIdentityTest(t, s, db, member, "settings.update", map[string]any{"workspaceMode": "desktop"})
	if !choose.OK {
		t.Fatalf("member allowed alternative denied: %+v", choose.Error)
	}
	if got := mustS1fWorkspaceMode(t, s, member, mustS1fWorkspacePolicy(t, s, member)); got != "desktop" {
		t.Fatalf("member preference lost: %s", got)
	}
	denied(member, "settings.update", map[string]any{"workspaceMode": "dashboard"})
	restricted := dispatchAuthenticatedIdentityTest(t, s, db, admin, "settings.update", map[string]any{
		"organizationWorkspaceDefault": "single", "organizationWorkspaceAllowed": "single", "organizationSingleAppId": appID,
	})
	if !restricted.OK {
		t.Fatalf("admin restriction failed: %+v", restricted.Error)
	}
	denied(member, "settings.update", map[string]any{"workspaceMode": "desktop"})
	if got := mustS1fWorkspaceMode(t, s, member, mustS1fWorkspacePolicy(t, s, member)); got != "single" {
		t.Fatalf("disallowed cached member mode leaked: %s; policy=%+v; admin policy=%+v", got, mustS1fWorkspacePolicy(t, s, member), mustS1fWorkspacePolicy(t, s, admin))
	}
}

// Clearing an old Single App assignment is a deliberate administrator action:
// an explicit empty value must not be confused with an omitted setting.
func TestWorkspacePolicyAdminCanClearSingleAppWhenDisabled(t *testing.T) {
	s, db, admin := fileTestServer(t)
	_, err := db.SetSetting(context.Background(), store.SettingScopeOrganization, admin.OrganizationID, "workspace", "policy", map[string]any{
		"defaultMode": "desktop", "allowedModes": []string{"desktop", "single"}, "singleAppId": "nelvi.files",
	})
	if err != nil {
		t.Fatal(err)
	}
	result := dispatchAuthenticatedIdentityTest(t, s, db, admin, "settings.update", map[string]any{
		"organizationWorkspaceDefault": "desktop", "organizationWorkspaceAllowed": "desktop", "organizationSingleAppId": "",
	})
	if !result.OK {
		t.Fatalf("clearing fixed app failed: %+v", result.Error)
	}
	policy := mustS1fWorkspacePolicy(t, s, admin)
	if policy.SingleAppID != "" || modeAllowed(policy, "single") {
		t.Fatalf("old assignment retained: %+v", policy)
	}
}

func TestWorkspaceTabModePolicyAndPermissions(t *testing.T) {
	s, db, admin := fileTestServer(t)
	member, err := db.CreateUserInOrganization(context.Background(), "workspace-tabs-member", "Tabs Member", "user", "Password123!", nil, admin.OrganizationID, "member", nil)
	if err != nil {
		t.Fatal(err)
	}
	member, ok := mustContextualUserRead(t, db, member.ID, admin.OrganizationID)
	if !ok {
		t.Fatal("member has no organization")
	}
	// Tabs must be explicitly enabled by the organization's administrator.
	before := dispatchAuthenticatedIdentityTest(t, s, db, member, "settings.update", map[string]any{"workspaceMode": "tabs"})
	if before.OK {
		t.Fatal("member enabled tabs without org policy")
	}
	denied := dispatchAuthenticatedIdentityTest(t, s, db, member, "settings.update", map[string]any{"organizationWorkspaceDefault": "tabs", "organizationWorkspaceAllowed": "tabs"})
	if denied.OK {
		t.Fatal("member modified org policy")
	}
	changed := dispatchAuthenticatedIdentityTest(t, s, db, admin, "settings.update", map[string]any{"organizationWorkspaceDefault": "tabs", "organizationWorkspaceAllowed": "desktop,tabs"})
	if !changed.OK {
		t.Fatalf("admin tab-only policy rejected: %+v", changed.Error)
	}
	settings := dispatchAuthenticatedIdentityTest(t, s, db, member, "settings.get", map[string]any{})
	if !settings.OK {
		t.Fatal(settings.Error)
	}
	value := resultObject(t, settings.Result)
	if value["workspaceMode"] != "tabs" {
		t.Fatalf("tab default lost: %#v", value)
	}
	choose := dispatchAuthenticatedIdentityTest(t, s, db, member, "settings.update", map[string]any{"workspaceMode": "desktop"})
	if !choose.OK {
		t.Fatalf("allowed desktop denied: %+v", choose.Error)
	}
	if mustS1fWorkspaceMode(t, s, member, mustS1fWorkspacePolicy(t, s, member)) != "desktop" {
		t.Fatal("user preference lost")
	}
	restrict := dispatchAuthenticatedIdentityTest(t, s, db, admin, "settings.update", map[string]any{"organizationWorkspaceDefault": "tabs", "organizationWorkspaceAllowed": "tabs"})
	if !restrict.OK {
		t.Fatalf("tab-only policy rejected: %+v", restrict.Error)
	}
	if mustS1fWorkspaceMode(t, s, member, mustS1fWorkspacePolicy(t, s, member)) != "tabs" {
		t.Fatal("denied cached desktop mode survived")
	}
	blocked := dispatchAuthenticatedIdentityTest(t, s, db, member, "settings.update", map[string]any{"workspaceMode": "desktop"})
	if blocked.OK {
		t.Fatal("member escaped tab-only policy")
	}
}

func TestWorkspaceSidebarPolicyAndAuthorization(t *testing.T) {
	s, db, admin := fileTestServer(t)
	member, err := db.CreateUserInOrganization(context.Background(), "workspace-sidebar-member", "Sidebar Member", "user", "Password123!", nil, admin.OrganizationID, "member", nil)
	if err != nil {
		t.Fatal(err)
	}
	member, ok := mustContextualUserRead(t, db, member.ID, admin.OrganizationID)
	if !ok {
		t.Fatal("missing organization")
	}
	attempt := dispatchAuthenticatedIdentityTest(t, s, db, member, "settings.update", map[string]any{"workspaceMode": "sidebar"})
	if attempt.OK {
		t.Fatal("sidebar enabled without organization approval")
	}
	attempt = dispatchAuthenticatedIdentityTest(t, s, db, member, "settings.update", map[string]any{"organizationWorkspaceDefault": "sidebar", "organizationWorkspaceAllowed": "sidebar"})
	if attempt.OK {
		t.Fatal("non-admin changed sidebar policy")
	}
	changed := dispatchAuthenticatedIdentityTest(t, s, db, admin, "settings.update", map[string]any{"organizationWorkspaceDefault": "sidebar", "organizationWorkspaceAllowed": "desktop,sidebar"})
	if !changed.OK {
		t.Fatalf("admin policy rejected: %+v", changed.Error)
	}
	if got := mustS1fWorkspaceMode(t, s, member, mustS1fWorkspacePolicy(t, s, member)); got != "sidebar" {
		t.Fatalf("wrong default: %s", got)
	}
	selected := dispatchAuthenticatedIdentityTest(t, s, db, member, "settings.update", map[string]any{"workspaceMode": "desktop"})
	if !selected.OK {
		t.Fatalf("member allowed switch rejected: %+v", selected.Error)
	}
	rejected := dispatchAuthenticatedIdentityTest(t, s, db, member, "settings.update", map[string]any{"workspaceMode": "dashboard"})
	if rejected.OK {
		t.Fatal("unsupported mode was accepted")
	}
	restricted := dispatchAuthenticatedIdentityTest(t, s, db, admin, "settings.update", map[string]any{"organizationWorkspaceDefault": "sidebar", "organizationWorkspaceAllowed": "sidebar"})
	if !restricted.OK {
		t.Fatalf("policy restriction rejected: %+v", restricted.Error)
	}
	rejected = dispatchAuthenticatedIdentityTest(t, s, db, member, "settings.update", map[string]any{"workspaceMode": "desktop"})
	if rejected.OK {
		t.Fatal("revoked mode still accepted")
	}
	if got := mustS1fWorkspaceMode(t, s, member, mustS1fWorkspacePolicy(t, s, member)); got != "sidebar" {
		t.Fatalf("old preference leaked: %s", got)
	}
}
