package server

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

func dispatchNARTest(t *testing.T, s *Server, user store.PublicUser, method string, params any) protocol.Response {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	rc := &requestContext{Context: context.Background(), server: s, request: protocol.Request{ID: "tx-test", Method: method, Params: raw}, traceID: "trace", startedAt: time.Now().UTC()}
	result, handled := s.dispatchNAR(rc, user)
	if !handled {
		t.Fatalf("unhandled method %s", method)
	}
	return result.response
}

func TestNARInspectInstallHashAndUninstallGrants(t *testing.T) {
	dataStore := testStore(t)
	s, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), EventReplayCapacity: 32}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	admin, ok := mustContextualUserRead(t, dataStore, mustListUsers(t, dataStore)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("missing admin context")
	}
	doc := nar.NewDocument(nar.FormatApp, "com.example.safe-installer", "1.0.0", "Safe Installer")
	doc.Resources = []nar.Resource{nar.NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	doc.App = &nar.AppSpec{Windows: []nar.WindowDefinition{{ID: "main", Title: "Safe", UI: "ui.main", Initial: true}}}
	raw, err := nar.Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	blob, err := s.fileBlobs.Put(bytes.NewReader(raw), int64(nar.MaxArtifactBytes))
	if err != nil {
		t.Fatal(err)
	}
	item, err := dataStore.CreateFile(context.Background(), store.FileCreateInput{Kind: store.FileKindFile, Name: "test.napp", Path: "/test.napp", ParentPath: "/", Scope: store.FileScopeTemp, OrganizationID: admin.OrganizationID, OwnerID: admin.ID, OwnerUsername: admin.Username, Size: blob.Size, SHA256: blob.SHA256, BlobKey: blob.BlobKey})
	if err != nil {
		t.Fatal(err)
	}
	inspected := dispatchNARTest(t, s, admin, "nar.artifacts.inspect", map[string]any{"fileId": item.ID})
	if !inspected.OK {
		t.Fatalf("inspect: %+v", inspected.Error)
	}
	if inspected.Result.(map[string]any)["fileId"] != item.ID {
		t.Fatal("inspect did not return uploaded file ID")
	}
	rejected := dispatchNARTest(t, s, admin, "nar.artifacts.install", map[string]any{"fileId": item.ID, "expectedSha256": "0000000000000000000000000000000000000000000000000000000000000000"})
	if rejected.OK || rejected.Error == nil || rejected.Error.Code != "NAR_ARTIFACT_CHANGED" {
		t.Fatalf("mismatched hash accepted: %#v", rejected)
	}
	if _, ok, err := s.narStore.Get(doc.ID); err != nil || ok {
		t.Fatalf("hash mismatch committed package: %v", err)
	}
	installed := dispatchNARTest(t, s, admin, "nar.artifacts.install", map[string]any{"fileId": item.ID, "expectedSha256": blob.SHA256})
	if !installed.OK {
		t.Fatalf("install: %+v", installed.Error)
	}
	if !mustOrganizationBundleAllowedRead(t, dataStore, admin.OrganizationID, doc.ID) {
		t.Fatal("installation missing organization grant")
	}
	other, err := dataStore.CreateOrganization(context.Background(), "App Cleanup Other", "app-cleanup-other")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.AssignOrganizationBundle(context.Background(), other.ID, doc.ID, doc.ID, true); err != nil {
		t.Fatal(err)
	}
	removed := dispatchNARTest(t, s, admin, "nar.installations.uninstall", map[string]any{"id": doc.ID, "deleteArtifacts": true})
	if !removed.OK {
		t.Fatalf("uninstall: %+v", removed.Error)
	}
	if mustOrganizationBundleAllowedRead(t, dataStore, admin.OrganizationID, doc.ID) || mustOrganizationBundleAllowedRead(t, dataStore, other.ID, doc.ID) {
		t.Fatal("uninstall left stale grants")
	}
	again := dispatchNARTest(t, s, admin, "nar.artifacts.install", map[string]any{"fileId": item.ID, "expectedSha256": blob.SHA256})
	if !again.OK {
		t.Fatalf("reinstall: %+v", again.Error)
	}
	if mustOrganizationBundleAllowedRead(t, dataStore, other.ID, doc.ID) {
		t.Fatal("reinstall revived another organization's grant")
	}
}

func TestBrokenNARCatalogIsErrorNotEmptySuccess(t *testing.T) {
	dir := t.TempDir()
	dataStore := testStore(t)
	s, err := newTestServer(t, config.Config{DataDir: dir, BundleDir: t.TempDir(), EventReplayCapacity: 32}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	admin, ok := mustContextualUserRead(t, dataStore, mustListUsers(t, dataStore)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("missing admin context")
	}
	if err := os.WriteFile(filepath.Join(dir, "nar-store", "nar-store.cbor"), []byte("broken NAR state"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = s.appCatalog(context.Background(), admin)
	if err == nil {
		t.Fatal("corrupted NAR catalog appeared successful")
	}
	raw := protocol.Request{ID: "bad-catalog", Method: "apps.catalog"}
	result, handled := s.dispatchCoreModel(&requestContext{Context: s1dTestContext(), request: raw}, admin)
	if !handled || result.response.OK || result.response.Error == nil || result.response.Error.Code != "APP_CATALOG_UNAVAILABLE" {
		t.Fatalf("corrupt catalog not surfaced: %+v", result.response)
	}
}

func TestNARManualFileCannotReplaceManagedPackage(t *testing.T) {
	data := testStore(t)
	s, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), EventReplayCapacity: 32}, data)
	if err != nil {
		t.Fatal(err)
	}
	admin, ok := mustContextualUserRead(t, data, mustListUsers(t, data)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("missing administrator")
	}
	doc := nar.NewDocument(nar.FormatApp, "com.example.managed-file-conflict", "1.0.0", "Managed")
	doc.Resources = []nar.Resource{nar.NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	doc.App = &nar.AppSpec{Windows: []nar.WindowDefinition{{ID: "main", Title: "Managed", UI: "ui.main", Initial: true}}}
	raw, err := nar.Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	// Even explicitly replaceable distribution-owned packages must not be
	// silently taken over by a local file upload.
	managed, err := s.narStore.InstallDistributionArtifact("managed.napp", raw, "distribution/test", narstore.ArtifactPolicy{Replaceable: true, Removable: true})
	if err != nil {
		t.Fatal(err)
	}
	blob, err := s.fileBlobs.Put(bytes.NewReader(raw), int64(nar.MaxArtifactBytes))
	if err != nil {
		t.Fatal(err)
	}
	item, err := data.CreateFile(context.Background(), store.FileCreateInput{
		Kind: store.FileKindFile, Name: "managed.napp", Path: "/managed.napp", ParentPath: "/", Scope: store.FileScopeTemp,
		OrganizationID: admin.OrganizationID, OwnerID: admin.ID, OwnerUsername: admin.Username,
		Size: blob.Size, SHA256: blob.SHA256, BlobKey: blob.BlobKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	inspection := dispatchNARTest(t, s, admin, "nar.artifacts.inspect", map[string]any{"fileId": item.ID})
	if !inspection.OK {
		t.Fatalf("inspect failed: %+v", inspection.Error)
	}
	preview := inspection.Result.(map[string]any)
	if preview["operation"] != "blocked" || preview["canInstall"] != false {
		t.Fatalf("managed package accepted in file preview: %#v", preview)
	}
	result := dispatchNARTest(t, s, admin, "nar.artifacts.install", map[string]any{
		"fileId": item.ID, "expectedSha256": blob.SHA256, "expectedCurrentSha256": managed.SHA256,
	})
	if result.OK || result.Error == nil || result.Error.Code != "NAR_INSTALLATION_CONFLICT" {
		t.Fatalf("managed package overwritten by manual file: %+v", result)
	}
	stillManaged, exists, err := s.narStore.Get(doc.ID)
	if err != nil || !exists || stillManaged.SourceType != narstore.SourceTypeDistribution || stillManaged.SHA256 != managed.SHA256 {
		t.Fatalf("managed installation was mutated: %+v, %v", stillManaged, err)
	}
}
