package compose

import "context"

import (
	"encoding/json"
	"nelvi/internal/store"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestComposeAppMountSlotCoordinates(t *testing.T) {
	page := store.ComposePublicPage{Document: store.ComposeDocument{Version: 3, Nodes: []store.ComposeNode{
		{Type: "app", Template: "app.inline", Display: "inline"},
		{Type: "section", Children: []store.ComposeNode{{Type: "text"}, {Type: "app", Template: "app.inline", Display: "inline"}}},
		{Type: "layout", Children: []store.ComposeNode{{Type: "section", Children: []store.ComposeNode{{Type: "text"}}}, {Type: "section", Children: []store.ComposeNode{{Type: "app", Template: "app.inline", Display: "inline"}}}}},
		{Type: "app", Template: "app.page", Display: "page"},
	}}}
	for _, slot := range []string{"0", "1/children/1", "2/children/1/children/0", "3"} {
		if _, ok := locatePublishedAppSlot(page, slot); !ok {
			t.Errorf("valid app slot %s not found", slot)
		}
	}
	for _, slot := range []string{"", "00", "1/children/0", "1/columns/0/0", "2/columns/4/0", "2/columns/01/0", "2/columns/1/1", "3/children/0", "0/children/0", "../0", "0/../../0", "4", "999", "0/", "0\\1"} {
		if _, ok := locatePublishedAppSlot(page, slot); ok {
			t.Errorf("invalid app slot accepted %q", slot)
		}
	}
}
func TestComposeAppMountFailsClosedWithoutVisitorAuthentication(t *testing.T) {
	s, _, err := store.Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, err := s.CreateOrganization(context.Background(), "Compose Owner", "compose-owner")
	if err != nil {
		t.Fatal(err)
	}
	site, err := s.CreateComposeSite(context.Background(), org.ID, "Site", "site")
	if err != nil {
		t.Fatal(err)
	}
	home := json.RawMessage(`{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"org.example.booking","display":"inline"},{"type":"section","template":"section.default","children":[{"type":"app","template":"app.inline","appId":"org.example.private","display":"inline"}]}]}`)
	if _, err = s.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Home", home); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateComposePage(context.Background(), org.ID, site.ID, "/booking", "Booking", json.RawMessage(`{"version":3,"nodes":[{"type":"app","template":"app.page","appId":"org.example.booking","display":"page"}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err = s.BindComposeDomain(context.Background(), org.ID, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	h := RoutedPublicHandler(t.TempDir(), "test", func() bool { return true }, s)
	request := func(host, path, token string) (int, string, http.Header) {
		req := httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil)
		req.Host = host
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Cookie", "session=pretend-valid")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code, w.Body.String(), w.Header()
	}
	call := "/_nelvi/compose/app-mount.json?path=%2F&slot=0"
	if status, _, _ := request("localhost:4300", call, ""); status != 404 {
		t.Fatalf("draft app mount exposed: %d", status)
	}
	if _, err = s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		host, path string
		want       int
	}{
		{"localhost:4300", call, 401},
		{"localhost:4300", "/_nelvi/compose/app-mount.json?path=%2F&slot=1%2Fchildren%2F0", 401},
		{"localhost:4300", "/_nelvi/compose/app-mount.json?path=%2Fbooking&slot=0", 401},
		{"localhost:4300", "/_nelvi/compose/app-mount.json?path=%2F&slot=1", 404},
		{"localhost:4300", "/_nelvi/compose/app-mount.json?path=%2F&slot=0&slot=1", 404},
		{"localhost:4300", "/_nelvi/compose/app-mount.json?path=%2Fmissing&slot=0", 404},
		{"localhost:4300", "/_nelvi/compose/app-mount.json?path=%2F&slot=0&appId=org.example.booking", 404},
		{"other.example.com", call, 404},
	} {
		status, body, headers := request(test.host, test.path, "forged-core-token")
		if status != test.want {
			t.Errorf("%s %s: %d want %d", test.host, test.path, status, test.want)
		}
		if strings.Contains(body, "org.example") || strings.Contains(body, org.ID) {
			t.Fatal("mount response leaked org or app ID")
		}
		if status == 401 && (headers.Get("Cache-Control") != "no-store" || headers.Get("Vary") == "") {
			t.Fatal("mount auth response missing no-cache protection")
		}
	}
	// A forged browser token may not grant an app or leak an executable URL.
	status, body, _ := request("localhost:4300", call, "")
	if status != http.StatusUnauthorized || !strings.Contains(body, `"code":"COMPOSE_NATIVE_APP_AUTH_REQUIRED"`) || strings.Contains(body, "runnerOrigin") {
		t.Fatalf("published slot must fail closed without granting a runner: %d %s", status, body)
	}
	if err = s.UnpublishComposeSite(context.Background(), org.ID, site.ID, 1); err != nil {
		t.Fatal(err)
	}
	if status, _, _ := request("localhost:4300", call, ""); status != 404 {
		t.Fatalf("unpublished app still mounted: %d", status)
	}
}
