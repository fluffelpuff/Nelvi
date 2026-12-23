package server

import "context"

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"nelvi/internal/config"
	"nelvi/internal/store"
)

func TestNARHTTPResourceRouteIsRemovedAndWebSocketRemainsAuthorized(t *testing.T) {
	db := testStore(t)
	srv, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), StaticDir: t.TempDir(), EventReplayCapacity: 32}, db)
	if err != nil {
		t.Fatal(err)
	}
	installNARReferenceBundle(t, srv)
	admin, ok := mustContextualUserRead(t, db, mustListUsers(t, db)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("admin context missing")
	}
	token, session, err := db.CreateSession(context.Background(), admin.ID, "nar-route-retirement", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost} {
		for _, resource := range []string{"ui.main", "worker.export", "locale.de-de"} {
			url := "/_nelvi/nar/apps/com.example.notes/" + resource
			req := httptest.NewRequest(method, url, nil)
			req.Header.Set("Authorization", "NelviSession "+token)
			response := httptest.NewRecorder()
			srv.Handler().ServeHTTP(response, req)
			// The global HTTP boundary rejects unknown POSTs (405); neither
			// response may return bytes from the retired NAR handler.
			expected := http.StatusNotFound
			if method == http.MethodPost {
				expected = http.StatusMethodNotAllowed
			}
			if response.Code != expected {
				t.Fatalf("retired HTTP %s %s: %d", method, resource, response.Code)
			}
		}
	}
	allowed := testAppResourceRPC(t, srv, admin, "apps.resources.get", "com.example.notes", "ui.main")
	if !allowed.OK {
		t.Fatalf("WebSocket program was denied: %+v", allowed.Error)
	}
	worker := testAppResourceRPC(t, srv, admin, "apps.resources.get", "com.example.notes", "worker.export")
	if worker.OK {
		t.Fatal("private worker exposed")
	}
	foreignOrg, err := db.CreateOrganization(context.Background(), "Foreign tenant", "foreign-resource-tenant")
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := db.CreateUserInOrganization(context.Background(), "foreign-resource-user", "Foreign", "user", "Password123!", nil, foreignOrg.ID, "member", nil)
	if err != nil {
		t.Fatal(err)
	}
	alien, ok := mustContextualUserRead(t, db, foreign.ID, foreignOrg.ID)
	if !ok {
		t.Fatal("foreign tenant context missing")
	}
	if result := testAppResourceRPC(t, srv, alien, "apps.resources.get", "com.example.notes", "ui.main"); result.OK {
		t.Fatal("cross-org program leaked")
	}
	if revoked, err := db.RevokeSession(context.Background(), session.ID); err != nil || !revoked {
		t.Fatal("session revoke failed")
	}
	if _, _, valid, readErr72 := db.ResolveSession(context.Background(), token); readErr72 != nil || (valid) {
		t.Fatal("revoked session remains valid")
	}
}
