package server

import (
	"bytes"
	"context"
	"encoding/json"
	"nelvi/internal/nar"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nelvi/internal/config"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/store"
)

func TestRuntimeReconcileFailsSessionsForStaleProvider(t *testing.T) {
	repo, _, err := store.Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	cfg := config.Config{ServiceToken: "0123456789abcdef0123456789abcdef", RuntimeProviderTimeout: 50 * time.Millisecond, RuntimeReconcileInterval: 20 * time.Millisecond, BundleDir: t.TempDir(), DataDir: t.TempDir(), EventReplayCapacity: 32}
	s, err := newTestServer(t, cfg, repo)
	if err != nil {
		t.Fatal(err)
	}
	s.runtime = runtimeprovider.NewLocal()
	p, err := s.runtime.RegisterProvider(context.Background(), runtimeprovider.Provider{ID: "stale", NodeID: "stale-node", Kind: "native-linux", Version: "1", Endpoint: "http://stale:8090", Capabilities: []string{"process.native"}, LastSeenAt: time.Now().UTC().Add(-time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	session, err := s.runtime.CreateSession(context.Background(), runtimeprovider.Session{ProviderID: p.ID, RuntimeKind: p.Kind, OrganizationID: store.DefaultOrganizationID, UserID: "u", State: runtimeprovider.SessionRunning, RequiredCapabilities: []string{"process.native"}})
	if err != nil {
		t.Fatal(err)
	}

	s.reconcileRuntimeProviders(context.Background())
	session, err = s.runtime.GetSession(context.Background(), session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if session.State != runtimeprovider.SessionFailed || session.LastError != runtimeProviderUnavailableError {
		t.Fatalf("session=%#v", session)
	}
}

func TestInstalledNativeReconcileRevokedLoginAndRetry(t *testing.T) {
	repo := testStore(t)
	ctx := context.Background()
	s, err := newTestServer(t, config.Config{ServiceToken: "native-egress-test-service-token-123456", BundleDir: t.TempDir(), DataDir: t.TempDir(), EventReplayCapacity: 32, RuntimeProviderTimeout: time.Minute, RuntimeRequestTimeout: time.Second}, repo)
	if err != nil {
		t.Fatal(err)
	}
	s.runtime = runtimeprovider.NewLocal()
	d := nar.NewDocument(nar.FormatApp, "org.example.editor", "1.0.0", "Editor")
	d.Permissions = []string{"org.example.editor.launch", "nelvi.runtime.use"}
	d.App = &nar.AppSpec{Type: nar.AppTypeNativeLinux, Native: &nar.NativeAppSpec{Image: "registry.example/editor@sha256:" + strings.Repeat("a", 64), CPUMilli: 1000, MemoryMiB: 1024, PIDs: 256, Network: "public-internet", Persistence: "none"}, LaunchPermission: d.Permissions[0], Targets: []string{"workspace"}, Windows: []nar.WindowDefinition{{ID: "main", Title: "Editor", Initial: true}}}
	raw, err := nar.Encode(d)
	if err != nil {
		t.Fatal(err)
	}
	installed, err := s.narStore.InstallArtifact("editor.napp", raw)
	if err != nil {
		t.Fatal(err)
	}
	user, ok := mustContextualUserRead(t, repo, mustListUsers(t, repo)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("missing admin")
	}
	if _, err = repo.AssignOrganizationBundle(context.Background(), user.OrganizationID, installed.ID, installed.BundleID, true); err != nil {
		t.Fatal(err)
	}
	resolved, err := s.narStore.AppComponent(d.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	_, auth, err := repo.CreateSession(context.Background(), user.ID, "native test", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	var statusCalls atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req runtimeprovider.ActionRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("invalid action")
			return
		}
		if req.Action == runtimeprovider.NativeSessionStatusAction {
			statusCalls.Add(1)
			_ = json.NewEncoder(w).Encode(runtimeprovider.ProviderResponse{State: runtimeprovider.SessionTerminated})
			return
		}
		if req.Action != "terminate" {
			t.Error("unexpected action")
		}
		n := calls.Add(1)
		if n == 1 {
			http.Error(w, "unavailable", 503)
			return
		}
		if n == 2 {
			_ = json.NewEncoder(w).Encode(runtimeprovider.ProviderResponse{State: runtimeprovider.SessionRunning})
			return
		}
		_ = json.NewEncoder(w).Encode(runtimeprovider.ProviderResponse{State: runtimeprovider.SessionTerminated})
	}))
	defer mock.Close()
	s.runtimeClient = runtimeprovider.Client{HTTP: mock.Client()}
	p, err := s.runtime.RegisterProvider(ctx, runtimeprovider.Provider{ID: "native", NodeID: "native-node", Kind: "native-linux", Version: "1", Endpoint: mock.URL, Capabilities: installedNativeCapabilities()})
	if err != nil {
		t.Fatal(err)
	}
	item, err := s.runtime.CreateSession(ctx, runtimeprovider.Session{ProviderID: p.ID, RuntimeKind: p.Kind, OrganizationID: user.OrganizationID, UserID: user.ID, AppID: d.ID, State: runtimeprovider.SessionRunning, RequiredCapabilities: installedNativeCapabilities(), Native: &runtimeprovider.NativeAppBinding{BundleID: installed.BundleID, ArtifactSHA256: resolved.Component.SHA256, AppInstanceID: "instance", WindowID: "window", WindowType: "main", AuthSessionSHA256: nativeAuthDigest(auth.ID), Spec: *d.App.Native}})
	if err != nil {
		t.Fatal(err)
	}
	assertState := func(want string, count int32) {
		t.Helper()
		got, err := s.runtime.GetSession(ctx, item.ID)
		if err != nil || got.State != want || calls.Load() != count {
			t.Fatalf("state=%s calls=%d err=%v", got.State, calls.Load(), err)
		}
	}
	s.reconcileRuntimeProviders(ctx)
	assertState(runtimeprovider.SessionRunning, 0)
	if err := s.nativeEgressAuthorized(ctx, item); err != nil {
		t.Fatal(err)
	}
	// Exercise the real Core HTTP handler and the canonical service client.
	authority := httptest.NewServer(s.Handler())
	defer authority.Close()
	client := runtimeprovider.ControllerClient{CoreURL: authority.URL, Token: s.cfg.ServiceToken, HTTP: authority.Client()}
	if err := client.AuthorizeNativeEgress(ctx, item); err != nil {
		t.Fatal(err)
	}
	unauthenticated := client
	unauthenticated.Token = "wrong"
	if unauthenticated.AuthorizeNativeEgress(ctx, item) == nil {
		t.Fatal("unauthenticated egress allowed")
	}
	for _, body := range []string{`{"id":"invalid"}`, `{} {}`, `{"unexpected":true}`, strings.Repeat(" ", 17000)} {
		req, _ := http.NewRequest(http.MethodPost, authority.URL+runtimeprovider.NativeEgressAuthorizationPath, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "NelviService "+s.cfg.ServiceToken)
		res, err := authority.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("malformed request status: %d", res.StatusCode)
		}
	}
	for _, kind := range []string{"provider", "window", "tenant", "offline", "state"} {
		other := item
		binding := *item.Native
		other.Native = &binding
		switch kind {
		case "provider":
			other.ProviderID = "other"
		case "window":
			binding.WindowID = "other"
		case "tenant":
			other.OrganizationID = "other"
		case "offline":
			binding.Spec.Network = "none"
		case "state":
			other.State = runtimeprovider.SessionSuspended
		}
		if s.nativeEgressAuthorized(ctx, other) == nil {
			t.Fatalf("egress accepted wrong %s", kind)
		}
		if client.AuthorizeNativeEgress(ctx, other) == nil {
			t.Fatalf("HTTP accepted wrong %s", kind)
		}
	}
	if revoked, err := repo.RevokeSession(context.Background(), auth.ID); err != nil || !revoked {
		t.Fatal("revoke failed")
	}
	if s.nativeEgressAuthorized(ctx, item) == nil {
		t.Fatal("egress accepted revoked login")
	}
	if client.AuthorizeNativeEgress(ctx, item) == nil {
		t.Fatal("HTTP accepted revoked login")
	}
	// A separate login for the same user must not preserve this session.
	_, other, err := repo.CreateSession(context.Background(), user.ID, "other login", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for i := int32(1); i <= 3; i++ {
		s.reconcileRuntimeProviders(ctx)
		want := runtimeprovider.SessionFailed
		if i == 3 {
			want = runtimeprovider.SessionTerminated
		}
		assertState(want, i)
	}
	s.reconcileRuntimeProviders(ctx)
	assertState(runtimeprovider.SessionTerminated, 3)
	// An interrupted create remains a cleanup obligation even with an active login.
	item.ID = ""
	item.State = runtimeprovider.SessionPending
	item.Native.AuthSessionSHA256 = nativeAuthDigest(other.ID)
	item, err = s.runtime.CreateSession(ctx, item)
	if err != nil {
		t.Fatal(err)
	}
	// No provider: fail the logical session, but do not claim physical removal.
	if err := s.runtime.RemoveProvider(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	s.reconcileRuntimeProviders(ctx)
	assertState(runtimeprovider.SessionFailed, 3)
	if _, err := s.runtime.RegisterProvider(ctx, p); err != nil {
		t.Fatal(err)
	}
	s.reconcileRuntimeProviders(ctx)
	assertState(runtimeprovider.SessionTerminated, 4)
	// An authorized running session whose provider reports a missing container
	// must not remain running or be recreated without a new launch.
	p.Capabilities = append(p.Capabilities, runtimeprovider.NativeSessionStatusCapability)
	if _, err := s.runtime.RegisterProvider(ctx, p); err != nil {
		t.Fatal(err)
	}
	item.ID = ""
	item.State = runtimeprovider.SessionRunning
	item, err = s.runtime.CreateSession(ctx, item)
	if err != nil {
		t.Fatal(err)
	}
	s.reconcileRuntimeProviders(ctx)
	assertState(runtimeprovider.SessionTerminated, 5)
	if statusCalls.Load() != 1 {
		t.Fatalf("status calls=%d", statusCalls.Load())
	}
}

func TestNativeReconcileMovesPastTimedOutSession(t *testing.T) {
	ctx := context.Background()
	s, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), DataDir: t.TempDir(), EventReplayCapacity: 32, RuntimeProviderTimeout: time.Minute}, testStore(t))
	if err != nil {
		t.Fatal(err)
	}
	s.runtime = runtimeprovider.NewLocal()
	first := "session-" + strings.Repeat("1", 24)
	second := "session-" + strings.Repeat("2", 24)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, first) {
			time.Sleep(2200 * time.Millisecond)
			return
		}
		_ = json.NewEncoder(w).Encode(runtimeprovider.ProviderResponse{State: runtimeprovider.SessionTerminated})
	}))
	defer mock.Close()
	s.runtimeClient = runtimeprovider.Client{HTTP: mock.Client()}
	p, err := s.runtime.RegisterProvider(ctx, runtimeprovider.Provider{ID: "p", NodeID: "node", Kind: "native-linux", Endpoint: mock.URL, Capabilities: installedNativeCapabilities()})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{first, second} {
		_, err = s.runtime.CreateSession(ctx, runtimeprovider.Session{ID: id, ProviderID: p.ID, RuntimeKind: p.Kind, OrganizationID: "org", UserID: "user", AppID: "example.app", State: runtimeprovider.SessionFailed, RequiredCapabilities: p.Capabilities, Native: &runtimeprovider.NativeAppBinding{BundleID: "bundle", ArtifactSHA256: strings.Repeat("a", 64), AuthSessionSHA256: strings.Repeat("b", 64), AppInstanceID: id, WindowID: id, WindowType: "main", Spec: nar.NativeAppSpec{Image: "registry.example/app@sha256:" + strings.Repeat("c", 64), CPUMilli: 500, MemoryMiB: 512, PIDs: 128, Network: "none", Persistence: "none"}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	s.reconcileInstalledNativeSessions(ctx)
	item, err := s.runtime.GetSession(ctx, second)
	if err != nil || item.State != runtimeprovider.SessionFailed {
		t.Fatalf("unexpected first tick: %s %v", item.State, err)
	}
	s.reconcileInstalledNativeSessions(ctx)
	item, err = s.runtime.GetSession(ctx, second)
	if err != nil || item.State != runtimeprovider.SessionTerminated {
		t.Fatalf("second session starved: %s %v", item.State, err)
	}
}

func TestNativeInventoryOnlyCleansAuthoritativelyAbsentSessions(t *testing.T) {
	ctx := context.Background()
	repo := testStore(t)
	s, e := newTestServer(t, config.Config{NativeInstalledProviderEnabled: true, RuntimeProviderTimeout: time.Minute, ServiceToken: "native-inventory-test-service-token-123456", BundleDir: t.TempDir(), DataDir: t.TempDir(), EventReplayCapacity: 32}, repo)
	if e != nil {
		t.Fatal(e)
	}
	s.runtime = runtimeprovider.NewLocal()
	missing := "session-" + strings.Repeat("b", 24)
	active := "session-" + strings.Repeat("a", 24)
	removed := make(chan string, 4)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/inventory") {
			rows := []runtimeprovider.NativeContainerIdentity{{SessionID: missing}, {SessionID: active}}
			_ = json.NewEncoder(w).Encode(runtimeprovider.ProviderResponse{NativeInventory: &rows})
			return
		}
		removed <- r.URL.Path
		_ = json.NewEncoder(w).Encode(runtimeprovider.ProviderResponse{State: runtimeprovider.SessionTerminated})
	}))
	defer mock.Close()
	s.runtimeClient = runtimeprovider.Client{HTTP: mock.Client()}
	p, e := s.runtime.RegisterProvider(ctx, runtimeprovider.Provider{ID: "managed", NodeID: "managed", Kind: "native-linux", Endpoint: mock.URL, Capabilities: []string{runtimeprovider.NativeInventoryCapability}, Metadata: map[string]any{"managedNative": true}})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.runtime.CreateSession(ctx, runtimeprovider.Session{ID: active, ProviderID: p.ID, RuntimeKind: p.Kind, OrganizationID: "org", UserID: "user", State: runtimeprovider.SessionRunning}); e != nil {
		t.Fatal(e)
	}
	s.reconcileNativeInventory(ctx, []runtimeprovider.Provider{p})
	if len(removed) != 1 {
		t.Fatalf("unexpected removal count: %d", len(removed))
	}
	if path := <-removed; !strings.Contains(path, missing) {
		t.Fatalf("unexpected removal: %s", path)
	}
}
