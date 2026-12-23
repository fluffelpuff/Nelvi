package compose

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestComposePublicAlwaysDeniesFrames(t *testing.T) {
	h := PublicHandler(t.TempDir(), "test", func() bool { return true })
	r := httptest.NewRequest(http.MethodGet, "http://localhost:4300/_nelvi/compose/healthz", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	policy := w.Header().Get("Content-Security-Policy")
	for _, expected := range []string{"frame-src 'none'", "frame-ancestors 'none'", "child-src 'none'"} {
		if !strings.Contains(policy, expected) {
			t.Fatalf("missing %s in %s", expected, policy)
		}
	}
}
