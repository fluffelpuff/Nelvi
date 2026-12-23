package server

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"nelvi/internal/config"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

func TestComposeNativeGrantLifecycleAndScope(t *testing.T) {
	db := testStore(t)
	srv, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), StaticDir: t.TempDir(), EventReplayCapacity: 32}, db)
	if err != nil {
		t.Fatal(err)
	}
	installNARReferenceBundle(t, srv)
	admin := mustListUsers(t, db)[0]
	admin, _ = mustContextualUserRead(t, db, admin.ID, store.DefaultOrganizationID)
	site, err := db.CreateComposeSite(context.Background(), store.DefaultOrganizationID, "Native", "native")
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.CreateComposePage(context.Background(), store.DefaultOrganizationID, site.ID, "/", "Home", json.RawMessage(`{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"com.example.notes","display":"inline"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.BindComposeDomain(context.Background(), store.DefaultOrganizationID, site.ID, "localhost:4300")
	if err != nil {
		t.Fatal(err)
	}
	c := &client{}
	authToken, authSession, err := db.CreateSession(context.Background(), admin.ID, "compose-grant-test", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	c.setAuth(admin, authToken, authSession)
	rpc := func(method string, params any, ctx *protocol.ClientContext) protocol.Response {
		raw, _ := json.Marshal(params)
		req := protocol.Request{ID: "grant-test", Method: method, Params: raw, Context: ctx}
		result, handled := srv.dispatchComposeSites(&requestContext{Context: context.Background(), server: srv, client: c, request: req}, admin)
		if !handled {
			t.Fatalf("unhandled %s", method)
		}
		return result.response
	}
	loc := map[string]string{"host": "localhost:4300", "path": "/", "slot": "0"}
	if rpc("compose.apps.open", loc, nil).OK {
		t.Fatal("unpublished slot granted")
	}
	if _, err = db.BuildComposePublication(context.Background(), store.DefaultOrganizationID, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	if rpc("compose.apps.open", map[string]string{"host": "untrusted.example", "path": "/", "slot": "0"}, nil).OK {
		t.Fatal("spoofed hostname granted")
	}
	granted := rpc("compose.apps.open", loc, nil)
	if !granted.OK {
		t.Fatalf("grant denied: %+v", granted.Error)
	}
	token := granted.Result.(map[string]any)["grantId"].(string)
	if _, ok, readErr65 := srv.currentAuthenticatedUser(context.Background(), c); readErr65 != nil || (!ok) {
		t.Fatal("valid session refresh failed")
	}
	if len(token) != 64 {
		t.Fatal("weak grant identifier")
	}
	app := &protocol.ClientContext{AppID: "com.example.notes", ComposeGrant: token}
	if denied := srv.authorizeComposeGrantContext(c, protocol.Request{ID: "active", Method: "entities.query", Context: app}, admin); denied != nil {
		t.Fatalf("active denied: %+v", denied.Error)
	}
	// Rotation provides a fresh short-lived grant but makes the old token
	// immediately unusable, without allowing another app or identity to renew.
	if rpc("compose.apps.renew", map[string]string{"grantId": token}, app).OK {
		t.Fatal("app-context renewed its own grant")
	}
	if rpc("compose.apps.renew", map[string]string{"grantId": "bad"}, nil).OK {
		t.Fatal("malformed grant renewed")
	}
	rotated := rpc("compose.apps.renew", map[string]string{"grantId": token}, nil)
	if !rotated.OK {
		t.Fatalf("valid rotation denied: %+v", rotated.Error)
	}
	newToken := rotated.Result.(map[string]any)["grantId"].(string)
	if newToken == token || len(newToken) != 64 {
		t.Fatal("rotation reused or weakened grant")
	}
	if srv.authorizeComposeGrantContext(c, protocol.Request{ID: "rotated-old", Context: app}, admin) == nil {
		t.Fatal("rotated token still usable")
	}
	if rpc("compose.apps.renew", map[string]string{"grantId": token}, nil).OK {
		t.Fatal("rotated token renewed twice")
	}
	app.ComposeGrant = newToken
	token = newToken
	if denied := srv.authorizeComposeGrantContext(c, protocol.Request{ID: "rotated-new", Context: app}, admin); denied != nil {
		t.Fatalf("renewed token was rejected: %+v", denied.Error)
	}
	foreign := &protocol.ClientContext{AppID: "nelvi.settings", ComposeGrant: token}
	if srv.authorizeComposeGrantContext(c, protocol.Request{ID: "foreign-app", Context: foreign}, admin) == nil {
		t.Fatal("app substitution allowed")
	}
	if srv.authorizeComposeGrantContext(&client{}, protocol.Request{ID: "foreign-ws", Context: app}, admin) == nil {
		t.Fatal("other websocket reuses grant")
	}
	outsider := admin
	outsider.ID = "someone-else"
	if srv.authorizeComposeGrantContext(c, protocol.Request{ID: "other-user", Context: app}, outsider) == nil {
		t.Fatal("other identity reused grant")
	}
	if rpc("compose.apps.open", loc, app).OK {
		t.Fatal("app-context issued grant")
	}
	if rpc("compose.apps.close", map[string]string{"grantId": token}, app).OK {
		t.Fatal("app-context revoked grant")
	}
	c.stateMu.Lock()
	grant := c.composeGrants[token]
	grant.ExpiresAt = time.Now().Add(-time.Second)
	c.composeGrants[token] = grant
	c.stateMu.Unlock()
	if rpc("compose.apps.renew", map[string]string{"grantId": token}, nil).OK {
		t.Fatal("expired token renewed")
	}
	if srv.authorizeComposeGrantContext(c, protocol.Request{ID: "expired", Context: app}, admin) == nil {
		t.Fatal("expired grant valid")
	}
	// Renew and revoke when the site is unpublished.
	granted = rpc("compose.apps.open", loc, nil)
	if !granted.OK {
		t.Fatalf("renew grant: %+v", granted.Error)
	}
	token = granted.Result.(map[string]any)["grantId"].(string)
	app.ComposeGrant = token
	if err = db.UnpublishComposeSite(context.Background(), store.DefaultOrganizationID, site.ID, 1); err != nil {
		t.Fatal(err)
	}
	if rpc("compose.apps.renew", map[string]string{"grantId": token}, nil).OK {
		t.Fatal("unpublished slot renewed")
	}
	if srv.authorizeComposeGrantContext(c, protocol.Request{ID: "unpublished", Context: app}, admin) == nil {
		t.Fatal("unpublished app still callable")
	}
	if _, err = db.RestoreComposePublication(context.Background(), store.DefaultOrganizationID, site.ID, 1, 0); err != nil {
		t.Fatal(err)
	}
	// Grant can be explicitly closed and is immediately unusable.
	if !rpc("compose.apps.close", map[string]string{"grantId": token}, nil).OK {
		t.Fatal("could not close grant")
	}
	if srv.authorizeComposeGrantContext(c, protocol.Request{ID: "closed", Context: app}, admin) == nil {
		t.Fatal("closed grant remained active")
	}
	granted = rpc("compose.apps.open", loc, nil)
	if !granted.OK {
		t.Fatalf("grant after restore: %+v", granted.Error)
	}
	token = granted.Result.(map[string]any)["grantId"].(string)
	app.ComposeGrant = token
	c.clearAuth()
	if srv.authorizeComposeGrantContext(c, protocol.Request{ID: "logged-out", Context: app}, admin) == nil {
		t.Fatal("grant survived logout")
	}
}
