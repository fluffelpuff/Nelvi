package server

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"nelvi/internal/config"
	"nelvi/internal/store"
)

func openObservabilityTestServer(t *testing.T, cfg config.Config) *Server {
	t.Helper()
	data := t.TempDir()
	repo, _, err := store.Open(data, "admin", "test-password-123")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	cfg.DataDir = data
	cfg.BundleDir = filepath.Join(data, "bundles")
	srv, err := newTestServer(t, cfg, repo)
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

func TestMetricsRequireTokenOffLoopback(t *testing.T) {
	srv := openObservabilityTestServer(t, config.Config{MetricsEnabled: true, MetricsToken: "metrics-secret"})
	handler := srv.Handler()
	req := httptest.NewRequest(http.MethodGet, "http://nelvi.test/metrics", nil)
	req.RemoteAddr = "10.20.30.40:1234"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "http://nelvi.test/metrics", nil)
	req.RemoteAddr = "10.20.30.40:1234"
	req.Header.Set("Authorization", "Bearer metrics-secret")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "nelvi_node_info") {
		t.Fatalf("missing node metric: %s", rec.Body.String())
	}
}

func TestMetricsLoopbackWithoutToken(t *testing.T) {
	srv := openObservabilityTestServer(t, config.Config{MetricsEnabled: true})
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/metrics", nil)
	req.RemoteAddr = "127.0.0.1:4321"
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
}

func TestSecurityHeadersAndHSTS(t *testing.T) {
	srv := openObservabilityTestServer(t, config.Config{})
	req := httptest.NewRequest(http.MethodGet, "https://nelvi.test/healthz", nil)
	req.TLS = &tls.ConnectionState{}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	for _, header := range []string{"Content-Security-Policy", "Cross-Origin-Opener-Policy", "Cross-Origin-Resource-Policy", "Strict-Transport-Security", "X-Content-Type-Options"} {
		if rec.Header().Get(header) == "" {
			t.Fatalf("missing %s", header)
		}
	}
}

func TestWebSocketConnectionLimit(t *testing.T) {
	srv := openObservabilityTestServer(t, config.Config{WSMaxConnectionsPerIP: 2})
	if !srv.reserveWSIP("192.0.2.1") || !srv.reserveWSIP("192.0.2.1") {
		t.Fatal("expected first two reservations")
	}
	if srv.reserveWSIP("192.0.2.1") {
		t.Fatal("expected third reservation to fail")
	}
	srv.releaseWSIP("192.0.2.1")
	if !srv.reserveWSIP("192.0.2.1") {
		t.Fatal("expected reservation after release")
	}
}

func TestHTTPDynamicRateLimit(t *testing.T) {
	srv := openObservabilityTestServer(t, config.Config{HTTPRateLimitPerMinute: 60, HTTPRateLimitBurst: 1})
	handler := srv.Handler()
	request := func() int {
		req := httptest.NewRequest(http.MethodGet, "http://nelvi.test/_nelvi/files/not-a-ticket", nil)
		req.RemoteAddr = "192.0.2.44:1234"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code
	}
	if first := request(); first == http.StatusTooManyRequests {
		t.Fatalf("first request unexpectedly rate limited")
	}
	if second := request(); second != http.StatusTooManyRequests {
		t.Fatalf("expected second request to be rate limited, got %d", second)
	}
}
