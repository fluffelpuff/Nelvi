package server

import "context"

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/store"
)

func TestNativeImageProvisionBeforePackageCommit(t *testing.T) {
	data := testStore(t)
	spec := nar.NativeAppSpec{Image: "registry.example/editor@sha256:" + strings.Repeat("a", 64), CPUMilli: 1000, MemoryMiB: 1024, PIDs: 256, Network: "none", Persistence: "none"}
	fail := true
	calls := 0
	token := strings.Repeat("p", 32)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var received nar.NativeAppSpec
		if r.URL.Path != "/v1/native-images/prepare" || r.Header.Get("Authorization") != "Bearer "+token || json.NewDecoder(r.Body).Decode(&received) != nil || received != spec {
			t.Error("invalid provider request")
			w.WriteHeader(400)
			return
		}
		if fail {
			w.WriteHeader(503)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"imageId": "sha256:" + strings.Repeat("b", 64)})
	}))
	defer provider.Close()
	s, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), EventReplayCapacity: 32}, data)
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.ServiceControllerURL = provider.URL
	s.cfg.ServiceControllerToken = token
	admin, ok := mustContextualUserRead(t, data, mustListUsers(t, data)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("missing admin")
	}
	doc := nar.NewDocument(nar.FormatApp, "org.example.image-install", "1.0.0", "Image Install")
	doc.Permissions = []string{doc.ID + ".launch", "nelvi.runtime.use"}
	doc.App = &nar.AppSpec{Type: nar.AppTypeNativeLinux, Native: &spec, Targets: []string{"workspace"}, LaunchPermission: doc.Permissions[0], Windows: []nar.WindowDefinition{{ID: "main", Title: "Editor", Initial: true}}}
	raw, err := nar.Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	embed, err := nar.Embed(doc)
	if err != nil {
		t.Fatal(err)
	}
	bundle := nar.NewDocument(nar.FormatBundle, "org.example.image-bundle", "1.0.0", "Image Bundle")
	bundle.Bundle = &nar.BundleSpec{Components: []nar.EmbeddedComponent{embed}}
	bundleRaw, err := nar.Encode(bundle)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := narstore.InspectArtifact("test.nbundle", bundleRaw)
	if err != nil || len(preview.NativeImages) != 1 || preview.NativeImages[0] != spec {
		t.Fatal("embedded image missing", err)
	}
	blob, err := s.fileBlobs.Put(bytes.NewReader(raw), int64(nar.MaxArtifactBytes))
	if err != nil {
		t.Fatal(err)
	}
	item, err := data.CreateFile(context.Background(), store.FileCreateInput{Kind: store.FileKindFile, Name: "native.napp", Path: "/native.napp", ParentPath: "/", Scope: store.FileScopeTemp, OrganizationID: admin.OrganizationID, OwnerID: admin.ID, OwnerUsername: admin.Username, Size: blob.Size, SHA256: blob.SHA256, BlobKey: blob.BlobKey})
	if err != nil {
		t.Fatal(err)
	}
	input := map[string]any{"fileId": item.ID, "expectedSha256": blob.SHA256}
	if r := dispatchNARTest(t, s, admin, "nar.artifacts.inspect", map[string]any{"fileId": item.ID}); !r.OK || calls != 0 {
		t.Fatal("preview triggered preparation", r.Error)
	}
	if r := dispatchNARTest(t, s, admin, "nar.artifacts.install", input); r.OK || r.Error.Code != "NATIVE_IMAGE_PREPARATION_FAILED" || calls != 1 {
		t.Fatal("failed preparation accepted", r.Error, calls)
	}
	if _, exists, e := s.narStore.Get(doc.ID); e != nil || exists || mustOrganizationBundleAllowedRead(t, data, admin.OrganizationID, doc.ID) {
		t.Fatal("failed preparation committed package or grant", e)
	}
	fail = false
	if r := dispatchNARTest(t, s, admin, "nar.artifacts.install", input); !r.OK || calls != 2 {
		t.Fatal("prepared install failed", r.Error, calls)
	}
	if _, exists, e := s.narStore.Get(doc.ID); e != nil || !exists || !mustOrganizationBundleAllowedRead(t, data, admin.OrganizationID, doc.ID) {
		t.Fatal("prepared package or grant missing", e)
	}
}
