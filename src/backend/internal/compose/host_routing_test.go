package compose

import (
	"context"
	"encoding/json"
	"nelvi/internal/store"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type routingFixture struct {
	hosts map[string]bool
	pages map[string]store.ComposePublicPage
}

func (f routingFixture) ResolveComposeHost(_ context.Context, host string) (store.ComposeSite, bool, error) {
	if f.hosts[host] {
		return store.ComposeSite{ID: "site-test"}, true, nil
	}
	return store.ComposeSite{}, false, nil
}
func (f routingFixture) PublicComposePageByHost(_ context.Context, host, p string) (store.ComposePublicPage, bool, error) {
	if !f.hosts[host] {
		return store.ComposePublicPage{}, false, nil
	}
	page, ok := f.pages[p]
	return page, ok, nil
}
func TestRoutedPublicHostAndProxySafety(t *testing.T) {
	dir := t.TempDir()
	for file, content := range map[string]string{"index.html": "<h1>Public shell</h1>", "main.js": "console.log('safe')"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	page := store.ComposePublicPage{SiteName: "Example", Path: "/", Title: "Start", Program: []byte("NXBF"), Document: store.ComposeDocument{Version: 3, Nodes: []store.ComposeNode{{Type: "heading", Level: 1, Text: "Visible"}}}}
	fixture := routingFixture{hosts: map[string]bool{"shop.example.test:8443": true}, pages: map[string]store.ComposePublicPage{"/": page, "/about": {SiteName: "Example", Path: "/about", Title: "About", Program: []byte("NXBF"), Document: page.Document}}}
	h := RoutedPublicHandler(dir, "test", func() bool { return true }, fixture)
	cases := []struct {
		host, forwarded, path string
		code                  int
	}{
		{"shop.example.test:8443", "", "/", 200},
		{"shop.example.test:8443", "", "/about", 200},
		{"shop.example.test:8443", "", "/main.js", 200},
		{"shop.example.test:8443", "", "/_nelvi/compose/page.json?path=/about", 200},
		{"shop.example.test:8443", "", "/_nelvi/compose/page.json?path=/draft", 404},
		{"shop.example.test:8443", "", "/draft", 404},
		{"shop.example.test:8443", "", "/../", 404},
		{"localhost:4300", "", "/", 404},
		{"unknown.example.test", "shop.example.test:8443", "/", 404},
		{"invalid_host", "", "/", 404},
		{"shop.example.test:8443", "", "/_nelvi/secrets", 404},
		{"other.example.test", "", "/_nelvi/compose/healthz", 200},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodGet, "http://localhost"+c.path, nil)
		r.Host = c.host
		r.Header.Set("X-Forwarded-Host", c.forwarded)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.code {
			t.Errorf("%s %s -> %d, want %d", c.host, c.path, w.Code, c.code)
		}
		if w.Header().Get("Content-Security-Policy") == "" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s %s: missing security headers", c.host, c.path)
		}
		if strings.Contains(c.path, "page.json?path=/about") && w.Code == 200 {
			var decoded store.ComposePublicPage
			if err := json.Unmarshal(w.Body.Bytes(), &decoded); err != nil || decoded.Title != "About" {
				t.Fatalf("bad JSON page: %v %+v", err, decoded)
			}
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("snapshot JSON cached")
			}
		}
	}
	// A bound, verified host with no publication must not get even the shell.
	empty := RoutedPublicHandler(dir, "test", func() bool { return true }, routingFixture{hosts: fixture.hosts})
	r := httptest.NewRequest("GET", "http://localhost/", nil)
	r.Host = "shop.example.test:8443"
	w := httptest.NewRecorder()
	empty.ServeHTTP(w, r)
	if w.Code != 404 {
		t.Fatalf("draft-only host shell: %d", w.Code)
	}
}

// Exercise the actual persisted Store -> public HTTP path; a verified host
// alone must never expose an editable draft.
func TestRoutedPublicStoreIntegration(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html>Public runtime</html>"), 0600); err != nil {
		t.Fatal(err)
	}
	stateDir := t.TempDir()
	s, _, err := store.Open(stateDir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, err := s.CreateOrganization(context.Background(), "Public Company", "public-company")
	if err != nil {
		t.Fatal(err)
	}
	site, err := s.CreateComposeSite(context.Background(), org.ID, "Company", "company")
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Home", json.RawMessage(`{"version":3,"nodes":[{"type":"heading","template":"heading.hero","level":1,"text":"Safe public content"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.BindComposeDomain(context.Background(), org.ID, site.ID, "localhost:4300")
	if err != nil {
		t.Fatal(err)
	}
	s.SetComposePageCompiler(sourceCompiler{})
	h := RoutedPublicHandler(dir, "rc23", func() bool { return true }, s)
	fetch := func(p string) (int, string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "http://localhost"+p, nil)
		r.Host = "localhost:4300"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, withProgram(w.Body.String())
	}
	if code, _ := fetch("/"); code != 404 {
		t.Fatalf("draft shell leaked: %d", code)
	}
	if code, _ := fetch("/_nelvi/compose/page.json?path=/"); code != 404 {
		t.Fatalf("draft JSON leaked: %d", code)
	}
	if _, err = s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	if code, html := fetch("/"); code != 200 || !strings.Contains(html, "Public runtime") {
		t.Fatalf("published SPA: %d %s", code, html)
	}
	if code, body := fetch("/_nelvi/compose/page.json?path=/"); code != 200 || !strings.Contains(body, "Safe public content") || strings.Contains(body, org.ID) {
		t.Fatalf("public API data: %d %s", code, body)
	}
	if code, _ := fetch("/private"); code != 404 {
		t.Fatalf("unknown page exposed: %d", code)
	}
	if err = s.RemoveComposeDomain(context.Background(), org.ID, site.ID, mustS1fListComposeDomains(t, s, org.ID, site.ID)[0].ID); err != nil {
		t.Fatal(err)
	}
	if code, _ := fetch("/"); code != 404 {
		t.Fatalf("removed domain still serves: %d", code)
	}
}
