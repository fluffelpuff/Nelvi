package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"nelvi/internal/config"
)

func TestServiceHostCallRequiresActivePerInstanceCredential(t *testing.T) {
	db := testStore(t)
	srv, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), StaticDir: t.TempDir(), EventReplayCapacity: 32}, db)
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, token string) int {
		request := httptest.NewRequest(method, "/_nelvi/internal/services/host-call", strings.NewReader(`{"method":"data.get","params":{"key":"x"}}`))
		request.Header.Set("Content-Type", "application/json")
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		response := httptest.NewRecorder()
		srv.Handler().ServeHTTP(response, request)
		return response.Code
	}
	if status := call(http.MethodGet, ""); status != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d", status)
	}
	if status := call(http.MethodPost, ""); status != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d", status)
	}
	if status := call(http.MethodPost, "0123456789abcdef0123456789abcdef"); status != http.StatusUnauthorized {
		t.Fatalf("inactive token status = %d", status)
	}
}
