package server

import "context"

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/store"
)

func TestComposeVisitorIndependentRegistrationRecoveryAndPublicationRevocation(t *testing.T) {
	db := testStore(t)
	const secret = "1234567890abcdef1234567890abcdef"
	srv, err := newTestServer(t, config.Config{ServiceToken: secret, BundleDir: t.TempDir(), StaticDir: t.TempDir(), EventReplayCapacity: 32}, db)
	if err != nil {
		t.Fatal(err)
	}
	app := nar.NewDocument(nar.FormatApp, "com.example.visitor.account", "1.0.0", "Visitor Account")
	app.App = &nar.AppSpec{Targets: []string{"compose"}, GuestAccess: true, Windows: []nar.WindowDefinition{{ID: "main", Title: "Private", UI: "ui.main", Initial: true}}}
	app.Resources = []nar.Resource{nar.NewResource("ui.main", nar.ResourceTypeNexa, "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err = nar.Sign(app, priv, "visitor-accounts"); err != nil {
		t.Fatal(err)
	}
	raw, err := nar.Encode(app)
	if err != nil {
		t.Fatal(err)
	}
	installation, err := srv.narStore.InstallArtifact("accounts.napp", raw)
	if err != nil {
		t.Fatal(err)
	}
	org := store.DefaultOrganizationID
	if _, err = db.AssignOrganizationBundle(context.Background(), org, installation.ID, installation.BundleID, true); err != nil {
		t.Fatal(err)
	}
	site, err := db.CreateComposeSite(context.Background(), org, "Visitor", "visitor")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.CreateComposePage(context.Background(), org, site.ID, "/", "Home", json.RawMessage(`{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"com.example.visitor.account","visitorRegistrationAllowed":true,"visitorEntry":"register","display":"inline"}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.BindComposeDomain(context.Background(), org, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	loc := map[string]any{"host": "localhost:4300", "path": "/", "slot": "0"}
	call := func(extra map[string]any) (int, map[string]any) {
		t.Helper()
		payload := map[string]any{}
		for k, v := range loc {
			payload[k] = v
		}
		for k, v := range extra {
			payload[k] = v
		}
		data, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/_nelvi/internal/compose/visitor", bytes.NewReader(data))
		req.Header.Set("Authorization", "NelviService "+secret)
		rr := httptest.NewRecorder()
		srv.handleComposeVisitor(rr, req)
		result := map[string]any{}
		_ = json.Unmarshal(rr.Body.Bytes(), &result)
		return rr.Code, result
	}
	reg := map[string]any{"action": "register", "username": "customer", "displayName": "Customer", "password": "StrongCustomerPassword123!"}
	if code, _ := call(reg); code != 401 {
		t.Fatalf("draft registration should fail: %d", code)
	}
	if _, err = db.BuildComposePublication(context.Background(), org, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	if id, allowed := mustEligibleGuestRead(t, srv, "localhost:4300", "/", "0"); allowed || id != "" {
		t.Fatal("registration-only app leaked anonymous guest admission")
	}
	if id, allowed := mustEligibleVisitorRead(t, srv, "localhost:4300", "/", "0"); !allowed || id != "com.example.visitor.account" {
		t.Fatal("private visitor admission denied")
	}
	status, registered := call(reg)
	if status != 200 {
		t.Fatalf("registration failed: %d %+v", status, registered)
	}
	recovery, ok := registered["recoveryCode"].(string)
	if !ok || len(recovery) != 64 {
		t.Fatalf("recovery code missing: %+v", registered)
	}
	session, ok := registered["session"].(string)
	if !ok || len(session) != 64 {
		t.Fatalf("private session missing: %+v", registered)
	}
	if _, ok, readErr100 := db.Authenticate(context.Background(), "customer", "StrongCustomerPassword123!"); readErr100 != nil || (ok) {
		t.Fatal("visitor entered Workspace IAM")
	}
	if _, ok, readErr105 := db.UserByUsername(context.Background(), "customer"); readErr105 != nil || (ok) {
		t.Fatal("visitor appeared in Workspace principals")
	}
	identity, ok, readErr106 := db.AuthenticateComposeVisitor(context.Background(), org, "com.example.visitor.account", "customer", "StrongCustomerPassword123!")
	if readErr106 != nil {
		t.Fatal(readErr106)
	}
	if !ok || identity.Kind != store.PrincipalComposeVisitor || identity.Role == "admin" || len(identity.GroupIDs) != 0 {
		t.Fatalf("privileged visitor: %+v", identity)
	}
	if status, _ = call(reg); status != 401 {
		t.Fatalf("duplicate account allowed: %d", status)
	}
	if status, _ = call(map[string]any{"action": "call", "session": session, "method": "users.list", "params": map[string]any{}}); status != 403 {
		t.Fatalf("privileged call permitted: %d", status)
	}
	if status, _ = call(map[string]any{"action": "call", "session": session, "method": "entities.query", "params": map[string]any{"type": "missing"}}); status != 403 {
		t.Fatalf("undeclared entity capability permitted: %d", status)
	}
	invalidRecoveryPrefix := "0"
	if recovery[0] == '0' {
		invalidRecoveryPrefix = "1"
	}
	if status, _ = call(map[string]any{"action": "recover", "username": "customer", "password": "AnotherCustomerPassword123!", "recoveryCode": invalidRecoveryPrefix + recovery[1:]}); status != 401 {
		t.Fatalf("bad recovery accepted: %d", status)
	}
	status, recovered := call(map[string]any{"action": "recover", "username": "customer", "password": "AnotherCustomerPassword123!", "recoveryCode": recovery})
	if status != 200 || len(recovered["recoveryCode"].(string)) != 64 {
		t.Fatalf("recovery failed: %d %+v", status, recovered)
	}
	if status, _ = call(map[string]any{"action": "call", "session": session, "method": "entities.query", "params": map[string]any{"type": "missing"}}); status != 401 {
		t.Fatalf("previous session survived reset: %d", status)
	}
	if status, _ = call(map[string]any{"action": "login", "username": "customer", "password": "StrongCustomerPassword123!"}); status != 401 {
		t.Fatalf("old password accepted: %d", status)
	}
	if status, _ = call(map[string]any{"action": "recover", "username": "customer", "password": "AnotherCustomerPassword123!", "recoveryCode": recovery}); status != 401 {
		t.Fatalf("recovery code reused: %d", status)
	}
	status, loggedIn := call(map[string]any{"action": "login", "username": "customer", "password": "AnotherCustomerPassword123!"})
	if status != 200 || loggedIn["mode"] != "authenticated-visitor" {
		t.Fatalf("visitor login failed: %d %+v", status, loggedIn)
	}
	if err = db.UnpublishComposeSite(context.Background(), org, site.ID, 1); err != nil {
		t.Fatal(err)
	}
	if status, _ = call(map[string]any{"action": "call", "session": loggedIn["session"], "method": "entities.query", "params": map[string]any{"type": "missing"}}); status != 401 {
		t.Fatalf("unpublished session survived: %d", status)
	}
}
