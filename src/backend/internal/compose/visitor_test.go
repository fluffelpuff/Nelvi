package compose

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"nelvi/internal/store"
)

type fakeVisitorBackend struct{ actions []string }

func (f *fakeVisitorBackend) ResolveGuestView(context.Context, string, string, string) (json.RawMessage, error) {
	return nil, nil
}
func (f *fakeVisitorBackend) InvokeVisitor(_ context.Context, payload json.RawMessage) (json.RawMessage, int, error) {
	var req struct{ Action, Host, Path, Slot, Session, Method string }
	_ = json.Unmarshal(payload, &req)
	f.actions = append(f.actions, req.Action)
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(payload, &fields)
	if req.Action == "login" && (fields["params"] != nil || fields["method"] != nil || fields["session"] != nil) {
		panic("login carries unrequested capability fields")
	}
	if req.Action == "login" {
		return json.RawMessage(`{"session":"1234567890123456789012345678901234567890123456789012345678901234","mode":"authenticated-visitor","ui":"safe","expiresAt":"2099-01-01T00:00:00Z"}`), 200, nil
	}
	if req.Session != "1234567890123456789012345678901234567890123456789012345678901234" {
		tpanic("missing private session")
	}
	if req.Action == "call" {
		return json.RawMessage(`{"items":[]}`), 200, nil
	}
	return nil, 204, nil
}
func tpanic(s string) { panic(s) }
func TestComposeVisitorHostCookieCSRFAndMethodDeny(t *testing.T) {
	page := store.ComposePublicPage{Path: "/", Document: store.ComposeDocument{Version: 3, Nodes: []store.ComposeNode{{Type: "app", Template: "app.inline", AppID: "com.example.visitor", Display: "inline"}}}}
	fixture := routingFixture{hosts: map[string]bool{"visitor.example.test": true}, pages: map[string]store.ComposePublicPage{"/": page}}
	backend := &fakeVisitorBackend{}
	handler := RoutedPublicHandler(t.TempDir(), "test", func() bool { return true }, fixture, backend)
	request := func(action, payload, origin, custom, cookie string) (int, *httptest.ResponseRecorder) {
		r := httptest.NewRequest(http.MethodPost, "https://visitor.example.test/_nelvi/compose/visitor/"+action, strings.NewReader(payload))
		r.Host = "visitor.example.test"
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if custom != "" {
			r.Header.Set("X-Nelvi-Compose-Visitor", custom)
		}
		if cookie != "" {
			r.Header.Set("Cookie", cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code, w
	}
	loginBody := `{"path":"/","slot":"0","username":"user","password":"secret"}`
	if code, _ := request("login", loginBody, "http://attacker.test", "1", ""); code != 403 {
		t.Fatal("cross-origin login allowed")
	}
	if code, _ := request("login", loginBody, "", "", ""); code != 403 {
		t.Fatal("simple CSRF allowed")
	}
	if code, _ := request("login", `{"path":"/","slot":"1","username":"user","password":"secret"}`, "", "1", ""); code != 404 {
		t.Fatal("unpublished slot login")
	}
	code, rr := request("login", loginBody, "https://visitor.example.test", "1", "")
	if code != 200 {
		t.Fatalf("valid login status %d: %s", code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "1234567890123456") {
		t.Fatal("Core session leaked to JavaScript")
	}
	cookie := rr.Header().Get("Set-Cookie")
	if !strings.Contains(cookie, "HttpOnly") || !strings.Contains(cookie, "SameSite=Strict") || !strings.Contains(cookie, "Path=/_nelvi/compose/visitor") {
		t.Fatalf("cookie unsafe: %s", cookie)
	}
	tokenCookie := strings.Split(cookie, ";")[0]
	if code, _ := request("call", `{"path":"/","slot":"0","method":"users.list","params":{}}`, "", "1", tokenCookie); code != 403 {
		t.Fatal("arbitrary Core method allowed")
	}
	if code, _ := request("call", `{"path":"/","slot":"1","method":"entities.query","params":{}}`, "", "1", tokenCookie); code != 404 {
		t.Fatal("cross-slot allowed")
	}
	if code, _ := request("call", `{"path":"/","slot":"0","method":"entities.query","params":{}}`, "", "1", ""); code != 401 {
		t.Fatal("no-cookie allowed")
	}
	if code, _ := request("call", `{"path":"/","slot":"0","method":"entities.query","params":{}}`, "", "1", tokenCookie); code != 200 {
		t.Fatal("scoped call denied")
	}
	if code, rr := request("logout", `{"path":"/","slot":"0"}`, "", "1", tokenCookie); code != 204 || !strings.Contains(rr.Header().Get("Set-Cookie"), "Max-Age=0") {
		t.Fatalf("logout invalid: %d %s", code, rr.Header().Get("Set-Cookie"))
	}
}
