package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	composeweb "nelvi/internal/compose"
	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/store"
)

// Real Compose public HTTP gateway -> Core HTTP -> registry/entity transaction.
// No mock store, browser credential, Workspace session or bypassed capability.
func TestComposeVisitorEntityMutationsThroughPublicGateway(t *testing.T) {
	db := testStore(t)
	const service = "1234567890abcdef1234567890abcdef"
	srv, err := newTestServer(t, config.Config{ServiceToken: service, BundleDir: writeRuntimeBundle(t), StaticDir: t.TempDir(), EventReplayCapacity: 32}, db)
	if err != nil {
		t.Fatal(err)
	}
	allowRuntimeBundle(t, db)
	doc := nar.NewDocument(nar.FormatApp, "com.example.visitorwriter", "1.0.0", "Visitor Writer")
	doc.Permissions = []string{"example.runtime.read", "example.runtime.write"}
	doc.App = &nar.AppSpec{Targets: []string{"compose"}, Windows: []nar.WindowDefinition{{ID: "main", Title: "Write", UI: "ui.main", Initial: true}}}
	doc.Resources = []nar.Resource{nar.NewResource("ui.main", nar.ResourceTypeNexa, "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err = nar.Sign(doc, key, "writer"); err != nil {
		t.Fatal(err)
	}
	raw, err := nar.Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	installed, err := srv.narStore.InstallArtifact("writer.napp", raw)
	if err != nil {
		t.Fatal(err)
	}
	org := store.DefaultOrganizationID
	if _, err = db.AssignOrganizationBundle(context.Background(), org, installed.ID, installed.BundleID, true); err != nil {
		t.Fatal(err)
	}
	if _, err = db.CreateUserInOrganization(context.Background(), "visitorwriter", "Writer", "admin", "Password123!", nil, org, "admin", nil); err != nil {
		t.Fatal(err)
	}
	if _, err = db.CreateUserInOrganization(context.Background(), "visitorother", "Other", "admin", "Password123!", nil, org, "admin", nil); err != nil {
		t.Fatal(err)
	}
	site, err := db.CreateComposeSite(context.Background(), org, "Writer", "writer")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.CreateComposePage(context.Background(), org, site.ID, "/", "Home", json.RawMessage(`{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"com.example.visitorwriter","display":"inline"}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.BindComposeDomain(context.Background(), org, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.BuildComposePublication(context.Background(), org, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	core := httptest.NewServer(srv.Handler())
	defer core.Close()
	gateway := composeweb.RoutedPublicHandler(t.TempDir(), "test", func() bool { return true }, db, composeweb.CoreVisitorClient{CoreGuestViewClient: composeweb.CoreGuestViewClient{Endpoint: core.URL, ServiceToken: service}})
	request := func(action string, body any, cookie string) (int, map[string]any, string) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "http://localhost:4300/_nelvi/compose/visitor/"+action, bytes.NewReader(raw))
		req.Host = "localhost:4300"
		req.Header.Set("Origin", "http://localhost:4300")
		req.Header.Set("X-Nelvi-Compose-Visitor", "1")
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		rec := httptest.NewRecorder()
		gateway.ServeHTTP(rec, req)
		var result map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &result)
		return rec.Code, result, rec.Header().Get("Set-Cookie")
	}
	status, _, issued := request("login", map[string]any{"path": "/", "slot": "0", "username": "visitorwriter", "password": "Password123!"}, "")
	if status != 200 {
		t.Fatalf("login: %d", status)
	}
	if !strings.Contains(issued, "HttpOnly") || !strings.Contains(issued, "SameSite=Strict") {
		t.Fatalf("unsafe cookie %q", issued)
	}
	cookie := strings.Split(issued, ";")[0]
	call := func(method, key string, params map[string]any) (int, map[string]any) {
		t.Helper()
		body := map[string]any{"path": "/", "slot": "0", "method": method, "params": params}
		if key != "" {
			body["idempotencyKey"] = key
		}
		code, result, _ := request("call", body, cookie)
		return code, result
	}
	create := map[string]any{"type": "example.runtime.item", "data": map[string]any{"name": "New"}}
	if code, _ := call("entities.create", "", create); code != 400 {
		t.Fatalf("no key write returned %d", code)
	}
	if code, _ := call("entities.create", "bad key", create); code != 400 {
		t.Fatalf("invalid key write returned %d", code)
	}
	if code, _ := call("entities.create", "write:bad-schema", map[string]any{"type": "example.runtime.item", "data": map[string]any{"undefined": "no"}}); code == 200 {
		t.Fatal("invalid schema permitted")
	}
	code, created := call("entities.create", "write:create-1", create)
	if code != 200 {
		t.Fatalf("authorized create %d: %+v", code, created)
	}
	id, _ := created["id"].(string)
	revision, _ := created["revision"].(float64)
	if id == "" || revision == 0 {
		t.Fatalf("invalid record %+v", created)
	}
	// A second authenticated user with the same organization privileges and
	// signed app capabilities must not read or mutate the first user's record.
	otherStatus, _, otherIssued := request("login", map[string]any{"path": "/", "slot": "0", "username": "visitorother", "password": "Password123!"}, "")
	if otherStatus != 200 {
		t.Fatalf("second visitor login denied: %d", otherStatus)
	}
	otherCookie := strings.Split(otherIssued, ";")[0]
	otherCall := func(method, key string, params map[string]any) (int, map[string]any) {
		body := map[string]any{"path": "/", "slot": "0", "method": method, "params": params}
		if key != "" {
			body["idempotencyKey"] = key
		}
		status, result, _ := request("call", body, otherCookie)
		return status, result
	}
	if code, _ := otherCall("entities.get", "", map[string]any{"type": "example.runtime.item", "id": id}); code == 200 {
		t.Fatal("cross-user record read")
	}
	if code, result := otherCall("entities.query", "", map[string]any{"type": "example.runtime.item"}); code != 200 || result["total"] != float64(0) {
		t.Fatalf("cross-user list: %d %+v", code, result)
	}
	if code, _ := otherCall("entities.update", "write:cross-user-update", map[string]any{"type": "example.runtime.item", "id": id, "expectedRevision": revision, "data": map[string]any{"name": "Stolen"}}); code == 200 {
		t.Fatal("cross-user update")
	}
	if code, _ := otherCall("entities.delete", "write:cross-user-delete", map[string]any{"type": "example.runtime.item", "id": id, "expectedRevision": revision}); code == 200 {
		t.Fatal("cross-user delete")
	}
	// An attacker cannot assign another owner through ordinary entity data.
	if code, _ := otherCall("entities.create", "write:forge-owner", map[string]any{"type": "example.runtime.item", "data": map[string]any{"name": "Forgery", "visitorOwnerId": "admin"}}); code == 200 {
		t.Fatal("metadata smuggling")
	}
	if replay, again := call("entities.create", "write:create-1", create); replay != 200 || again["id"] != id {
		t.Fatalf("idempotency replay %d %+v", replay, again)
	}
	if conflict, _ := call("entities.create", "write:create-1", map[string]any{"type": "example.runtime.item", "data": map[string]any{"name": "Different"}}); conflict == 200 {
		t.Fatal("idempotency key reused with different data")
	}
	if conflict, _ := call("entities.update", "write:update-stale", map[string]any{"type": "example.runtime.item", "id": id, "expectedRevision": revision + 1, "data": map[string]any{"name": "Stale"}}); conflict == 200 {
		t.Fatal("stale revision accepted")
	}
	update := map[string]any{"type": "example.runtime.item", "id": id, "expectedRevision": revision, "data": map[string]any{"name": "Updated"}}
	code, updated := call("entities.update", "write:update-1", update)
	if code != 200 || updated["revision"].(float64) <= revision {
		t.Fatalf("update failed %d %+v", code, updated)
	}
	newRevision := updated["revision"].(float64)
	if code, _ := call("entities.delete", "write:delete-stale", map[string]any{"type": "example.runtime.item", "id": id, "expectedRevision": revision}); code == 200 {
		t.Fatal("stale delete accepted")
	}
	code, deleted := call("entities.delete", "write:delete-1", map[string]any{"type": "example.runtime.item", "id": id, "expectedRevision": newRevision})
	if code != 200 || deleted["deleted"] != true {
		t.Fatalf("delete failed %d %+v", code, deleted)
	}
	if code, _ := call("entities.get", "", map[string]any{"type": "example.runtime.item", "id": id}); code == 200 {
		t.Fatal("deleted record still readable")
	}
	if code, _ := call("users.list", "", map[string]any{}); code != 403 {
		t.Fatalf("other method permitted %d", code)
	}
	if err = db.UnpublishComposeSite(context.Background(), org, site.ID, 1); err != nil {
		t.Fatal(err)
	}
	if code, _ := call("entities.create", "write:after-unpublish", create); code == 200 {
		t.Fatal("write allowed after unpublish")
	}
}
