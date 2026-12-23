package compose

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublicHandlerSafeDefaults(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<h1>Compose</h1>"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.js"), []byte("console.log('ok')"), 0600); err != nil {
		t.Fatal(err)
	}
	ready := false
	h := PublicHandler(dir, "1.0.0-rc.12.0", func() bool { return ready })
	cases := []struct {
		method, path string
		want         int
	}{
		{"GET", "/", 200}, {"GET", "/index.html", 200}, {"HEAD", "/main.js", 200},
		{"GET", "/_nelvi/compose/healthz", 200}, {"GET", "/_nelvi/compose/readyz", 503},
		{"GET", "/_nelvi/internal/secret", 404}, {"GET", "/_nelvi/apps/catalog", 404},
		{"GET", "/api/user", 404}, {"GET", "/ws", 404}, {"GET", "/.env", 404},
		{"GET", "/not-yet-published", 404}, {"GET", "/../../etc/passwd", 404},
		{"POST", "/", 405},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Errorf("%s %s: got %d want %d", tc.method, tc.path, w.Code, tc.want)
		}
		if !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "img-src 'self' data: https:") {
			t.Error("missing security header")
		}
	}
	ready = true
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/_nelvi/compose/readyz", nil))
	if w.Code != 200 {
		t.Fatalf("readiness after registration = %d", w.Code)
	}
}

func TestPublicServerDeliversCompressedScripts(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{"a.js": "plain", "a.js.gz": "packed", "b.js": "only plain"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h := PublicHandler(dir, "test", func() bool { return true })
	for _, c := range []struct{ path, accept, encoding, body string }{
		{"/a.js", "gzip, br", "gzip", "packed"}, {"/a.js", "", "", "plain"}, {"/b.js", "gzip", "", "only plain"},
	} {
		r := httptest.NewRequest(http.MethodGet, c.path, nil)
		r.Header.Set("Accept-Encoding", c.accept)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 || w.Header().Get("Content-Encoding") != c.encoding || w.Body.String() != c.body || !strings.Contains(w.Header().Get("Content-Type"), "javascript") {
			t.Errorf("%+v: %d %v %q", c, w.Code, w.Header(), w.Body.String())
		}
	}
}
