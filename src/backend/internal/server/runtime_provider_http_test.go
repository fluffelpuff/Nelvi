package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"nelvi/internal/cluster"
	"nelvi/internal/config"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/store"
)

func TestRuntimeProviderRegistrationUsesServiceAuthAndPublishesClusterNode(t *testing.T) {
	repo, _, err := store.Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	cfg := config.Config{ServiceToken: "0123456789abcdef0123456789abcdef", RuntimeProviderTimeout: 45 * time.Second, ClusterNodeTimeout: 45 * time.Second, BundleDir: t.TempDir(), DataDir: t.TempDir(), EventReplayCapacity: 32}
	s, err := newTestServer(t, cfg, repo)
	if err != nil {
		t.Fatal(err)
	}
	s.runtime = runtimeprovider.NewLocal()
	payload, _ := json.Marshal(runtimeprovider.Provider{ID: "native-1", NodeID: "native-node-1", Kind: "native-linux", Version: "0.1.0", Endpoint: "http://native-runtime:8090", Capabilities: []string{"process.native", "display.wayland"}, MaxSessions: 4})

	req := httptest.NewRequest(http.MethodPost, "/_nelvi/internal/runtime/providers/register", bytes.NewReader(payload))
	res := httptest.NewRecorder()
	s.Handler().ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized status=%d body=%s", res.Code, res.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/_nelvi/internal/runtime/providers/register", bytes.NewReader(payload))
	req.Header.Set("Authorization", "NelviService "+cfg.ServiceToken)
	res = httptest.NewRecorder()
	s.Handler().ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("register status=%d body=%s", res.Code, res.Body.String())
	}
	providers, err := s.runtime.ListProviders(context.Background(), time.Time{})
	if err != nil || len(providers) != 1 {
		t.Fatalf("providers=%#v err=%v", providers, err)
	}
	nodes, err := s.cluster.List(context.Background(), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, n := range nodes {
		if n.ID == "native-node-1" {
			found = true
			if n.Kind != cluster.NodeAppRuntime {
				t.Fatalf("node kind=%q", n.Kind)
			}
			if !containsStringValue(n.Capabilities, "display.wayland") {
				t.Fatalf("capabilities=%#v", n.Capabilities)
			}
		}
	}
	if !found {
		t.Fatalf("runtime cluster node missing: %#v", nodes)
	}
}

func containsStringValue(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}
