package server

import "context"

import (
	"testing"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

func assertDeniedTenantRequest(t *testing.T, response protocol.Response) {
	t.Helper()
	if response.OK || response.Error == nil {
		t.Fatalf("tenant isolation breach: %#v", response)
	}
	if response.Error.Code != "SETTINGS_SCOPE_INVALID" && response.Error.Code != "PERMISSION_DENIED" && response.Error.Code != "VALIDATION_FAILED" && response.Error.Code != "INVALID_PARAMS" {
		t.Fatalf("unexpected denial: %+v", response.Error)
	}
}

func TestTenantSettingsAreRestrictedToTheIdentitySubtree(t *testing.T) {
	server, db, root := fileTestServer(t)
	a, err := db.CreateOrganization(context.Background(), "Settings Customer A", "settings-customer-a")
	if err != nil {
		t.Fatal(err)
	}
	child, err := db.CreateOrganizationUnder(context.Background(), "Settings Child A", "settings-child-a", a.ID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := db.CreateOrganization(context.Background(), "Settings Customer B", "settings-customer-b")
	if err != nil {
		t.Fatal(err)
	}
	branchAdmin := createScopedPlatformAdmin(t, db, a.ID, "tenant-settings-admin")
	foreign, err := db.CreateUserInOrganization(context.Background(), "tenant-settings-foreign", "Foreign", "user", "Password123!", nil, b.ID, "member", nil)
	if err != nil {
		t.Fatal(err)
	}
	descendant, err := db.CreateUserInOrganization(context.Background(), "tenant-settings-child", "Child", "user", "Password123!", nil, child.ID, "member", nil)
	if err != nil {
		t.Fatal(err)
	}

	assertDeniedTenantRequest(t, dispatchAuthenticatedIdentityTest(t, server, db, branchAdmin, "settings.get", map[string]any{
		"scope": "user", "ownerId": foreign.ID, "namespace": "ui", "key": "theme",
	}))
	assertDeniedTenantRequest(t, dispatchAuthenticatedIdentityTest(t, server, db, branchAdmin, "settings.update", map[string]any{
		"scope": "user", "ownerId": foreign.ID, "namespace": "ui", "key": "theme", "value": "dark",
	}))
	if _, exists := mustS1fSetting(t, db, store.SettingScopeUser, foreign.ID, "ui", "theme"); exists {
		t.Fatal("cross-tenant settings write changed another user's state")
	}
	if response := dispatchAuthenticatedIdentityTest(t, server, db, branchAdmin, "settings.update", map[string]any{
		"scope": "user", "ownerId": descendant.ID, "namespace": "ui", "key": "theme", "value": "dark",
	}); !response.OK {
		t.Fatalf("descendant settings unexpectedly denied: %+v", response.Error)
	}
	if setting, exists := mustS1fSetting(t, db, store.SettingScopeUser, descendant.ID, "ui", "theme"); !exists || setting.Value != "dark" {
		t.Fatalf("descendant setting was not updated: %#v", setting)
	}
	if response := dispatchAuthenticatedIdentityTest(t, server, db, root, "settings.update", map[string]any{
		"scope": "user", "ownerId": foreign.ID, "namespace": "ui", "key": "theme", "value": "light",
	}); !response.OK {
		t.Fatalf("root settings management unexpectedly denied: %+v", response.Error)
	}
}

func TestCustomerTechnicalAdminCannotChangePlatformSettingsOrSecrets(t *testing.T) {
	server, db, root := fileTestServer(t)
	a, err := db.CreateOrganization(context.Background(), "Customer Local", "customer-local-system")
	if err != nil {
		t.Fatal(err)
	}
	branchAdmin := createScopedPlatformAdmin(t, db, a.ID, "tenant-system-admin")
	if !platformRootAdmin(root) || platformRootAdmin(branchAdmin) {
		t.Fatal("platform-root privilege classification is incorrect")
	}
	if err := server.validateSecretScope(context.Background(), branchAdmin, store.SecretScopeSystem, ""); err == nil {
		t.Fatal("branch technical admin can create platform system secrets")
	}
	if err := server.validateSecretScope(context.Background(), root, store.SecretScopeSystem, ""); err != nil {
		t.Fatalf("root technical admin cannot manage platform secrets: %v", err)
	}
	assertDeniedTenantRequest(t, dispatchAuthenticatedIdentityTest(t, server, db, branchAdmin, "settings.update", map[string]any{
		"scope": "system", "namespace": "ui", "key": "locale", "value": "de-DE",
	}))
	if _, ok := mustS1fSetting(t, db, store.SettingScopeSystem, "", "ui", "locale"); ok {
		t.Fatal("branch admin changed global locale")
	}
	// A request that mixes user customization with an unauthorized instance
	// locale must fail before *either* write (no partial side effects).
	assertDeniedTenantRequest(t, dispatchAuthenticatedIdentityTest(t, server, db, branchAdmin, "settings.update", map[string]any{
		"theme": "dark", "instanceLocale": "de-DE",
	}))
	if _, ok := mustS1fSetting(t, db, store.SettingScopeUser, branchAdmin.ID, "ui", "theme"); ok {
		t.Fatal("unauthorized mixed-scope request had a partial user-setting side effect")
	}
	assertDeniedTenantRequest(t, dispatchAuthenticatedIdentityTest(t, server, db, branchAdmin, "secrets.create", map[string]any{
		"name": "root-key", "scope": "system", "value": "not-allowed",
	}))
	if response := dispatchAuthenticatedIdentityTest(t, server, db, root, "settings.update", map[string]any{
		"scope": "system", "namespace": "ui", "key": "locale", "value": "de-DE",
	}); !response.OK {
		t.Fatalf("root platform settings write denied: %+v", response.Error)
	}
}
