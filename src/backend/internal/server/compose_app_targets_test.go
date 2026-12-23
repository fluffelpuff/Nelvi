package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"testing"

	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

// This exercises the real signed NAR -> installed Core package -> publication
// -> Core authorization and catalog path, not a text-only contract assertion.
func TestExplicitAppWorldsAreServerEnforced(t *testing.T) {
	db := testStore(t)
	srv, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), StaticDir: t.TempDir(), EventReplayCapacity: 32}, db)
	if err != nil {
		t.Fatal(err)
	}
	install := func(id, target string) {
		t.Helper()
		doc := nar.NewDocument(nar.FormatApp, id, "1.0.0", id)
		doc.Resources = []nar.Resource{nar.NewResource("ui.main", nar.ResourceTypeNexa, "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
		doc.App = &nar.AppSpec{GuestAccess: true, Targets: []string{target}, Windows: []nar.WindowDefinition{{ID: "main", Title: id, UI: "ui.main", Initial: true}}}
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		if err = nar.Sign(doc, key, "test-owner"); err != nil {
			t.Fatal(err)
		}
		raw, err := nar.Encode(doc)
		if err != nil {
			t.Fatal(err)
		}
		result, err := srv.narStore.InstallArtifact(id+".napp", raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.AssignOrganizationBundle(context.Background(), store.DefaultOrganizationID, result.ID, result.BundleID, true); err != nil {
			t.Fatal(err)
		}
	}
	install("com.example.composeonly", "compose")
	install("com.example.workspaceonly", "workspace")
	site, err := db.CreateComposeSite(context.Background(), store.DefaultOrganizationID, "Separate Worlds", "separate")
	if err != nil {
		t.Fatal(err)
	}
	for _, pg := range []struct{ path, id string }{{"/", "com.example.composeonly"}, {"/workspace", "com.example.workspaceonly"}} {
		content, _ := json.Marshal(map[string]any{"version": 3, "nodes": []any{map[string]any{"type": "app", "template": "app.inline", "appId": pg.id, "guestAllowed": true, "display": "inline"}}})
		if _, err = db.CreateComposePage(context.Background(), store.DefaultOrganizationID, site.ID, pg.path, "App", content); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.BindComposeDomain(context.Background(), store.DefaultOrganizationID, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.BuildComposePublication(context.Background(), store.DefaultOrganizationID, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	admin := mustListUsers(t, db)[0]
	admin, _ = mustContextualUserRead(t, db, admin.ID, store.DefaultOrganizationID)
	if id, ok := mustEligibleGuestRead(t, srv, "localhost:4300", "/", "0"); !ok || id != "com.example.composeonly" {
		t.Fatalf("compose target guest app denied: %s %v", id, ok)
	}
	if _, ok := mustEligibleGuestRead(t, srv, "localhost:4300", "/workspace", "0"); ok {
		t.Fatal("workspace-only published app obtained guest capability")
	}
	if _, ok := mustAllowedComposeRead(t, srv, admin, "localhost:4300", "/workspace", "0"); ok {
		t.Fatal("workspace-only app obtained authenticated Compose capability")
	}
	if _, ok := mustAllowedComposeRead(t, srv, admin, "localhost:4300", "/", "0"); !ok {
		t.Fatal("compose-only app denied to authenticated Compose grant")
	}
	catalog, err := srv.appCatalog(context.Background(), admin)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range catalog["apps"].([]map[string]any) {
		app, ok := item["app"].(map[string]any)
		if !ok {
			continue
		}
		definition, ok := app["definition"].(map[string]any)
		if ok && definition["id"] == "com.example.composeonly" {
			t.Fatal("compose-only app leaked into Workspace catalog")
		}
	}
	ctx := &protocol.ClientContext{AppID: "com.example.composeonly", WindowID: "main"}
	denial := srv.authorizeAppContext(context.Background(), protocol.Request{ID: "target", Method: "entities.query", Context: ctx}, admin)
	if denial == nil || denial.Error == nil || denial.Error.Code != "APP_TARGET_DENIED" {
		t.Fatalf("compose-only app used Workspace API: %+v", denial)
	}
	ctx.AppID = "com.example.workspaceonly"
	if denial := srv.authorizeAppContext(context.Background(), protocol.Request{ID: "target", Method: "entities.query", Context: ctx}, admin); denial != nil && denial.Error != nil && denial.Error.Code == "APP_TARGET_DENIED" {
		t.Fatal("workspace target incorrectly rejected")
	}
	// The Workspace WebSocket resource API cannot load a Compose-only app.
	deniedResource := testAppResourceRPC(t, srv, admin, "apps.resources.get", "com.example.composeonly", "ui.main")
	if deniedResource.OK {
		t.Fatal("Compose-only app exposed through Workspace WebSocket")
	}
}
