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

type visitorAccountGatewayStub struct{}

func (visitorAccountGatewayStub) ResolveGuestView(context.Context, string, string, string) (json.RawMessage, error) {
	return nil, nil
}
func (visitorAccountGatewayStub) InvokeVisitor(_ context.Context, payload json.RawMessage) (json.RawMessage, int, error) {
	var req struct {
		Action string `json:"action"`
	}
	_ = json.Unmarshal(payload, &req)
	if req.Action == "recover" {
		return json.RawMessage(`{"recoveryCode":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`), 200, nil
	}
	return json.RawMessage(`{"session":"1234567890123456789012345678901234567890123456789012345678901234","mode":"authenticated-visitor","ui":"safe","recoveryCode":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","expiresAt":"2099-01-01T00:00:00Z"}`), 200, nil
}
func TestComposeVisitorRegistrationGatewayCSRFAndSecretCookie(t *testing.T) {
	page := store.ComposePublicPage{Path: "/", Document: store.ComposeDocument{Version: 3, Nodes: []store.ComposeNode{{Type: "app", Template: "app.inline", AppID: "com.example.customer", Display: "inline"}}}}
	fixture := routingFixture{hosts: map[string]bool{"visitor.example.test": true}, pages: map[string]store.ComposePublicPage{"/": page}}
	handler := RoutedPublicHandler(t.TempDir(), "test", func() bool { return true }, fixture, visitorAccountGatewayStub{})
	request := func(action, body, origin, header string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "https://visitor.example.test/_nelvi/compose/visitor/"+action, strings.NewReader(body))
		r.Host = "visitor.example.test"
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if header != "" {
			r.Header.Set("X-Nelvi-Compose-Visitor", header)
		}
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, r)
		return rr
	}
	reg := `{"path":"/","slot":"0","username":"customer","displayName":"Customer","password":"LongStrongPassword123!"}`
	if rr := request("register", reg, "https://attacker.example.test", "1"); rr.Code != 403 {
		t.Fatalf("CSRF accepted: %d", rr.Code)
	}
	if rr := request("register", reg, "", ""); rr.Code != 403 {
		t.Fatalf("missing preflight header accepted: %d", rr.Code)
	}
	if rr := request("register", `{"path":"/","slot":"0","username":"customer","password":"password","method":"users.list"}`, "", "1"); rr.Code != 400 {
		t.Fatalf("extra method accepted: %d", rr.Code)
	}
	rr := request("register", reg, "https://visitor.example.test", "1")
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"recoveryCode"`) {
		t.Fatalf("registration response %d %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "12345678901234567890") {
		t.Fatal("private Core token leaked")
	}
	if cookie := rr.Header().Get("Set-Cookie"); !strings.Contains(cookie, "HttpOnly") || !strings.Contains(cookie, "SameSite=Strict") || !strings.Contains(cookie, "Secure") {
		t.Fatalf("unsafe cookie %q", cookie)
	}
	recoverBody := `{"path":"/","slot":"0","username":"customer","password":"NewLongStrongPassword123!","recoveryCode":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}`
	rr = request("recover", recoverBody, "https://visitor.example.test", "1")
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"recoveryCode"`) {
		t.Fatalf("recovery response %d: %s", rr.Code, rr.Body.String())
	}
	if rr.Header().Get("Set-Cookie") != "" {
		t.Fatal("recovery issued a login cookie")
	}
}
