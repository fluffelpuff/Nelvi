package server

import (
	"context"
	"nelvi/internal/config"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/store"
	"net/http/httptest"
	"testing"
	"time"
)

func TestNativeFixtureStreamOwnerAndState(t *testing.T) {
	repo, _, err := store.Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	cfg := config.Config{RuntimeProviderTimeout: 45 * time.Second, BundleDir: t.TempDir(), DataDir: t.TempDir(), EventReplayCapacity: 32}
	s, err := newTestServer(t, cfg, repo)
	if err != nil {
		t.Fatal(err)
	}
	s.runtime = runtimeprovider.NewLocal()
	ctx := context.Background()
	u, ok := mustContextualUserRead(t, repo, mustListUsers(t, repo)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("missing admin")
	}
	p, err := s.runtime.RegisterProvider(ctx, runtimeprovider.Provider{ID: "native-1", NodeID: "node-1", Kind: "native-linux", Endpoint: "http://runtime:8090", Capabilities: []string{"display.stream"}, Metadata: map[string]any{"developmentFixture": true}})
	if err != nil {
		t.Fatal(err)
	}
	session, err := s.runtime.CreateSession(ctx, runtimeprovider.Session{ProviderID: p.ID, RuntimeKind: p.Kind, AppID: "org.nelvi.dev.native-fixture", UserID: u.ID, OrganizationID: u.OrganizationID, State: runtimeprovider.SessionRunning})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := mustFixtureStreamRead(t, s, ctx, u, session.ID); ok {
		t.Fatal("fixture enabled by default")
	}
	s.cfg.NativeFixtureStreamEnabled = true
	if _, ok := mustFixtureStreamRead(t, s, ctx, u, session.ID); !ok {
		t.Fatal("owner denied")
	}
	foreign := u
	foreign.ID = "other-user"
	if _, ok := mustFixtureStreamRead(t, s, ctx, foreign, session.ID); ok {
		t.Fatal("other admin allowed")
	}
	session.State = runtimeprovider.SessionSuspended
	if _, err = s.runtime.UpdateSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	if _, ok := mustFixtureStreamRead(t, s, ctx, u, session.ID); ok {
		t.Fatal("suspended session allowed")
	}
	r := httptest.NewRequest("GET", "http://localhost/_nelvi/native-fixture/"+session.ID+"/stream", nil)
	r.Header.Set("Upgrade", "websocket")
	r.Header.Set("Sec-WebSocket-Version", "13")
	r.Header.Set("Origin", "https://evil.example")
	w := httptest.NewRecorder()
	s.handleNativeFixtureStream(w, r)
	if w.Code != 403 {
		t.Fatal("foreign origin allowed")
	}
}
