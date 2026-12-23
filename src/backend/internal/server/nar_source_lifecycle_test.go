package server

import "context"

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/narsource"
	"nelvi/internal/store"
)

// Verify the actual public source-schema builder output goes all the way through
// the admin file-upload/install API and is served by the Nelvi application
// runtime. An NDK-only build/validate test does not exercise this contract.
func TestSourceBuiltNAPPInstallLaunchResourcesAndRemove(t *testing.T) {
	data := testStore(t)
	s, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), EventReplayCapacity: 32}, data)
	if err != nil {
		t.Fatal(err)
	}
	admin, ok := mustContextualUserRead(t, data, mustListUsers(t, data)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("admin context missing")
	}
	const appID = "org.example.real-builder"
	root := t.TempDir()
	manifest := narsource.AppManifest{
		Schema: narsource.AppSourceSchema, ID: appID, Name: "Actual Builder", Version: "1.0.0",
		Publisher: "Nelvi test", Description: "Integration test", Icon: "code",
		Entry: "ui/main.nxsh", LaunchPermission: appID + ".launch", Permissions: []string{appID + ".launch"},
		Delivery: "prebuilt", SingleInstance: true,
		Windows: []narsource.WindowDefinition{{ID: "main", Title: "Actual Builder", Initial: true, Singleton: true, Width: 760, Height: 520}},
	}
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{
		"app.json":     manifestBytes,
		"ui/main.nxsh": []byte("component Main() {\n\tviewnml {\n\t\t<text value=\"Builder integration\" tone=\"default\" />\n\t}\n}\n"),
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(narsource.NexaDeclarationsEnv, filepath.Join("..", "..", "..", "sdk", "nexa"))
	raw, doc, err := narsource.BuildAppBytes(root)
	if err != nil || doc.ID != appID {
		t.Fatalf("source builder: %v", err)
	}
	blob, err := s.fileBlobs.Put(bytes.NewReader(raw), int64(nar.MaxArtifactBytes))
	if err != nil {
		t.Fatal(err)
	}
	file, err := data.CreateFile(context.Background(), store.FileCreateInput{
		Kind: store.FileKindFile, Name: "builder.napp", Path: "/builder.napp", ParentPath: "/", Scope: store.FileScopeTemp,
		OrganizationID: admin.OrganizationID, OwnerID: admin.ID, OwnerUsername: admin.Username,
		Size: blob.Size, SHA256: blob.SHA256, BlobKey: blob.BlobKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	preview := dispatchNARTest(t, s, admin, "nar.artifacts.inspect", map[string]any{"fileId": file.ID})
	if !preview.OK {
		t.Fatalf("inspect NDK app: %v", preview.Error)
	}
	installed := dispatchNARTest(t, s, admin, "nar.artifacts.install", map[string]any{"fileId": file.ID, "expectedSha256": blob.SHA256})
	if !installed.OK {
		t.Fatalf("install NDK app: %v", installed.Error)
	}
	if !mustOrganizationBundleAllowedRead(t, data, admin.OrganizationID, appID) {
		t.Fatal("package not granted to installing organization")
	}
	component, err := s.narStore.AppComponent(appID, true)
	if err != nil || component.Document.App == nil {
		t.Fatalf("installed NDK app cannot be resolved: %v", err)
	}
	if result := testAppResourceRPC(t, s, admin, "apps.resources.get", appID, "ui.main"); !result.OK || result.Result.(map[string]any)["type"] != nar.ResourceTypeNexa {
		t.Fatalf("WebSocket resource ui.main: %+v", result)
	}
	if r := dispatchNARTest(t, s, admin, "nar.installations.disable", map[string]any{"id": appID}); !r.OK {
		t.Fatalf("disable: %v", r.Error)
	}
	if _, err := s.narStore.AppComponent(appID, true); err == nil {
		t.Fatal("disabled app still launchable")
	}
	// Disabling an installation must immediately revoke access to its code.
	disabled := testAppResourceRPC(t, s, admin, "apps.resources.get", appID, "ui.main")
	if disabled.OK {
		t.Fatal("disabled app program was accessible through WebSocket")
	}
	if r := dispatchNARTest(t, s, admin, "nar.installations.enable", map[string]any{"id": appID}); !r.OK {
		t.Fatalf("enable: %v", r.Error)
	}
	if _, err := s.narStore.AppComponent(appID, true); err != nil {
		t.Fatalf("enabled app absent: %v", err)
	}
	// An integrity audit must make a subsequently damaged package visible
	// as a catalog failure, rather than silently removing it from the list.
	if err := os.Remove(filepath.Join(s.narStore.Root(), blob.SHA256+nar.ExtensionApp)); err != nil {
		t.Fatal(err)
	}
	if err := s.narStore.VerifyRuntimeIntegrity(); err == nil {
		t.Fatal("corrupted installed app passed explicit audit")
	}
	if _, err := s.appCatalog(context.Background(), admin); err == nil {
		t.Fatal("damaged active app silently disappeared from successful catalog")
	}
	if r := dispatchNARTest(t, s, admin, "nar.artifacts.install", map[string]any{"fileId": file.ID, "expectedSha256": blob.SHA256}); !r.OK {
		t.Fatalf("reinstall must repair damaged artifact: %v", r.Error)
	}
	if _, err := s.appCatalog(context.Background(), admin); err != nil {
		t.Fatalf("app catalog did not recover after repair: %v", err)
	}
	if r := dispatchNARTest(t, s, admin, "nar.installations.uninstall", map[string]any{"id": appID, "deleteArtifacts": true}); !r.OK {
		t.Fatalf("remove: %v", r.Error)
	}
	if mustOrganizationBundleAllowedRead(t, data, admin.OrganizationID, appID) {
		t.Fatal("uninstall retained organization grant")
	}
	if _, err := s.narStore.AppComponent(appID, false); err == nil {
		t.Fatal("uninstalled app still registered")
	}
}
