package server

import "context"

import (
	"encoding/json"
	"nelvi/internal/config"
	"nelvi/internal/store"
	"testing"
)

func TestComposeAuthenticatedPublishedAppResolution(t *testing.T) {
	db := testStore(t)
	srv, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), StaticDir: t.TempDir(), EventReplayCapacity: 32}, db)
	if err != nil {
		t.Fatal(err)
	}
	installNARReferenceBundle(t, srv)
	admin := mustListUsers(t, db)[0]
	admin, _ = mustContextualUserRead(t, db, admin.ID, store.DefaultOrganizationID)
	site, err := db.CreateComposeSite(context.Background(), store.DefaultOrganizationID, "Demo", "demo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.CreateComposePage(context.Background(), store.DefaultOrganizationID, site.ID, "/", "Home", json.RawMessage(`{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"com.example.notes","display":"inline"}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.BindComposeDomain(context.Background(), store.DefaultOrganizationID, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	params := map[string]any{"host": "localhost:4300", "path": "/", "slot": "0"}
	call := func(user store.PublicUser, params map[string]any) bool {
		return dispatchComposeTest(t, srv, user, "compose.apps.resolve", params).OK
	}
	if call(admin, params) {
		t.Fatal("unpublished app resolved")
	}
	if _, err = db.BuildComposePublication(context.Background(), store.DefaultOrganizationID, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	if !call(admin, params) {
		t.Fatal("authorized published app denied")
	}
	for _, bad := range []map[string]any{{"host": "attacker.example", "path": "/", "slot": "0"}, {"host": "localhost:4300", "path": "/", "slot": "1"}, {"host": "localhost:4300", "path": "/", "slot": "0", "appId": "nelvi.settings"}} {
		// Extra appId is ignored by decode: test it cannot override the resolved app.
		if bad["appId"] != nil {
			result := dispatchComposeTest(t, srv, admin, "compose.apps.resolve", bad)
			if result.OK && result.Result.(map[string]any)["appId"] != "com.example.notes" {
				t.Fatal("client appId hijacked mounted app")
			}
			continue
		}
		if call(admin, bad) {
			t.Fatal("forged published app resolved")
		}
	}
	other, err := db.CreateOrganization(context.Background(), "Other", "other")
	if err != nil {
		t.Fatal(err)
	}
	outsider, err := db.CreateUserInOrganization(context.Background(), "outside", "Outside", "user", "Password123!", nil, other.ID, "member", nil)
	if err != nil {
		t.Fatal(err)
	}
	if call(outsider, params) {
		t.Fatal("foreign organization launched app")
	}
	if err = db.UnpublishComposeSite(context.Background(), store.DefaultOrganizationID, site.ID, 1); err != nil {
		t.Fatal(err)
	}
	if call(admin, params) {
		t.Fatal("unpublished app still available")
	}
}
