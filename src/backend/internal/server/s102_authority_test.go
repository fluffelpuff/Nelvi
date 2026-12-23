package server

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"nelvi/internal/authz"
	"nelvi/internal/config"
	"nelvi/internal/lockservice"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

type s102AcquireHook struct {
	run      func()
	delegate lockservice.Service
}

func (l s102AcquireHook) Acquire(ctx context.Context, key string) (lockservice.Guard, error) {
	l.run()
	return l.delegate.Acquire(ctx, key)
}

func TestS102RevokedPlatformRoleCannotDisableBundle(t *testing.T) {
	db := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: writeRuntimeBundle(t), StaticDir: t.TempDir(), EventReplayCapacity: 32}, db)
	if err != nil {
		t.Fatal(err)
	}
	actor, err := db.CreateUser(context.Background(), "revoked-admin", "Revoked Admin", "admin", "Password123!")
	if err != nil {
		t.Fatal(err)
	}
	stale, ok := mustContextualUserRead(t, db, actor.ID, store.DefaultOrganizationID)
	if !ok || stale.Role != "admin" {
		t.Fatal("fixture administrator missing")
	}
	before, err := s.installer.List()
	if err != nil || len(before) != 1 || !before[0].Enabled {
		t.Fatalf("fixture: %+v %v", before, err)
	}
	generation := s.currentRegistry().Generation()
	params, _ := json.Marshal(map[string]string{"id": before[0].ID})
	rc := &requestContext{Context: context.Background(), request: protocol.Request{ID: "revoked-role", Method: "bundles.disable", Params: params}}
	s.locks = s102AcquireHook{delegate: lockservice.NewLocal(), run: func() {
		if _, err := db.UpdateUser(context.Background(), actor.ID, actor.DisplayName, "user", true, []string{"nelvi-users"}); err != nil {
			t.Fatal(err)
		}
	}}
	result, handled := s.dispatchCoreModel(rc, stale)
	current, ok := mustContextualUserRead(t, db, actor.ID, store.DefaultOrganizationID)
	if !ok || current.Role == "admin" || current.OrganizationRole != "admin" {
		t.Fatalf("fixture lost organization admin: %+v", current)
	}
	authority, err := db.AuthorizationSnapshot(context.Background(), actor.ID, store.DefaultOrganizationID, "")
	if err != nil {
		t.Fatal(err)
	}
	if !authz.DecideSnapshot(authority, "nelvi.bundles.manage").Allowed {
		t.Fatal("fixture must retain the organization bundle permission")
	}
	if !handled || result.response.OK || result.response.Error == nil || result.response.Error.Code != "PERMISSION_DENIED" {
		t.Fatalf("stale platform role authorized mutation: %+v", result.response)
	}
	after, err := s.installer.List()
	if err != nil || len(after) != 1 || !after[0].Enabled || s.currentRegistry().Generation() != generation {
		t.Fatalf("bundle changed: %+v %v", after, err)
	}
	s.locks = lockservice.NewLocal()
	if _, err := db.UpdateUser(context.Background(), actor.ID, actor.DisplayName, "admin", true, []string{"nelvi-administrators", "nelvi-users"}); err != nil {
		t.Fatal(err)
	}
	result, handled = s.dispatchCoreModel(rc, stale)
	if !handled || !result.response.OK {
		t.Fatalf("authorized retry denied: %+v", result.response)
	}
}

func TestS102RoleOnlyRPCAndEffectivePermissions(t *testing.T) {
	db := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: writeRuntimeBundle(t), StaticDir: t.TempDir(), EventReplayCapacity: 32}, db)
	if err != nil {
		t.Fatal(err)
	}
	actor, err := db.CreateUser(context.Background(), "old-role", "Old Role", "admin", "Password123!")
	if err != nil {
		t.Fatal(err)
	}
	stale, ok := mustContextualUserRead(t, db, actor.ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("missing actor")
	}
	if _, err := db.UpdateUser(context.Background(), actor.ID, actor.DisplayName, "user", true, []string{"nelvi-users"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method   string
		dispatch func(*requestContext, store.PublicUser) (dispatchResult, bool)
	}{{"auth.oauth2.providers.manage.list", s.dispatchOAuthAdministration}, {"nar.services.logs", s.dispatchServices}} {
		t.Run(tc.method, func(t *testing.T) {
			result, handled := tc.dispatch(&requestContext{Context: context.Background(), request: protocol.Request{ID: "stale-role", Method: tc.method}}, stale)
			if !handled || result.response.OK || result.response.Error == nil || result.response.Error.Code != "PERMISSION_DENIED" {
				t.Fatalf("stale authority accepted: %+v", result.response)
			}
		})
	}
	rc := &requestContext{Context: context.Background(), request: protocol.Request{ID: "permissions", Method: "permissions.effective"}}
	result, handled := s.dispatchCoreModel(rc, stale)
	if !handled || !result.response.OK {
		t.Fatalf("permissions: %+v", result.response)
	}
	data := result.response.Result.(map[string]any)
	if data["admin"] != false || slices.Contains(data["groups"].([]string), "nelvi-administrators") || slices.Contains(data["permissions"].([]string), "*") {
		t.Fatalf("stale role or groups in response: %+v", data)
	}
	if _, err := db.UpdateUser(context.Background(), actor.ID, actor.DisplayName, "user", false, []string{"nelvi-users"}); err != nil {
		t.Fatal(err)
	}
	result, handled = s.dispatchCoreModel(rc, stale)
	if !handled || result.response.OK || result.response.Error == nil || result.response.Error.Code != "PERMISSION_DENIED" {
		t.Fatalf("disabled actor granted permissions: %+v", result.response)
	}
}

func TestS102AuthorityReadFailureIsRetryable(t *testing.T) {
	db := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: writeRuntimeBundle(t), StaticDir: t.TempDir(), EventReplayCapacity: 32}, db)
	if err != nil {
		t.Fatal(err)
	}
	actor, ok := mustContextualUserRead(t, db, mustListUsers(t, db)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("fixture missing")
	}
	fault := &organizationGrantReadFault{Repository: db, bundle: true}
	s.store = fault
	s.authz = authz.New(fault)
	rc := &requestContext{Context: context.Background(), request: protocol.Request{ID: "oauth-read", Method: "auth.oauth2.providers.manage.list"}}
	result, handled := s.dispatchOAuthAdministration(rc, actor)
	if !handled || result.response.OK || result.response.Error == nil || result.response.Error.Code != "SERVICE_UNAVAILABLE" || !result.response.Error.Retryable {
		t.Fatalf("authority failure: %+v", result.response)
	}
	fault.bundle = false
	result, handled = s.dispatchOAuthAdministration(rc, actor)
	if !handled || !result.response.OK {
		t.Fatalf("authority recovery: %+v", result.response)
	}
}

func TestS102GroupValidationUsesSameSnapshotAndNormalization(t *testing.T) {
	db := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), EventReplayCapacity: 32}, db)
	if err != nil {
		t.Fatal(err)
	}
	groups := []store.Group{{ID: "privileged", Permissions: []string{"*"}}}
	ids := []string{" privileged "}
	if unknown := validateGroupIDsIn(groups, ids); len(unknown) != 0 {
		t.Fatalf("valid normalized group rejected: %v", unknown)
	}
	if !s.groupIDsPrivilegedIn(s.currentRegistry(), groups, ids) {
		t.Fatal("whitespace bypasses privileged group detection")
	}
	if unknown := validateGroupIDsIn(groups, []string{"not-in-snapshot"}); len(unknown) != 1 {
		t.Fatalf("unknown group accepted: %v", unknown)
	}
}
