package server

import (
	"context"
	"encoding/json"
	"fmt"
	"nelvi/internal/buildinfo"
	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/runtimeprovider"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNativeManagedProviderPlan(t *testing.T) {
	p := runtimeprovider.Provider{ID: runtimeprovider.ManagedNativeProviderID("test"), Version: buildinfo.Version, Endpoint: runtimeprovider.ManagedNativeEndpoint, Metadata: map[string]any{"managedNative": true}}
	raw := []byte(fmt.Sprintf(`{"schema":"nelvi.host-runtime-plan/v1","instance":"test","release":%q,"managedNativeEgress":true}`, runningReleaseArtifact()))
	if !managedNativeProviderPlan(raw, p) {
		t.Fatal("managed provider rejected")
	}
	p.Endpoint = "http://other:8091"
	if managedNativeProviderPlan(raw, p) {
		t.Fatal("foreign endpoint accepted")
	}
	p.Endpoint = runtimeprovider.ManagedNativeEndpoint
	p.Version = "other"
	if managedNativeProviderPlan(raw, p) {
		t.Fatal("foreign release accepted")
	}
}

func TestNativeEgressActivationAfterCommit(t *testing.T) {
	ctx := context.Background()
	repo := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), DataDir: t.TempDir(), EventReplayCapacity: 32, RuntimeRequestTimeout: time.Second}, repo)
	if err != nil {
		t.Fatal(err)
	}
	s.runtime = runtimeprovider.NewLocal()
	fail := false
	var mu sync.Mutex
	calls := []string{}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req runtimeprovider.ActionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			http.Error(w, "bad", 400)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, req.Action)
		if req.Action == runtimeprovider.NativeEgressActivationAction {
			if req.NativeSession == nil {
				t.Error("missing canonical session")
				http.Error(w, "bad", 400)
				return
			}
			current, e := s.runtime.GetSession(ctx, req.NativeSession.ID)
			if e != nil || current.State != runtimeprovider.SessionRunning || !runtimeprovider.SameNativeSessionIdentity(current, *req.NativeSession) {
				t.Error("activation preceded commit")
				http.Error(w, "bad", 400)
				return
			}
			if fail {
				http.Error(w, "failed", 503)
				return
			}
			_ = json.NewEncoder(w).Encode(runtimeprovider.ProviderResponse{State: runtimeprovider.SessionRunning})
			return
		}
		if req.Action != "terminate" {
			t.Error("unexpected action")
		}
		_ = json.NewEncoder(w).Encode(runtimeprovider.ProviderResponse{State: runtimeprovider.SessionTerminated})
	}))
	defer mock.Close()
	s.runtimeClient = runtimeprovider.Client{HTTP: mock.Client()}
	p, err := s.runtime.RegisterProvider(ctx, runtimeprovider.Provider{ID: "managed", NodeID: "managed-node", Kind: "native-linux", Endpoint: mock.URL, Capabilities: append(installedNativeCapabilities(), runtimeprovider.NativePublicInternetCapability)})
	if err != nil {
		t.Fatal(err)
	}
	item, err := s.runtime.CreateSession(ctx, runtimeprovider.Session{ProviderID: p.ID, RuntimeKind: p.Kind, OrganizationID: "org", UserID: "user", AppID: "org.example.app", State: runtimeprovider.SessionPending, RequiredCapabilities: p.Capabilities, Native: &runtimeprovider.NativeAppBinding{BundleID: "sha256:" + strings.Repeat("a", 64), ArtifactSHA256: strings.Repeat("a", 64), AppInstanceID: "instance", WindowID: "window", WindowType: "main", AuthSessionSHA256: strings.Repeat("b", 64), Spec: nar.NativeAppSpec{Image: "registry.example/editor@sha256:" + strings.Repeat("a", 64), CPUMilli: 1000, MemoryMiB: 1024, PIDs: 256, Network: "public-internet", Persistence: "none"}}})
	if err != nil {
		t.Fatal(err)
	}
	item.State = runtimeprovider.SessionRunning
	item, err = s.runtime.UpdateSession(ctx, item)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.finishNativeEgressActivation(ctx, p, item); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	fail = true
	mu.Unlock()
	got, err := s.finishNativeEgressActivation(ctx, p, item)
	if err == nil || got.State != runtimeprovider.SessionFailed {
		t.Fatal(got.State, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 3 || calls[2] != "terminate" {
		t.Fatal(calls)
	}
}

func TestNativeImageOnlyManagedProviderPlan(t *testing.T) {
	p := runtimeprovider.Provider{ID: runtimeprovider.ManagedNativeProviderID("test"), Version: buildinfo.Version, Endpoint: runtimeprovider.ManagedNativeEndpoint, Metadata: map[string]any{"managedNative": true}, Capabilities: runtimeprovider.InstalledNativeCapabilities()}
	raw := []byte(fmt.Sprintf(`{"schema":"nelvi.host-runtime-plan/v1","instance":"test","release":%q,"managedNativeProvider":true}`, runningReleaseArtifact()))
	if !managedNativeProviderPlan(raw, p) {
		t.Fatal("offline provider rejected")
	}
	p.Capabilities = append(p.Capabilities, runtimeprovider.NativePublicInternetCapability)
	if managedNativeProviderPlan(raw, p) {
		t.Fatal("offline provider advertises internet")
	}
}

func TestSelectedNativeV2RejectsOldProvider(t *testing.T) {
	p := runtimeprovider.Provider{ID: runtimeprovider.ManagedNativeProviderID("test"), Version: buildinfo.Version, Endpoint: runtimeprovider.ManagedNativeEndpoint, Metadata: map[string]any{"managedNative": true}, Capabilities: runtimeprovider.InstalledNativeCapabilities()}
	raw := []byte(fmt.Sprintf(`{"schema":"nelvi.host-runtime-plan/v1","instance":"test","release":%q,"managedNativeProvider":true,"nativeRuntimeContract":%q}`, runningReleaseArtifact(), runtimeprovider.NativeRuntimeV2Contract))
	if selectedNativeV2Provider(raw) != p.ID || managedNativeProviderPlan(raw, p) {
		t.Fatal("v1 admitted for v2 deployment")
	}
	p.Metadata["nativeRuntimeContract"] = runtimeprovider.NativeRuntimeV2Contract
	if !managedNativeProviderPlan(raw, p) {
		t.Fatal("selected v2 provider rejected")
	}
	p.ID = "foreign"
	if managedNativeProviderPlan(raw, p) {
		t.Fatal("foreign provider admitted")
	}
}
