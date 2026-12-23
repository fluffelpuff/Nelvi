package compose

import "context"

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"nelvi/internal/store"
)

// The 401 metadata is a published-slot UI hint, not an authorization token.
// It must never leak app identifiers, and never bypass signed guest/Core gates.
func TestComposeAppMountPublishedAdmissionHints(t *testing.T) {
	s, _, err := store.Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org := store.DefaultOrganizationID
	site, err := s.CreateComposeSite(context.Background(), org, "Hints", "hints")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		path           string
		guest, visitor bool
		explicit       bool
	}{
		{"/guest", true, false, true},
		{"/visitor", false, true, true},
		{"/both", true, true, true},
		{"/legacy", true, true, false},
		{"/none", false, false, true},
	}
	for _, tc := range cases {
		block := map[string]any{"type": "app", "template": "app.inline", "appId": "org.example.hints", "display": "inline", "guestAllowed": tc.guest}
		if tc.explicit {
			block["visitorRegistrationAllowed"] = tc.visitor
		}
		body, _ := json.Marshal(map[string]any{"version": 3, "nodes": []any{block}})
		if _, err = s.CreateComposePage(context.Background(), org, site.ID, tc.path, "Test", body); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = s.CreateComposePage(context.Background(), org, site.ID, "/", "Home", json.RawMessage(`{"version":3,"nodes":[{"type":"heading","template":"heading.hero","text":"Home","level":1}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err = s.BindComposeDomain(context.Background(), org, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	h := RoutedPublicHandler(t.TempDir(), "test", func() bool { return true }, s)
	check := func(p string, wantStatus int, wantGuest, wantVisitor bool) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://localhost/_nelvi/compose/app-mount.json?path="+p+"&slot=0", nil)
		req.Host = "localhost:4300"
		result := httptest.NewRecorder()
		h.ServeHTTP(result, req)
		if result.Code != wantStatus {
			t.Fatalf("%s status %d want %d", p, result.Code, wantStatus)
		}
		if wantStatus != 401 {
			return
		}
		var data map[string]any
		if err := json.Unmarshal(result.Body.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		if data["guestConfigured"] != wantGuest || data["visitorConfigured"] != wantVisitor {
			t.Fatalf("%s flags %#v", p, data)
		}
		if data["code"] != "COMPOSE_NATIVE_APP_AUTH_REQUIRED" {
			t.Fatalf("%s changed authorization result", p)
		}
		for _, secret := range []string{"org.example.hints", org, "grantId", "accessToken", "runnerOrigin"} {
			if secret != "" && strings.Contains(result.Body.String(), secret) {
				t.Fatalf("%s leaked %q", p, secret)
			}
		}
	}
	check("%2Fguest", 404, false, false)
	if _, err = s.BuildComposePublication(context.Background(), org, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		check(tc.path, 401, tc.guest, tc.visitor)
	}
	check("/missing", 404, false, false)
	if err = s.UnpublishComposeSite(context.Background(), org, site.ID, 1); err != nil {
		t.Fatal(err)
	}
	check("/guest", 404, false, false)
}
