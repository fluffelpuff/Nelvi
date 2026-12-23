package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"nelvi/internal/config"
	"nelvi/internal/protocol"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/store"
)

func TestRuntimeSessionCreateSelectsProviderAndRoutesCreate(t *testing.T) {
	providerServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/_nelvi/runtime/v1/sessions" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "NelviService 0123456789abcdef0123456789abcdef" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(runtimeprovider.ProviderResponse{State: runtimeprovider.SessionRunning, Attachment: map[string]any{"surfaceId": "surface-1"}})
	}))
	defer providerServer.Close()

	repo, _, err := store.Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	cfg := config.Config{ServiceToken: "0123456789abcdef0123456789abcdef", RuntimeProviderTimeout: 45 * time.Second, RuntimeRequestTimeout: 2 * time.Second, BundleDir: t.TempDir(), DataDir: t.TempDir(), EventReplayCapacity: 32}
	s, err := newTestServer(t, cfg, repo)
	if err != nil {
		t.Fatal(err)
	}
	s.runtime = runtimeprovider.NewLocal()
	s.runtimeClient = runtimeprovider.Client{Token: cfg.ServiceToken, HTTP: providerServer.Client()}
	_, err = s.runtime.RegisterProvider(context.Background(), runtimeprovider.Provider{ID: "native-1", NodeID: "native-node", Kind: "runtime-test", Version: "1", Endpoint: providerServer.URL, Capabilities: []string{"process.native", "display.wayland"}, MaxSessions: 2})
	if err != nil {
		t.Fatal(err)
	}

	params, _ := json.Marshal(map[string]any{"runtimeKind": "runtime-test", "capabilities": []string{"process.native", "display.wayland"}, "appId": "org.example.test"})
	rc := &requestContext{Context: context.Background(), server: s, request: protocol.Request{ID: "runtime-create", Method: "runtime.sessions.create", Params: params}, startedAt: time.Now().UTC()}
	admin, ok := mustContextualUserRead(t, repo, mustListUsers(t, repo)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("admin missing")
	}
	result, handled := s.dispatchRuntimeProviders(rc, admin)
	if !handled {
		t.Fatal("runtime request was not handled")
	}
	if !result.response.OK {
		t.Fatalf("runtime create failed: %#v", result.response.Error)
	}
	session, ok := result.response.Result.(runtimeprovider.Session)
	if !ok {
		t.Fatalf("unexpected result type %T", result.response.Result)
	}
	if session.ProviderID != "native-1" || session.State != runtimeprovider.SessionRunning || session.Attachment["surfaceId"] != "surface-1" {
		t.Fatalf("session=%#v", session)
	}
}

func TestNativeRuntimeResizeValidatesBeforeProviderCall(t *testing.T) {
	var calls int
	providerServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/_nelvi/runtime/v1/sessions/native-session/actions" {
			t.Errorf("path=%q", r.URL.Path)
		}
		var in runtimeprovider.ActionRequest
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
		}
		if in.Action != "resize" || in.Payload["width"] != float64(1280) || in.Payload["height"] != float64(720) {
			t.Errorf("payload=%#v", in)
		}
		_ = json.NewEncoder(w).Encode(runtimeprovider.ProviderResponse{State: runtimeprovider.SessionRunning})
	}))
	defer providerServer.Close()
	repo, _, err := store.Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	cfg := config.Config{NativeFixtureStreamEnabled: true, ServiceToken: "0123456789abcdef0123456789abcdef", RuntimeProviderTimeout: 45 * time.Second, RuntimeRequestTimeout: 2 * time.Second, BundleDir: t.TempDir(), DataDir: t.TempDir(), EventReplayCapacity: 32}
	s, err := newTestServer(t, cfg, repo)
	if err != nil {
		t.Fatal(err)
	}
	s.runtime = runtimeprovider.NewLocal()
	s.runtimeClient = runtimeprovider.Client{Token: cfg.ServiceToken, HTTP: providerServer.Client()}
	ctx := context.Background()
	user, ok, readErr96 := repo.Authenticate(context.Background(), "admin", "AdminPass123!")
	if readErr96 != nil {
		t.Fatal(readErr96)
	}
	if !ok {
		t.Fatal("admin authentication failed")
	}
	user.OrganizationID = store.DefaultOrganizationID
	_, err = s.runtime.RegisterProvider(ctx, runtimeprovider.Provider{ID: "native-1", NodeID: "native-node", Kind: "native-linux", Version: "1", Endpoint: providerServer.URL, Capabilities: []string{"display.wayland"}, MaxSessions: 2, Metadata: map[string]any{"developmentFixture": true}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.runtime.CreateSession(ctx, runtimeprovider.Session{ID: "native-session", ProviderID: "native-1", RuntimeKind: "native-linux", OrganizationID: store.DefaultOrganizationID, UserID: user.ID, AppID: "org.nelvi.dev.native-fixture", State: runtimeprovider.SessionRunning})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		width, height any
		ok            bool
	}{{800.5, 500, false}, {99999, 500, false}, {1280, 720, true}} {
		params, _ := json.Marshal(map[string]any{"sessionId": "native-session", "payload": map[string]any{"width": tc.width, "height": tc.height}})
		rc := &requestContext{Context: ctx, server: s, request: protocol.Request{ID: "resize", Method: "runtime.sessions.resize", Params: params}, startedAt: time.Now().UTC()}
		result, handled := s.dispatchRuntimeProviders(rc, user)
		if !handled || result.response.OK != tc.ok {
			t.Fatalf("%v: handled=%v response=%#v", tc, handled, result.response.Error)
		}
	}
	if calls != 1 {
		t.Fatalf("provider calls=%d, want 1", calls)
	}
}
