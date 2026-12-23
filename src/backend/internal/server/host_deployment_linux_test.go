//go:build linux

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"nelvi/internal/config"
)

func hostRequest(t *testing.T, h http.Handler, trusted bool, method string, params any) (int, map[string]any) {
	t.Helper()
	payload, _ := json.Marshal(map[string]any{"method": method, "params": params})
	r := httptest.NewRequest(http.MethodPost, "http://nelvi-host/maintenance", bytes.NewReader(payload))
	if trusted {
		r = r.WithContext(context.WithValue(r.Context(), hostPeerKey{}, true))
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var doc map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &doc)
	return w.Code, doc
}
func TestHostDeploymentSocketRequiresRootPeer(t *testing.T) {
	s, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), EventReplayCapacity: 32}, testStore(t))
	if err != nil {
		t.Fatal(err)
	}
	h := s.hostDeploymentHandler()
	empty := map[string]any{}
	if code, _ := hostRequest(t, h, false, "system.deployment.status", empty); code != 403 {
		t.Fatal(code)
	}
	if code, doc := hostRequest(t, h, true, "system.deployment.status", empty); code != 200 || doc["coreVersion"] == nil {
		t.Fatal(code, doc)
	}
	for _, method := range []string{"users.create", "system.maintenance.schedule", "system.maintenance.complete", "system.deployment.finalize"} {
		if code, _ := hostRequest(t, h, true, method, empty); code != 400 {
			t.Fatal(method, code)
		}
	}
}
