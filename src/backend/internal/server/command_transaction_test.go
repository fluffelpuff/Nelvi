package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nelvi/internal/config"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

func writeCommandTransactionBundle(t *testing.T, eventRequiresMissingField bool) string {
	t.Helper()
	root := t.TempDir()
	bundleDir := filepath.Join(root, "command-test")
	if err := os.MkdirAll(bundleDir, 0o700); err != nil {
		t.Fatal(err)
	}
	required := "false"
	if eventRequiresMissingField {
		required = "true"
	}
	manifest := `{
  "manifestVersion":"nelvi.bundle/1",
  "id":"example.tx",
  "name":"Transaction Test",
  "version":"1.0.0",
  "requires":{"coreModel":"1","protocol":"nelvi/1"},
  "permissions":[{"id":"example.tx.read","label":"Read"},{"id":"example.tx.write","label":"Write"}],
  "entities":[{"id":"example.tx.item","version":"1.0.0","label":"Item","pluralLabel":"Items","permissions":{"read":"example.tx.read","create":"example.tx.write","update":"example.tx.write","delete":"example.tx.write"},"fields":[{"id":"name","label":"Name","type":"string","required":true}]}],
  "commands":[{"id":"example.tx.create","version":"1.0.0","label":"Create","permission":"example.tx.write","execution":"sync","idempotent":true,"input":{"fields":[{"id":"name","label":"Name","type":"string","required":true}]},"output":{"additionalProperties":true},"emits":["example.tx.created"],"handler":{"kind":"entity.create","entityType":"example.tx.item"}}],
  "events":[{"id":"example.tx.created","version":"1.0.0","label":"Created","permission":"example.tx.read","replay":true,"payload":{"fields":[{"id":"missing","label":"Missing","type":"string","required":` + required + `}],"additionalProperties":true}}]
}`
	if err := os.WriteFile(filepath.Join(bundleDir, "nelvi-bundle.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestCommandBoundaryRollsBackEntityWhenCustomEventValidationFails(t *testing.T) {
	dataStore := testStore(t)
	bundleRoot := writeCommandTransactionBundle(t, true)
	s, err := newTestServer(t, config.Config{BundleDir: bundleRoot, DataDir: t.TempDir(), EventReplayCapacity: 32, CommandAuditRetention: 100}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	admin := mustListUsers(t, dataStore)[0]
	rawParams, _ := json.Marshal(map[string]any{"command": "example.tx.create", "input": map[string]any{"name": "must rollback"}})
	rc := &requestContext{
		Context:   context.Background(),
		server:    s,
		client:    &client{clientName: "test/1", clientInfo: protocol.ClientInfo{Name: "test", Version: "1", Kind: "web"}},
		request:   protocol.Request{ID: "req-tx-rollback", Method: "commands.execute", Params: rawParams},
		traceID:   "trace-tx-rollback",
		startedAt: time.Now().UTC(),
	}
	response := s.executeRegisteredCommand(rc, admin, "example.tx.create", map[string]any{"name": "must rollback"}, store.MutationMeta{})
	if response.OK || response.Error == nil || response.Error.Code != "EVENT_PAYLOAD_INVALID" {
		t.Fatalf("expected EVENT_PAYLOAD_INVALID, got %#v", response)
	}
	if got := mustS1fEntityCounts(t, dataStore)["example.tx.item"]; got != 0 {
		t.Fatalf("entity survived failed command boundary: %d", got)
	}
	outbox, idem := mustS1fReliabilityCounts(t, dataStore)
	if outbox != 0 || idem != 0 || mustS1fCommandAuditCount(t, dataStore) != 0 {
		t.Fatalf("transaction side effects survived: outbox=%d idem=%d audit=%d", outbox, idem, mustS1fCommandAuditCount(t, dataStore))
	}
}

func TestHealthAndReadyEndpoints(t *testing.T) {
	dataStore := testStore(t)
	bundleDir := t.TempDir()
	dataDir := t.TempDir()
	s, err := newTestServer(t, config.Config{BundleDir: bundleDir, DataDir: dataDir, StaticDir: t.TempDir(), EventReplayCapacity: 32}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/healthz", "/readyz"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rr := httptest.NewRecorder()
		s.Handler().ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", path, rr.Code, rr.Body.String())
		}
		if rr.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s missing no-store", path)
		}
	}
}
