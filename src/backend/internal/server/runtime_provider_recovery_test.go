package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/store"
)

func TestNativeHostRecovery(t *testing.T) {
	ctx := context.Background()
	repo := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), DataDir: t.TempDir(), EventReplayCapacity: 32, RuntimeProviderTimeout: time.Minute, RuntimeRequestTimeout: time.Second, NativeInstalledProviderEnabled: true}, repo)
	if err != nil {
		t.Fatal(err)
	}
	s.runtime = runtimeprovider.NewLocal()
	doc := nar.NewDocument(nar.FormatApp, "org.example.editor", "1.0.0", "Editor")
	doc.Permissions = []string{"org.example.editor.launch", "nelvi.runtime.use"}
	doc.App = &nar.AppSpec{Type: nar.AppTypeNativeLinux, Native: &nar.NativeAppSpec{Image: "registry.example/editor@sha256:" + strings.Repeat("a", 64), CPUMilli: 1000, MemoryMiB: 1024, PIDs: 256, Network: "public-internet", Persistence: "user-profile"}, LaunchPermission: doc.Permissions[0], Targets: []string{"workspace"}, Windows: []nar.WindowDefinition{{ID: "main", Title: "Editor", Initial: true}}}
	raw, err := nar.Encode(doc)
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
	resolved, err := s.narStore.AppComponent(doc.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	_, auth, err := repo.CreateSession(context.Background(), user.ID, "native test", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	old := runtimeprovider.NativeLifecycle{BootID: "11111111-1111-1111-1111-111111111111", ControllerID: "controller-" + strings.Repeat("a", 24)}
	boot := "22222222-2222-2222-2222-222222222222"
	controller := "controller-" + strings.Repeat("b", 24)
	var item runtimeprovider.Session
	physical := runtimeprovider.SessionTerminated
	creates, activations, terminates := 0, 0, 0
	failActivation := true
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var response runtimeprovider.ProviderResponse
		switch {
		case strings.HasSuffix(r.URL.Path, "/inventory"):
			rows := []runtimeprovider.NativeContainerIdentity{}
			if physical != runtimeprovider.SessionTerminated {
				rows = append(rows, runtimeprovider.NativeContainerIdentity{SessionID: item.ID, OrganizationID: item.OrganizationID, UserID: item.UserID, AppID: item.AppID, ArtifactSHA256: item.Native.ArtifactSHA256, Image: item.Native.Spec.Image})
			}
			response.NativeInventory = &rows
		case strings.HasSuffix(r.URL.Path, "/sessions"):
			var launch runtimeprovider.Session
			if json.NewDecoder(r.Body).Decode(&launch) != nil || launch.State != runtimeprovider.SessionPending || !runtimeprovider.SameNativeSessionIdentity(launch, item) || launch.ID != item.ID {
				t.Error("recovery launch identity mismatch")
				http.Error(w, "bad", 400)
				return
			}
			generation := runtimeprovider.NativeLifecycle{BootID: boot, ControllerID: controller}
			if !s.nativeLifecycleAuthorized(ctx, runtimeprovider.NativeLifecycleAuthorization{ProviderID: launch.ProviderID, SessionID: launch.ID, Action: "create", Generation: generation, Expected: &launch}) {
				t.Error("Core rejected current fenced recovery create")
				http.Error(w, "denied", 403)
				return
			}
			creates++
			physical = runtimeprovider.SessionRunning
			response.State = physical
		default:
			var req runtimeprovider.ActionRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil {
				http.Error(w, "bad", 400)
				return
			}
			if req.Action != runtimeprovider.NativeSessionStatusAction {
				currentProvider, e := s.runtime.GetProvider(ctx, item.ProviderID)
				if e != nil {
					t.Error(e)
					http.Error(w, "provider", 503)
					return
				}
				proof := runtimeprovider.NativeLifecycleAuthorization{ProviderID: item.ProviderID, SessionID: item.ID, Action: req.Action, Generation: runtimeprovider.NativeProviderLifecycle(currentProvider), Expected: req.NativeSession}
				if !s.nativeLifecycleAuthorized(ctx, proof) {
					t.Errorf("Core denied current fenced action %s", req.Action)
					http.Error(w, "denied", 403)
					return
				}
			}
			switch req.Action {
			case runtimeprovider.NativeSessionStatusAction, runtimeprovider.NativeStartupStatusAction:
				response.State = physical
			case "terminate":
				terminates++
				physical = runtimeprovider.SessionTerminated
				response.State = physical
			case "suspend":
				physical = runtimeprovider.SessionSuspended
				response.State = physical
			case "start":
				physical = runtimeprovider.SessionRunning
				response.State = physical
			case runtimeprovider.NativeEgressActivationAction:
				activations++
				current, e := s.runtime.GetSession(ctx, item.ID)
				if e != nil || current.State != runtimeprovider.SessionRunning || current.NativeLifecycle.RecoveryTarget != runtimeprovider.SessionRunning || req.NativeSession == nil || req.NativeSession.NativeLifecycle.BootID != boot {
					t.Error("egress activated without durable target generation")
				}
				if failActivation {
					http.Error(w, "temporarily unavailable", 503)
					return
				}
				response.State = physical
			default:
				t.Errorf("unexpected action %s", req.Action)
				http.Error(w, "bad", 400)
				return
			}
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer mock.Close()
	s.runtimeClient = runtimeprovider.Client{HTTP: mock.Client()}
	p := runtimeprovider.Provider{ID: "managed", NodeID: "managed-node", Kind: "native-linux", Endpoint: mock.URL, Capabilities: append(installedNativeCapabilities(), runtimeprovider.NativeSessionStatusCapability, runtimeprovider.NativeInventoryCapability, runtimeprovider.NativePublicInternetCapability), Metadata: map[string]any{"managedNative": true, "nativeBootId": old.BootID, "nativeControllerId": old.ControllerID}}
	p, err = s.runtime.RegisterProvider(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	item, err = s.runtime.CreateSession(ctx, runtimeprovider.Session{ProviderID: p.ID, RuntimeKind: p.Kind, OrganizationID: user.OrganizationID, UserID: user.ID, AppID: doc.ID, State: runtimeprovider.SessionRunning, RequiredCapabilities: installedNativeCapabilities(), NativeLifecycle: old, Native: &runtimeprovider.NativeAppBinding{BundleID: installed.BundleID, ArtifactSHA256: resolved.Component.SHA256, AppInstanceID: "instance", WindowID: "window", WindowType: "main", AuthSessionSHA256: nativeAuthDigest(auth.ID), Spec: *doc.App.Native}})
	if err != nil {
		t.Fatal(err)
	}
	// A stale heartbeat alone must not release resources or restart the app.
	s.failRuntimeSessionsForProvider(ctx, p.ID, runtimeProviderUnavailableError)
	got, err := s.runtime.GetSession(ctx, item.ID)
	if err != nil || got.State != runtimeprovider.SessionRunning {
		t.Fatal(got.State, err)
	}
	p.Metadata["nativeBootId"] = boot
	p.Metadata["nativeControllerId"] = controller
	if _, err = s.runtime.RegisterProvider(ctx, p); err != nil {
		t.Fatal(err)
	}
	s.reconcileRuntimeProviders(ctx)
	got, err = s.runtime.GetSession(ctx, item.ID)
	if err != nil || got.State != runtimeprovider.SessionRunning || got.NativeLifecycle.RecoveryTarget != runtimeprovider.SessionRunning || creates != 1 || activations != 1 {
		t.Fatalf("interrupted recovery: %+v %v creates=%d activation=%d", got.NativeLifecycle, err, creates, activations)
	}
	failActivation = false
	s.reconcileRuntimeProviders(ctx)
	got, err = s.runtime.GetSession(ctx, item.ID)
	if err != nil || got.NativeLifecycle.BootID != boot || got.NativeLifecycle.RecoveryTarget != "" || creates != 1 || activations != 2 {
		t.Fatalf("recovery not completed: %+v %v creates=%d activation=%d", got.NativeLifecycle, err, creates, activations)
	}
	// A delayed RPC from the prior Core row revision cannot resize or terminate a newer session.
	currentProvider, e := s.runtime.GetProvider(ctx, p.ID)
	if e != nil {
		t.Fatal(e)
	}
	currentProof := runtimeprovider.NativeLifecycleAuthorization{ProviderID: p.ID, SessionID: item.ID, Action: "resize", Generation: runtimeprovider.NativeProviderLifecycle(currentProvider)}
	expected := runtimeprovider.NativeActionSnapshot(currentProvider, got)
	currentProof.Expected = &expected
	if !s.nativeLifecycleAuthorized(ctx, currentProof) {
		t.Fatal("current revision not authorized")
	}
	stale := expected
	stale.UpdatedAt = stale.UpdatedAt.Add(-time.Second)
	currentProof.Expected = &stale
	if s.nativeLifecycleAuthorized(ctx, currentProof) {
		t.Fatal("stale row revision accepted")
	}
	currentProof.Expected = &expected
	currentProof.Generation.ControllerID = old.ControllerID
	if s.nativeLifecycleAuthorized(ctx, currentProof) {
		t.Fatal("stale controller generation accepted")
	}
	// A controller-only restart plus an ordinary process exit must never recreate.
	physical = runtimeprovider.SessionTerminated
	p.Metadata["nativeControllerId"] = "controller-" + strings.Repeat("c", 24)
	if _, err = s.runtime.RegisterProvider(ctx, p); err != nil {
		t.Fatal(err)
	}
	s.reconcileRuntimeProviders(ctx)
	s.reconcileRuntimeProviders(ctx)
	got, err = s.runtime.GetSession(ctx, item.ID)
	if err != nil || got.State != runtimeprovider.SessionTerminated || creates != 1 || terminates != 1 {
		t.Fatalf("ordinary exit recreated: %s %v creates=%d terminates=%d", got.State, err, creates, terminates)
	}
}
