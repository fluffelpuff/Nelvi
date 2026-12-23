package compose

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nelvi/internal/store"
)

// The Nexa VM needs WebAssembly and a blob worker, but no answer may allow eval.
func TestComposeCSPAllowsOnlyTheNexaVM(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"index.html", "main-ABC12345.js", "worker-ABC12345.js"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"/", "/main-ABC12345.js", "/worker-ABC12345.js", "/missing.js"} {
		w := httptest.NewRecorder()
		PublicHandler(dir, "test", func() bool { return true }).ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		policy := w.Header().Get("Content-Security-Policy")
		if strings.Contains(policy, " 'unsafe-eval'") {
			t.Fatalf("%s allows eval: %s", path, policy)
		}
		for _, token := range []string{"script-src 'self' 'wasm-unsafe-eval';", "worker-src 'self' blob:;", "frame-ancestors 'none'", "frame-src 'none'", "object-src 'none'"} {
			if !strings.Contains(policy, token) {
				t.Fatalf("%s: missing %s in %s", path, token, policy)
			}
		}
	}
}

// Until the Core has compiled a page, for example right after an update, the
// visitor is asked to wait instead of being told that the page does not exist.
func TestPageWithoutProgramIsNotReady(t *testing.T) {
	fixture := routingFixture{hosts: map[string]bool{"shop.example.test": true}, pages: map[string]store.ComposePublicPage{"/": {Path: "/", Title: "Start"}}}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "http://shop.example.test/_nelvi/compose/page.json?path=/", nil)
	RoutedPublicHandler(t.TempDir(), "test", func() bool { return true }, fixture).ServeHTTP(w, r)
	if w.Code != 503 || w.Header().Get("Retry-After") == "" {
		t.Fatalf("HTTP %d %v", w.Code, w.Header())
	}
}
