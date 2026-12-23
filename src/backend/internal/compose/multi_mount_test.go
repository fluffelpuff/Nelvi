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

// A public page placeholder contains no app ID, and the gateway has to
// resolve *every* node the renderer can nest (not just the legacy block tree).
func TestComposeMultipleMountSlotsUseActivePublication(t *testing.T) {
	s, _, err := store.Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org := store.DefaultOrganizationID
	site, err := s.CreateComposeSite(context.Background(), org, "Multi-app", "multi-app")
	if err != nil {
		t.Fatal(err)
	}
	doc := json.RawMessage(`{"version":3,"nodes":[
  {"type":"section","template":"section.default","children":[
   {"type":"card","template":"card.default","children":[{"type":"app","template":"app.inline","appId":"org.example.alpha","display":"inline","guestAllowed":true}]},
   {"type":"container","template":"container.default","children":[{"type":"app","template":"app.inline","appId":"org.example.alpha","display":"inline","visitorRegistrationAllowed":true}]}
  ]},
  {"type":"layout","template":"layout.stack","children":[{"type":"app","template":"app.inline","appId":"org.example.beta","display":"inline"}]}
 ]}`)
	if _, err = s.CreateComposePage(context.Background(), org, site.ID, "/", "Home", doc); err != nil {
		t.Fatal(err)
	}
	if _, err = s.BindComposeDomain(context.Background(), org, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	for _, slot := range []string{"0/children/0/children/0", "0/children/1/children/0", "1/children/0"} {
		if _, _, _, _, ok := mustS1fResolvePublishedComposeAppAdmission(t, s, "localhost:4300", "/", slot); ok {
			t.Fatalf("unpublished slot %s admitted", slot)
		}
	}
	if _, err = s.BuildComposePublication(context.Background(), org, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	h := RoutedPublicHandler(t.TempDir(), "test", func() bool { return true }, s)
	for _, tc := range []struct {
		slot, app      string
		guest, visitor bool
	}{
		{"0/children/0/children/0", "org.example.alpha", true, true},
		{"0/children/1/children/0", "org.example.alpha", false, true},
		{"1/children/0", "org.example.beta", false, false},
	} {
		app, owner, guest, visitor, ok := mustS1fResolvePublishedComposeAppAdmission(t, s, "localhost:4300", "/", tc.slot)
		if !ok || app != tc.app || owner != org || guest != tc.guest || visitor != tc.visitor {
			t.Fatalf("Core slot %s mismatch: %s/%s %t/%t %t", tc.slot, app, owner, guest, visitor, ok)
		}
		public, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
		if !ok {
			t.Fatal("no public page")
		}
		if _, ok := locatePublishedAppSlot(public, tc.slot); !ok {
			t.Fatalf("gateway denied valid page slot %s", tc.slot)
		}
		req := httptest.NewRequest(http.MethodGet, "http://localhost:4300/_nelvi/compose/app-mount.json?path=%2F&slot="+strings.ReplaceAll(tc.slot, "/", "%2F"), nil)
		req.Host = "localhost:4300"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 401 || strings.Contains(rec.Body.String(), tc.app) || !strings.Contains(rec.Body.String(), `"guestConfigured"`) {
			t.Fatalf("gateway mount %s: %d %s", tc.slot, rec.Code, rec.Body.String())
		}
	}
	public, _ := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	for _, path := range []string{"0/children/0", "0/children/2", "0/children/1", "0/children/1/children/0/children/0", "1/children/1", "00/children/0/children/0", "1/columns/0/0", "../../0", "0/children/0/children/00"} {
		if _, ok := locatePublishedAppSlot(public, path); ok {
			t.Fatalf("forged gateway slot %q accepted", path)
		}
		if _, _, _, _, ok := mustS1fResolvePublishedComposeAppAdmission(t, s, "localhost:4300", "/", path); ok {
			t.Fatalf("forged Core slot %q accepted", path)
		}
	}
	if err = s.UnpublishComposeSite(context.Background(), org, site.ID, 1); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, ok := mustS1fResolvePublishedComposeAppAdmission(t, s, "localhost:4300", "/", "0/children/0/children/0"); ok {
		t.Fatal("unpublished Core slot accepted")
	}
	if _, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/"); ok {
		t.Fatal("unpublished public page accessible")
	}
}
