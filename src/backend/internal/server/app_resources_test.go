package server

import "context"

import (
	"encoding/json"
	"testing"

	"nelvi/internal/config"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

// testAppResourceRPC exercises the shell-only resource dispatcher used by the
// existing WebSocket request handler. No HTTP asset endpoint is involved.
func testAppResourceRPC(t *testing.T, srv *Server, user store.PublicUser, method, appID, resourceID string) protocol.Response {
	t.Helper()
	raw, err := json.Marshal(appResourceRequest{AppID: appID, ResourceID: resourceID})
	if err != nil {
		t.Fatal(err)
	}
	result, handled := srv.dispatchAppResources(&requestContext{Context: s1dTestContext(), request: protocol.Request{
		ID: "app-resource-test", Method: method, Params: raw,
	}}, user)
	if !handled {
		t.Fatalf("method %s was not dispatched", method)
	}
	return result.response
}

func TestWorkspaceNARResourceRPCSharesAuthorizationAndAllowlist(t *testing.T) {
	db := testStore(t)
	srv, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), StaticDir: t.TempDir(), EventReplayCapacity: 32}, db)
	if err != nil {
		t.Fatal(err)
	}
	installNARReferenceBundle(t, srv)
	admin := mustListUsers(t, db)[0]
	user, ok := mustContextualUserRead(t, db, admin.ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("missing organization context")
	}
	invoke := func(method, appID, resourceID string, context *protocol.ClientContext) protocol.Response {
		t.Helper()
		params, err := json.Marshal(appResourceRequest{AppID: appID, ResourceID: resourceID})
		if err != nil {
			t.Fatal(err)
		}
		result, handled := srv.dispatchAppResources(&requestContext{Context: s1dTestContext(), request: protocol.Request{
			ID: "test-app-resources", Method: method, Params: params, Context: context,
		}}, user)
		if !handled {
			t.Fatalf("%s was not handled", method)
		}
		return result.response
	}
	manifest := invoke("apps.resources.manifest", "com.example.notes", "", nil)
	if !manifest.OK {
		t.Fatalf("manifest failed: %+v", manifest.Error)
	}
	data := manifest.Result.(map[string]any)
	if data["version"] != "1.0.0" {
		t.Fatalf("unexpected app version: %v", data["version"])
	}
	resources := data["resources"].([]map[string]any)
	visible := map[string]bool{}
	for _, item := range resources {
		visible[item["id"].(string)] = true
	}
	if !visible["ui.main"] {
		t.Fatal("missing client resources")
	}
	if visible["worker.export"] {
		t.Fatal("backend worker included in client manifest")
	}

	ui := invoke("apps.resources.get", "com.example.notes", "ui.main", nil)
	if !ui.OK {
		t.Fatalf("ui fetch failed: %+v", ui.Error)
	}
	body := ui.Result.(map[string]any)
	if body["encoding"] != "base64" || body["content"] == "" || body["sha256"] == "" {
		t.Fatalf("incomplete resource: %+v", body)
	}
	deniedWorker := invoke("apps.resources.get", "com.example.notes", "worker.export", nil)
	if deniedWorker.OK || deniedWorker.Error == nil || deniedWorker.Error.Code != "APP_RESOURCE_NOT_FOUND" {
		t.Fatalf("backend resource accessible: %+v", deniedWorker)
	}
	deniedContext := invoke("apps.resources.get", "com.example.notes", "ui.main", &protocol.ClientContext{AppID: "com.example.notes"})
	if deniedContext.OK {
		t.Fatal("app context accessed shell-only method")
	}
	deniedCompose := invoke("apps.resources.manifest", "com.example.notes", "", &protocol.ClientContext{ComposeGrant: "visitor-scoped"})
	if deniedCompose.OK {
		t.Fatal("Compose context accessed shell-only method")
	}

	other, err := db.CreateOrganization(context.Background(), "Other", "other-app-resource-org")
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := db.CreateUserInOrganization(context.Background(), "foreign-resource-rpc", "Foreign", "user", "Password123!", nil, other.ID, "member", nil)
	if err != nil {
		t.Fatal(err)
	}
	alien, ok := mustContextualUserRead(t, db, foreign.ID, other.ID)
	if !ok {
		t.Fatal("missing foreign context")
	}
	raw, _ := json.Marshal(appResourceRequest{AppID: "com.example.notes", ResourceID: "ui.main"})
	result, handled := srv.dispatchAppResources(&requestContext{Context: s1dTestContext(), request: protocol.Request{ID: "foreign", Method: "apps.resources.get", Params: raw}}, alien)
	if !handled || result.response.OK {
		t.Fatal("cross-organization resource exposed")
	}

	for _, name := range []string{"apps.resources.get", "apps.resources.manifest"} {
		def, ok := coreMethod(name)
		if !ok || !def.ReadOnly || def.AppCallable {
			t.Fatalf("method %s must be shell-only read: %+v", name, def)
		}
	}
}
