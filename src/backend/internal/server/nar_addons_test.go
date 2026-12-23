package server

import (
	"context"
	"encoding/json"
	"os/exec"
	"testing"
	"time"

	"nelvi/internal/config"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

func TestNARAddonCommandExecutesFromComponentStore(t *testing.T) {
	php, err := exec.LookPath("php")
	if err != nil {
		t.Skip("php CLI unavailable")
	}
	dataStore := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), EventReplayCapacity: 32, AddonPHPBinary: php, AddonTempDir: t.TempDir(), AddonDefaultTimeout: 5 * time.Second, AddonDefaultMemoryMB: 64, AddonMaxConcurrent: 1}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	installNARReferenceBundle(t, s)
	base := mustListUsers(t, dataStore)[0]
	admin, _ := mustContextualUserRead(t, dataStore, base.ID, store.DefaultOrganizationID)
	raw, _ := json.Marshal(map[string]any{"addonId": "com.example.echo.addon", "id": "echo", "input": map[string]any{"message": "hello"}})
	rc := &requestContext{Context: context.Background(), server: s, client: &client{clientName: "test", clientInfo: protocol.ClientInfo{Name: "test", Version: "1", Kind: "web"}}, request: protocol.Request{ID: "nar-addon-1", Method: "nar.addons.command.execute", Params: raw}, traceID: "trace-addon", startedAt: time.Now().UTC()}
	result, handled := s.dispatchNARAddons(rc, admin)
	if !handled || !result.response.OK {
		t.Fatalf("addon dispatch failed %#v handled=%v", result.response, handled)
	}
	value, ok := result.response.Result.(map[string]any)
	if !ok || value["kind"] != "command" {
		t.Fatalf("unexpected addon result %#v", result.response.Result)
	}
}

func TestNARAddonEventSubscriptionRunsWithoutOpenApp(t *testing.T) {
	php, err := exec.LookPath("php")
	if err != nil {
		t.Skip("php CLI unavailable")
	}
	dataStore := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), EventReplayCapacity: 32, AddonPHPBinary: php, AddonTempDir: t.TempDir(), AddonDefaultTimeout: 5 * time.Second, AddonDefaultMemoryMB: 64, AddonMaxConcurrent: 1}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	installNARReferenceBundle(t, s)
	event := protocol.Event{ID: "evt-addon", Topic: "com.example.product.changed", OrganizationID: store.DefaultOrganizationID, Data: map[string]any{"value": 42}}
	if err := s.deliverEvent(event); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	namespace := "nar.addon.com.example.echo.addon." + store.DefaultOrganizationID
	for time.Now().Before(deadline) {
		if item, ok := mustS1fSetting(t, dataStore, store.SettingScopeOrganization, store.DefaultOrganizationID, namespace, "last-event"); ok && item.Revision > 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("NAR addon event subscription did not persist its callback result")
}

func TestAppMustDeclareNARAddonOperationPermission(t *testing.T) {
	dataStore := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), EventReplayCapacity: 32}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	installNARReferenceBundle(t, s)
	base := mustListUsers(t, dataStore)[0]
	admin, _ := mustContextualUserRead(t, dataStore, base.ID, store.DefaultOrganizationID)
	req := protocol.Request{ID: "addon-api", Method: "nar.addons.api.call", Params: json.RawMessage(`{"addonId":"com.example.echo.addon","id":"info"}`), Context: &protocol.ClientContext{AppID: "com.example.notes", AppInstanceID: "i1", WindowID: "w1"}}
	denied := s.authorizeAppContext(context.Background(), req, admin)
	if denied == nil || denied.Error == nil || denied.Error.Code != "APP_PERMISSION_NOT_DECLARED" {
		t.Fatalf("expected APP_PERMISSION_NOT_DECLARED, got %#v", denied)
	}
}
