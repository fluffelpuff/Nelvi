package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nelvi/internal/config"
)

func TestStaticHandlerDoesNotHideMissingAssetsBehindSPA(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("<!doctype html><title>Nelvi</title>"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Server{cfg: config.Config{StaticDir: root}}

	missing := httptest.NewRequest(http.MethodGet, "/styles.css", nil)
	missingRR := httptest.NewRecorder()
	s.staticHandler().ServeHTTP(missingRR, missing)
	if missingRR.Code != http.StatusNotFound {
		t.Fatalf("missing static asset status = %d, want 404", missingRR.Code)
	}
	if strings.Contains(missingRR.Body.String(), "<title>Nelvi</title>") {
		t.Fatal("missing static asset was incorrectly served the SPA index")
	}

	navigation := httptest.NewRequest(http.MethodGet, "/settings", nil)
	navigationRR := httptest.NewRecorder()
	s.staticHandler().ServeHTTP(navigationRR, navigation)
	if navigationRR.Code != http.StatusOK || !strings.Contains(navigationRR.Body.String(), "<title>Nelvi</title>") {
		t.Fatalf("extensionless SPA navigation did not fall back to index: status=%d body=%q", navigationRR.Code, navigationRR.Body.String())
	}
}

func TestShellCSPForbidsInlineScriptAttributes(t *testing.T) {
	s := &Server{}
	h := s.securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/", nil))
	csp := rr.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src-attr 'none'") {
		t.Fatalf("shell CSP does not explicitly block inline event attributes: %q", csp)
	}
	if !strings.Contains(csp, "worker-src 'self'") {
		t.Fatalf("shell CSP does not restrict workers to self: %q", csp)
	}
}

func TestStaticHandlerDoesNotCachePwaVersionControlFiles(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"ngsw.json", "ngsw-worker.js", "safety-worker.js"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("pwa"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{cfg: config.Config{StaticDir: root}}
	for _, name := range []string{"ngsw.json", "ngsw-worker.js", "safety-worker.js"} {
		rr := httptest.NewRecorder()
		s.staticHandler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/"+name, nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", name, rr.Code)
		}
		if got := rr.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("%s Cache-Control = %q, want no-store", name, got)
		}
	}
}
