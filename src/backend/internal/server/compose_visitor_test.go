package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	composeweb "nelvi/internal/compose"
	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/store"
	"strings"
)

func TestComposeVisitorCredentialsScopedCapabilitiesAndRevocation(t *testing.T) {
	db := testStore(t)
	const service = "1234567890abcdef1234567890abcdef"
	srv, err := newTestServer(t, config.Config{ServiceToken: service, BundleDir: t.TempDir(), StaticDir: t.TempDir(), EventReplayCapacity: 32}, db)
	if err != nil {
		t.Fatal(err)
	}
	app := nar.NewDocument(nar.FormatApp, "com.example.visitor", "1.0.0", "Visitor")
	app.App = &nar.AppSpec{Targets: []string{"compose"}, Windows: []nar.WindowDefinition{{ID: "main", Title: "Private", UI: "ui.main", Initial: true}}}
	app.Resources = []nar.Resource{nar.NewResource("ui.main", nar.ResourceTypeNexa, "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err = nar.Sign(app, key, "visitor-test"); err != nil {
		t.Fatal(err)
	}
	raw, err := nar.Encode(app)
	if err != nil {
		t.Fatal(err)
	}
	installation, err := srv.narStore.InstallArtifact("visitor.napp", raw)
	if err != nil {
		t.Fatal(err)
	}
	org := store.DefaultOrganizationID
	if _, err = db.AssignOrganizationBundle(context.Background(), org, installation.ID, installation.BundleID, true); err != nil {
		t.Fatal(err)
	}
	viewer, err := db.CreateUserInOrganization(context.Background(), "composevisitor", "Compose Visitor", "user", "LongPassword123!", nil, org, "member", nil)
	if err != nil {
		t.Fatal(err)
	}
	site, err := db.CreateComposeSite(context.Background(), org, "Visitor", "visitor")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.CreateComposePage(context.Background(), org, site.ID, "/", "Home", json.RawMessage(`{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"com.example.visitor","display":"inline"}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.BindComposeDomain(context.Background(), org, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	call := func(token string, data map[string]any) (int, map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(data)
		req := httptest.NewRequest("POST", "/_nelvi/internal/compose/visitor", bytes.NewReader(raw))
		if token != "" {
			req.Header.Set("Authorization", "NelviService "+token)
		}
		rr := httptest.NewRecorder()
		srv.handleComposeVisitor(rr, req)
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return rr.Code, out
	}
	loc := map[string]any{"host": "localhost:4300", "path": "/", "slot": "0"}
	login := func(password string) map[string]any {
		input := map[string]any{}
		for k, v := range loc {
			input[k] = v
		}
		input["action"] = "login"
		input["username"] = "composevisitor"
		input["password"] = password
		code, answer := call(service, input)
		if code != 200 {
			t.Fatalf("login status %d: %+v", code, answer)
		}
		return answer
	}
	if code, _ := call(service, map[string]any{"action": "login", "host": "localhost:4300", "path": "/", "slot": "0", "username": "composevisitor", "password": "LongPassword123!"}); code != 401 {
		t.Fatal("draft login permitted")
	}
	if _, err = db.BuildComposePublication(context.Background(), org, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	if code, _ := call("bad", map[string]any{"action": "login", "host": "localhost:4300", "path": "/", "slot": "0", "username": "composevisitor", "password": "LongPassword123!"}); code != 401 {
		t.Fatal("service authentication bypassed")
	}
	if code, _ := call(service, map[string]any{"action": "login", "host": "localhost:4300", "path": "/", "slot": "0", "username": "composevisitor", "password": "wrong"}); code != 401 {
		t.Fatal("invalid credentials permitted")
	}
	answer := login("LongPassword123!")
	session, ok := answer["session"].(string)
	if !ok || len(session) != 64 || answer["mode"] != "authenticated-visitor" || answer["program"] == nil {
		t.Fatalf("missing signed session + initial view: %+v", answer)
	}
	if _, ok = mustContextualUserRead(t, db, viewer.ID, org); !ok {
		t.Fatal("missing member")
	}
	input := map[string]any{"action": "call", "host": "localhost:4300", "path": "/", "slot": "0", "session": session, "method": "entities.query", "params": map[string]any{"type": "x"}}
	for _, tc := range []struct{ key, value string }{{"host", "evil.example.test"}, {"path", "/other"}, {"slot", "1"}, {"session", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}} {
		former := input[tc.key]
		input[tc.key] = tc.value
		code, _ := call(service, input)
		if code != 401 {
			t.Errorf("%s changed but got %d", tc.key, code)
		}
		input[tc.key] = former
	}
	for _, method := range []string{"users.list", "entities.delete", "commands.execute", "compose.sites.list", "auth.session"} {
		input["method"] = method
		code, _ := call(service, input)
		if code != map[bool]int{true: 400, false: 403}[method == "entities.delete"] {
			t.Errorf("method %s got %d", method, code)
		}
	}
	input["method"] = "entities.query"
	if code, _ := call(service, input); code != 403 {
		t.Fatalf("undeclared entity read passed: %d", code)
	}
	srv.composeVisitors.mu.Lock()
	v := srv.composeVisitors.items[session]
	v.ExpiresAt = time.Now().Add(-time.Second)
	srv.composeVisitors.items[session] = v
	srv.composeVisitors.mu.Unlock()
	if code, _ := call(service, input); code != 401 {
		t.Fatal("expired visitor session accepted")
	}
	session = login("LongPassword123!")["session"].(string)
	input["session"] = session
	if err = db.UnpublishComposeSite(context.Background(), org, site.ID, 1); err != nil {
		t.Fatal(err)
	}
	if code, _ := call(service, input); code != 401 {
		t.Fatal("unpublished app retained Core access")
	}
}

// Real successful Core read: signed NAR permission + IAM + registered entity
// definition + tenant filtering, not a mocked visitor response.
func TestComposeVisitorReadAuthorizedTenantEntities(t *testing.T) {
	db := testStore(t)
	const secret = "1234567890abcdef1234567890abcdef"
	srv, err := newTestServer(t, config.Config{ServiceToken: secret, BundleDir: writeRuntimeBundle(t), StaticDir: t.TempDir(), EventReplayCapacity: 32}, db)
	if err != nil {
		t.Fatal(err)
	}
	allowRuntimeBundle(t, db)
	doc := nar.NewDocument(nar.FormatApp, "com.example.visitorread", "1.0.0", "Visitor Read")
	doc.Permissions = []string{"example.runtime.read"}
	doc.App = &nar.AppSpec{Targets: []string{"compose"}, Windows: []nar.WindowDefinition{{ID: "main", Title: "Read", UI: "ui.main", Initial: true}}}
	doc.Resources = []nar.Resource{nar.NewResource("ui.main", nar.ResourceTypeNexa, "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err = nar.Sign(doc, key, "reader"); err != nil {
		t.Fatal(err)
	}
	raw, err := nar.Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	installed, err := srv.narStore.InstallArtifact("visitorread.napp", raw)
	if err != nil {
		t.Fatal(err)
	}
	org := store.DefaultOrganizationID
	if _, err = db.AssignOrganizationBundle(context.Background(), org, installed.ID, installed.BundleID, true); err != nil {
		t.Fatal(err)
	}
	reader, userErr := db.CreateUserInOrganization(context.Background(), "visitorreader", "Reader", "admin", "Password123!", nil, org, "admin", nil)
	if userErr != nil {
		t.Fatal(userErr)
	}
	record, _, err := db.CreateEntityTransactional(context.Background(), "example.runtime.item", map[string]any{"name": "In Scope"}, store.MutationMeta{OrganizationID: org, VisitorOwnerID: reader.ID, VisitorAppID: "com.example.visitorread"})
	if err != nil {
		t.Fatal(err)
	}
	// The same tenant can also hold records belonging to a different visitor,
	// or legacy records without visitor ownership; neither may be enumerated.
	if _, _, err := db.CreateEntityTransactional(context.Background(), "example.runtime.item", map[string]any{"name": "Legacy"}, store.MutationMeta{OrganizationID: org}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.CreateEntityTransactional(context.Background(), "example.runtime.item", map[string]any{"name": "Other"}, store.MutationMeta{OrganizationID: org, VisitorOwnerID: "someone-else", VisitorAppID: "com.example.visitorread"}); err != nil {
		t.Fatal(err)
	}
	site, err := db.CreateComposeSite(context.Background(), org, "Reader", "reader")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.CreateComposePage(context.Background(), org, site.ID, "/", "Home", json.RawMessage(`{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"com.example.visitorread","display":"inline"}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.BindComposeDomain(context.Background(), org, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.BuildComposePublication(context.Background(), org, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	invoke := func(body any) (int, map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest("POST", "/_nelvi/internal/compose/visitor", bytes.NewReader(raw))
		req.Header.Set("Authorization", "NelviService "+secret)
		rr := httptest.NewRecorder()
		srv.handleComposeVisitor(rr, req)
		var result map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &result)
		return rr.Code, result
	}
	code, body := invoke(map[string]any{"action": "login", "host": "localhost:4300", "path": "/", "slot": "0", "username": "visitorreader", "password": "Password123!"})
	if code != 200 {
		t.Fatalf("login denied %d %+v", code, body)
	}
	session := body["session"].(string)
	for _, tc := range []struct {
		method string
		params map[string]any
	}{
		{"entities.get", map[string]any{"type": "example.runtime.item", "id": record.ID}},
		{"entities.query", map[string]any{"type": "example.runtime.item", "limit": 10}},
	} {
		code, result := invoke(map[string]any{"action": "call", "host": "localhost:4300", "path": "/", "slot": "0", "session": session, "method": tc.method, "params": tc.params})
		if code != 200 {
			t.Errorf("%s denied: %d %+v", tc.method, code, result)
			continue
		}
		if tc.method == "entities.get" && result["id"] != record.ID {
			t.Fatalf("unexpected entity %+v", result)
		}
		if tc.method == "entities.query" && result["total"] != float64(1) {
			t.Fatalf("unexpected query %+v", result)
		}
	}
	// End-to-end across both real HTTP handlers, including service authentication,
	// HttpOnly cookie handling and real signed NAR read authorization.
	coreHTTP := httptest.NewServer(srv.Handler())
	defer coreHTTP.Close()
	publicHTTP := composeweb.RoutedPublicHandler(t.TempDir(), "test", func() bool { return true }, db,
		composeweb.CoreVisitorClient{CoreGuestViewClient: composeweb.CoreGuestViewClient{Endpoint: coreHTTP.URL, ServiceToken: secret}})
	publicPost := func(action, body, cookie string) (int, *httptest.ResponseRecorder) {
		req := httptest.NewRequest("POST", "http://localhost:4300/_nelvi/compose/visitor/"+action, strings.NewReader(body))
		req.Host = "localhost:4300"
		req.Header.Set("Origin", "http://localhost:4300")
		req.Header.Set("X-Nelvi-Compose-Visitor", "1")
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		rr := httptest.NewRecorder()
		publicHTTP.ServeHTTP(rr, req)
		return rr.Code, rr
	}
	code, publicLogin := publicPost("login", `{"path":"/","slot":"0","username":"visitorreader","password":"Password123!"}`, "")
	if code != 200 || strings.Contains(publicLogin.Body.String(), "session") {
		t.Fatalf("public visitor login invalid %d %s", code, publicLogin.Body.String())
	}
	publicCookie := strings.Split(publicLogin.Header().Get("Set-Cookie"), ";")[0]
	if publicCookie == "" {
		t.Fatal("missing HttpOnly gateway cookie")
	}
	code, publicQuery := publicPost("call", `{"path":"/","slot":"0","method":"entities.query","params":{"type":"example.runtime.item"}}`, publicCookie)
	if code != 200 || !strings.Contains(publicQuery.Body.String(), `"total":1`) {
		t.Fatalf("public read denied %d %s", code, publicQuery.Body.String())
	}
	if code, _ = publicPost("call", `{"path":"/","slot":"0","method":"entities.delete","idempotencyKey":"write:denied-1","params":{"type":"example.runtime.item"}}`, publicCookie); code != 403 {
		t.Fatalf("public write method allowed %d", code)
	}
	if code, _ = invoke(map[string]any{"action": "call", "host": "localhost:4300", "path": "/", "slot": "0", "session": session, "method": "entities.update", "idempotencyKey": "write:denied-2", "params": map[string]any{"type": "example.runtime.item", "id": record.ID}}); code != 403 {
		t.Fatal("writable entity capability escaped allowlist")
	}
}
