package server

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nelvi/internal/config"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

func fileTestServer(t *testing.T) (*Server, *store.Store, store.PublicUser) {
	t.Helper()
	dataStore := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), DataDir: t.TempDir(), EventReplayCapacity: 32, FilesMaxUploadBytes: 1024 * 1024, FilesUserQuotaBytes: 10 * 1024 * 1024, FilesBundleQuotaBytes: 10 * 1024 * 1024, FilesTransferTTL: time.Minute, FilesTempTTL: time.Hour, FilesMaxVersions: 5}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	base := mustListUsers(t, dataStore)[0]
	admin, ok := mustContextualUserRead(t, dataStore, base.ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("default organization context missing")
	}
	return s, dataStore, admin
}

func dispatchFileTest(t *testing.T, s *Server, user store.PublicUser, method string, params any) protocol.Response {
	t.Helper()
	raw, _ := json.Marshal(params)
	rc := &requestContext{Context: context.Background(), server: s, client: &client{clientName: "test", clientInfo: protocol.ClientInfo{Name: "test", Version: "1", Kind: "web"}}, request: protocol.Request{ID: "file-test", Method: method, Params: raw}, traceID: "trace", startedAt: time.Now().UTC()}
	result, handled := s.dispatchFiles(rc, user)
	if !handled {
		t.Fatalf("method %s not handled", method)
	}
	return result.response
}

func TestFileUploadUsesSharedSHA256Validation(t *testing.T) {
	srv, _, admin := fileTestServer(t)
	response := dispatchFileTest(t, srv, admin, "files.upload.create", map[string]any{
		"scope": "user", "path": "invalid-digest.txt", "size": 1, "sha256": "not-a-sha256-digest",
	})
	if response.OK || response.Error == nil || response.Error.Code != "FILE_SHA256_INVALID" {
		t.Fatalf("invalid SHA-256 digest was not rejected by the shared File Service operation: %#v", response)
	}
}

func TestVirtualFileUploadDownloadAndVersions(t *testing.T) {
	s, dataStore, admin := fileTestServer(t)
	content := []byte("hello nelvi files")
	digest := sha256.Sum256(content)
	start := dispatchFileTest(t, s, admin, "files.upload.create", map[string]any{"scope": "user", "path": "hello.txt", "size": len(content), "sha256": hex.EncodeToString(digest[:])})
	if !start.OK {
		t.Fatalf("upload ticket: %#v error=%+v", start, start.Error)
	}
	m := resultObject(t, start.Result)
	token := m["transferToken"].(string)
	req := httptest.NewRequest(http.MethodPut, "/_nelvi/files/upload", bytes.NewReader(content))
	req.Header.Set("Authorization", "NelviFile "+token)
	rr := httptest.NewRecorder()
	s.fileDataHandler().ServeHTTP(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("upload=%d %s", rr.Code, rr.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	id := created["id"].(string)
	if created["sha256"] != hex.EncodeToString(digest[:]) {
		t.Fatalf("sha=%v", created["sha256"])
	}
	if _, ok := created["blobKey"]; ok {
		t.Fatal("internal blob key leaked")
	}
	stored, ok := mustS1eFileByID(t, dataStore, id)
	if !ok || stored.Path != "/organizations/"+admin.OrganizationID+"/users/"+admin.ID+"/hello.txt" {
		t.Fatalf("stored=%#v", stored)
	}

	down := dispatchFileTest(t, s, admin, "files.download.create", map[string]any{"id": id})
	if !down.OK {
		t.Fatalf("download ticket: %#v", down)
	}
	dm := resultObject(t, down.Result)
	dreq := httptest.NewRequest(http.MethodGet, "/_nelvi/files/download", nil)
	dreq.Header.Set("Authorization", "NelviFile "+dm["transferToken"].(string))
	drr := httptest.NewRecorder()
	s.fileDataHandler().ServeHTTP(drr, dreq)
	if drr.Code != http.StatusOK {
		t.Fatalf("download=%d %s", drr.Code, drr.Body.String())
	}
	raw, _ := io.ReadAll(drr.Result().Body)
	if !bytes.Equal(raw, content) {
		t.Fatalf("download=%q", raw)
	}

	newer := []byte("version two")
	d2 := sha256.Sum256(newer)
	start2 := dispatchFileTest(t, s, admin, "files.upload.create", map[string]any{"scope": "user", "path": "hello.txt", "size": len(newer), "sha256": hex.EncodeToString(d2[:]), "overwrite": true})
	if !start2.OK {
		t.Fatalf("replace ticket: %#v", start2)
	}
	m2 := resultObject(t, start2.Result)
	r2 := httptest.NewRequest(http.MethodPut, "/_nelvi/files/upload", bytes.NewReader(newer))
	r2.Header.Set("Authorization", "NelviFile "+m2["transferToken"].(string))
	rr2 := httptest.NewRecorder()
	s.fileDataHandler().ServeHTTP(rr2, r2)
	if rr2.Code != http.StatusCreated {
		t.Fatalf("replace=%d %s", rr2.Code, rr2.Body.String())
	}
	versions := dispatchFileTest(t, s, admin, "files.versions.list", map[string]any{"id": id})
	if !versions.OK {
		t.Fatalf("versions=%#v", versions)
	}
	items := objectList(resultObject(t, versions.Result)["items"])
	if len(items) != 2 {
		t.Fatalf("versions=%#v", items)
	}
}

func TestVirtualFileRejectsTraversalAndRequiresTransferHeader(t *testing.T) {
	s, _, admin := fileTestServer(t)
	bad := dispatchFileTest(t, s, admin, "files.upload.create", map[string]any{"scope": "user", "path": "../escape.txt", "size": 1})
	if bad.OK {
		t.Fatalf("traversal accepted: %#v", bad)
	}
	ok := dispatchFileTest(t, s, admin, "files.upload.create", map[string]any{"scope": "user", "path": "safe.txt", "size": 1})
	if !ok.OK {
		t.Fatalf("ticket=%#v error=%+v", ok, ok.Error)
	}
	rr := httptest.NewRecorder()
	s.fileDataHandler().ServeHTTP(rr, httptest.NewRequest(http.MethodPut, "/_nelvi/files/upload", bytes.NewBufferString("x")))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("missing transfer auth=%d", rr.Code)
	}
}

func TestUploadTicketCannotOverwritePathThatChangedAfterAuthorization(t *testing.T) {
	s, dataStore, admin := fileTestServer(t)
	original := []byte("original")
	first := dispatchFileTest(t, s, admin, "files.upload.create", map[string]any{"scope": "user", "path": "race.txt", "size": len(original)})
	if !first.OK {
		t.Fatalf("initial ticket: %#v error=%+v", first, first.Error)
	}
	firstToken := resultObject(t, first.Result)["transferToken"].(string)
	firstReq := httptest.NewRequest(http.MethodPut, "/_nelvi/files/upload", bytes.NewReader(original))
	firstReq.Header.Set("Authorization", "NelviFile "+firstToken)
	firstRR := httptest.NewRecorder()
	s.fileDataHandler().ServeHTTP(firstRR, firstReq)
	if firstRR.Code != http.StatusCreated {
		t.Fatalf("initial upload=%d %s", firstRR.Code, firstRR.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(firstRR.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	originalID := created["id"].(string)

	replacement := []byte("replacement")
	ticket := dispatchFileTest(t, s, admin, "files.upload.create", map[string]any{"scope": "user", "path": "race.txt", "size": len(replacement), "overwrite": true})
	if !ticket.OK {
		t.Fatalf("overwrite ticket: %#v", ticket)
	}

	if _, err := dataStore.DeleteFileTree(context.Background(), originalID); err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.CreateFile(context.Background(), store.FileCreateInput{Kind: store.FileKindFile, Name: "race.txt", Path: "/organizations/" + admin.OrganizationID + "/users/" + admin.ID + "/race.txt", ParentPath: "/organizations/" + admin.OrganizationID + "/users/" + admin.ID, OrganizationID: admin.OrganizationID, Scope: store.FileScopeUser, OwnerID: admin.ID, OwnerUsername: admin.Username, MIME: "text/plain", Size: 1, SHA256: "other", BlobKey: "other"}); err != nil {
		t.Fatal(err)
	}

	token := resultObject(t, ticket.Result)["transferToken"].(string)
	req := httptest.NewRequest(http.MethodPut, "/_nelvi/files/upload", bytes.NewReader(replacement))
	req.Header.Set("Authorization", "NelviFile "+token)
	rr := httptest.NewRecorder()
	s.fileDataHandler().ServeHTTP(rr, req)
	if rr.Code != http.StatusConflict {
		t.Fatalf("stale overwrite ticket status=%d body=%s", rr.Code, rr.Body.String())
	}
}

func TestFilesListProvisionsDefaultUserFolders(t *testing.T) {
	s, dataStore, admin := fileTestServer(t)
	response := dispatchFileTest(t, s, admin, "files.list", map[string]any{"scope": "user", "path": "/"})
	if !response.OK {
		t.Fatalf("list user root: %#v error=%+v", response, response.Error)
	}
	result := resultObject(t, response.Result)
	items := result["items"].([]any)
	found := map[string]bool{}
	for _, raw := range items {
		item := raw.(map[string]any)
		if name, _ := item["name"].(string); name != "" {
			found[name] = true
		}
	}
	for _, name := range []string{"Dokumente", "Bilder", "Videos", "Downloads", "Musik"} {
		if !found[name] {
			t.Fatalf("default folder %q missing from user root: %#v", name, found)
		}
		path := "/organizations/" + admin.OrganizationID + "/users/" + admin.ID + "/" + name
		item, ok := mustS1eFileByPath(t, dataStore, path)
		if !ok || item.Kind != store.FileKindFolder || item.OwnerID != admin.ID {
			t.Fatalf("default folder %q not persisted correctly: %#v", name, item)
		}
	}
}

func TestFileMIMERegistryCoversPreviewAndMediaTypes(t *testing.T) {
	for _, test := range []struct {
		name   string
		prefix []byte
		want   string
	}{
		{"notes.md", []byte("# Heading\nMarkdown"), "text/markdown"},
		{"song.mp3", []byte{0, 1, 2, 3}, "audio/mpeg"},
		{"clip.mp4", []byte{0, 1, 2, 3}, "video/mp4"},
	} {
		if got := detectFileMIME(test.name, test.prefix); got != test.want {
			t.Fatalf("detectFileMIME(%q)=%q want %q", test.name, got, test.want)
		}
	}
	if got := detectFileMIME("malicious.pdf", []byte("<html><script>alert(1)</script></html>")); !strings.HasPrefix(got, "text/html") {
		t.Fatalf("active content MIME was overridden: %q", got)
	}
}

func TestDefaultUserFoldersCannotBeMovedOrDeleted(t *testing.T) {
	s, _, admin := fileTestServer(t)
	listed := dispatchFileTest(t, s, admin, "files.list", map[string]any{"scope": "user", "path": "/"})
	if !listed.OK {
		t.Fatalf("list root: %#v", listed)
	}
	items := resultObject(t, listed.Result)["items"].([]any)
	var documents map[string]any
	for _, raw := range items {
		item := raw.(map[string]any)
		if item["name"] == "Dokumente" {
			documents = item
			break
		}
	}
	if documents == nil {
		t.Fatal("standard folder Dokumente not found")
	}
	if documents["protectedDefaultFolder"] != true || documents["canMove"] != false || documents["canDelete"] != false {
		t.Fatalf("standard folder protection metadata=%#v", documents)
	}
	id := documents["id"]
	deleted := dispatchFileTest(t, s, admin, "files.delete", map[string]any{"id": id})
	if deleted.OK || deleted.Error == nil || deleted.Error.Code != "FILE_DEFAULT_FOLDER_PROTECTED" {
		t.Fatalf("standard folder delete should be rejected: %#v", deleted)
	}
	moved := dispatchFileTest(t, s, admin, "files.move", map[string]any{"id": id, "path": "/MovedDocuments"})
	if moved.OK || moved.Error == nil || moved.Error.Code != "FILE_DEFAULT_FOLDER_PROTECTED" {
		t.Fatalf("standard folder move should be rejected: %#v", moved)
	}
}

func TestZipArchiveContentsAreListedWithoutExtraction(t *testing.T) {
	s, _, admin := fileTestServer(t)
	var payload bytes.Buffer
	writer := zip.NewWriter(&payload)
	entry, err := writer.Create("docs/readme.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte("# Inside archive")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	content := payload.Bytes()
	digest := sha256.Sum256(content)
	start := dispatchFileTest(t, s, admin, "files.upload.create", map[string]any{"scope": "user", "path": "sample.zip", "size": len(content), "sha256": hex.EncodeToString(digest[:])})
	if !start.OK {
		t.Fatalf("ZIP upload ticket: %#v error=%+v", start, start.Error)
	}
	token := resultObject(t, start.Result)["transferToken"].(string)
	req := httptest.NewRequest(http.MethodPut, "/_nelvi/files/upload", bytes.NewReader(content))
	req.Header.Set("Authorization", "NelviFile "+token)
	rr := httptest.NewRecorder()
	s.fileDataHandler().ServeHTTP(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("ZIP upload=%d %s", rr.Code, rr.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	result := dispatchFileTest(t, s, admin, "files.archive.list", map[string]any{"id": created["id"]})
	if !result.OK {
		t.Fatalf("archive list: %#v error=%+v", result, result.Error)
	}
	entries := objectList(resultObject(t, result.Result)["items"])
	if len(entries) != 1 || entries[0]["name"] != "docs/readme.md" || entries[0]["mime"] != "text/markdown" {
		t.Fatalf("archive entries=%#v", entries)
	}
}

func TestSharedRootViewsSeparateIncomingAndOwnedShares(t *testing.T) {
	s, dataStore, admin := fileTestServer(t)
	root := "/organizations/" + admin.OrganizationID + "/shared"
	owned, err := dataStore.CreateFolder(context.Background(), store.FileCreateInput{Kind: store.FileKindFolder, Name: "Von mir", Path: root + "/Von mir", ParentPath: root, OrganizationID: admin.OrganizationID, Scope: store.FileScopeShared, OwnerID: admin.ID, OwnerUsername: admin.Username})
	if err != nil {
		t.Fatal(err)
	}
	incoming, err := dataStore.CreateFolder(context.Background(), store.FileCreateInput{Kind: store.FileKindFolder, Name: "Mit mir", Path: root + "/Mit mir", ParentPath: root, OrganizationID: admin.OrganizationID, Scope: store.FileScopeShared, OwnerID: "user-other", OwnerUsername: "andere"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.SetFileGrants(context.Background(), incoming.ID, []store.FileGrant{{PrincipalType: "user", PrincipalID: admin.ID, Permissions: []string{"read"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.CreateFolder(context.Background(), store.FileCreateInput{Kind: store.FileKindFolder, Name: "Nicht geteilt", Path: root + "/Nicht geteilt", ParentPath: root, OrganizationID: admin.OrganizationID, Scope: store.FileScopeShared, OwnerID: "user-third", OwnerUsername: "dritte"}); err != nil {
		t.Fatal(err)
	}

	byMe := dispatchFileTest(t, s, admin, "files.list", map[string]any{"scope": "shared", "path": "/", "view": "by-me"})
	if !byMe.OK {
		t.Fatalf("by-me list: %#v error=%+v", byMe, byMe.Error)
	}
	byMeItems := resultObject(t, byMe.Result)["items"].([]any)
	if len(byMeItems) != 1 || byMeItems[0].(map[string]any)["id"] != owned.ID {
		t.Fatalf("by-me view=%#v", byMeItems)
	}

	withMe := dispatchFileTest(t, s, admin, "files.list", map[string]any{"scope": "shared", "path": "/", "view": "with-me"})
	if !withMe.OK {
		t.Fatalf("with-me list: %#v error=%+v", withMe, withMe.Error)
	}
	withMeItems := resultObject(t, withMe.Result)["items"].([]any)
	if len(withMeItems) != 1 || withMeItems[0].(map[string]any)["id"] != incoming.ID {
		t.Fatalf("with-me view=%#v", withMeItems)
	}
}

func TestFileDirectorySnapshotExposesLiveMetadataAndPublishesScopedChanges(t *testing.T) {
	s, _, admin := fileTestServer(t)
	listed := dispatchFileTest(t, s, admin, "files.list", map[string]any{"scope": "user", "path": "/Dokumente"})
	if !listed.OK {
		t.Fatalf("list: %#v error=%+v", listed, listed.Error)
	}
	result := resultObject(t, listed.Result)
	directoryPath, _ := result["directoryPath"].(string)
	wantDirectory := "/organizations/" + admin.OrganizationID + "/users/" + admin.ID + "/Dokumente"
	if directoryPath != wantDirectory {
		t.Fatalf("directoryPath=%q want=%q", directoryPath, wantDirectory)
	}
	if result["viewerId"] != admin.ID || result["live"] != true {
		t.Fatalf("live snapshot metadata=%#v", result)
	}

	created := dispatchFileTest(t, s, admin, "files.folder.create", map[string]any{"scope": "user", "parentPath": "/Dokumente", "name": "Live"})
	if !created.OK {
		t.Fatalf("create folder: %#v error=%+v", created, created.Error)
	}
	events, err := s.eventBus.Replay(context.Background(), 0, 64)
	if err != nil {
		t.Fatal(err)
	}
	var live protocol.Event
	found := false
	for _, event := range events {
		if event.Topic == "nelvi.file.created" {
			live = event
			found = true
		}
	}
	if !found {
		t.Fatalf("no live file event in %#v", events)
	}
	if live.OrganizationID != admin.OrganizationID {
		t.Fatalf("organization=%q want=%q", live.OrganizationID, admin.OrganizationID)
	}
	payload, ok := live.Data.(map[string]any)
	if !ok || payload["change"] != "created" || payload["directoryPath"] != wantDirectory {
		t.Fatalf("payload=%#v", live.Data)
	}
	item, ok := resultObject(t, payload["item"]), payload["item"] != nil
	if !ok || item["name"] != "Live" || item["parentPath"] != wantDirectory {
		t.Fatalf("item=%#v", payload["item"])
	}

	if allowed, err := s.fileEventAllowed(context.Background(), admin, live.Data); err != nil || !allowed {
		t.Fatal("own live file event was not authorized")
	}
}

func TestFileMovePublishesLiveSourceAndDestinationMetadata(t *testing.T) {
	s, _, admin := fileTestServer(t)
	listed := dispatchFileTest(t, s, admin, "files.list", map[string]any{"scope": "user", "path": "/Dokumente"})
	if !listed.OK {
		t.Fatalf("provision standard folders: %#v error=%+v", listed, listed.Error)
	}
	source := dispatchFileTest(t, s, admin, "files.folder.create", map[string]any{"scope": "user", "parentPath": "/Dokumente", "name": "Quelle"})
	if !source.OK {
		t.Fatalf("create source: %#v error=%+v", source, source.Error)
	}
	target := dispatchFileTest(t, s, admin, "files.folder.create", map[string]any{"scope": "user", "parentPath": "/Dokumente", "name": "Ziel"})
	if !target.OK {
		t.Fatalf("create target: %#v error=%+v", target, target.Error)
	}
	sourceItem := resultObject(t, source.Result)
	moved := dispatchFileTest(t, s, admin, "files.move", map[string]any{"id": sourceItem["id"], "path": "/Dokumente/Ziel/Quelle"})
	if !moved.OK {
		t.Fatalf("move: %#v error=%+v", moved, moved.Error)
	}
	movedItem := resultObject(t, moved.Result)
	wantParent := "/organizations/" + admin.OrganizationID + "/users/" + admin.ID + "/Dokumente/Ziel"
	if movedItem["parentPath"] != wantParent {
		t.Fatalf("moved parentPath=%v want=%q", movedItem["parentPath"], wantParent)
	}

	events, err := s.eventBus.Replay(context.Background(), 0, 64)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, event := range events {
		if event.Topic != "nelvi.file.updated" {
			continue
		}
		payload, ok := event.Data.(map[string]any)
		if !ok || payload["change"] != "moved" || payload["itemId"] != sourceItem["id"] {
			continue
		}
		before := resultObject(t, payload["before"])
		item := resultObject(t, payload["item"])
		if before["parentPath"] == item["parentPath"] {
			t.Fatalf("move event did not expose source/destination directories: %#v", payload)
		}
		if item["parentPath"] != wantParent {
			t.Fatalf("move event destination=%v want=%q", item["parentPath"], wantParent)
		}
		found = true
		break
	}
	if !found {
		t.Fatalf("no moved live event in %#v", events)
	}
}

// RC10.47: the Apps package importer must upload to the existing virtual temp
// root. Uploading into an uncreated subfolder returns a 409 on the data plane.
func TestTemporaryPackageUploadRootAndRepeatedSelection(t *testing.T) {
	s, dataStore, admin := fileTestServer(t)
	payload := []byte("local-package-upload-smoke")
	for _, filename := range []string{
		"11111111-1111-4111-8111-111111111111-calculator.napp",
		"22222222-2222-4222-8222-222222222222-calculator.napp",
	} {
		start := dispatchFileTest(t, s, admin, "files.upload.create", map[string]any{
			"scope": "temp", "path": "/" + filename, "size": len(payload),
		})
		if !start.OK {
			t.Fatalf("temp ticket for %q failed: %+v", filename, start.Error)
		}
		token := resultObject(t, start.Result)["transferToken"].(string)
		req := httptest.NewRequest(http.MethodPut, "/_nelvi/files/upload", bytes.NewReader(payload))
		req.Header.Set("Authorization", "NelviFile "+token)
		result := httptest.NewRecorder()
		s.fileDataHandler().ServeHTTP(result, req)
		if result.Code != http.StatusCreated {
			t.Fatalf("temp upload for %q failed with HTTP %d: %s", filename, result.Code, result.Body.String())
		}
		var response map[string]any
		if err := json.Unmarshal(result.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		stored, ok := mustS1eFileByID(t, dataStore, response["id"].(string))
		if !ok || !stored.Temporary || stored.Path != "/organizations/"+admin.OrganizationID+"/temp/"+admin.ID+"/"+filename {
			t.Fatalf("unexpected uploaded temp record: %+v", stored)
		}
	}
}

// Terminal cp must use the same canonical File Service reservation and blob
// reference accounting as a browser upload, never a parallel file store.
func TestTerminalFileCopyPreservesBlobThroughOriginalRemoval(t *testing.T) {
	s, dataStore, admin := fileTestServer(t)
	content := []byte("Nelvi terminal copy source\n")
	digest := sha256.Sum256(content)
	started := dispatchFileTest(t, s, admin, "files.upload.create", map[string]any{"scope": "user", "path": "source.txt", "size": len(content), "sha256": hex.EncodeToString(digest[:])})
	if !started.OK {
		t.Fatalf("upload ticket: %+v", started.Error)
	}
	token := resultObject(t, started.Result)["transferToken"].(string)
	request := httptest.NewRequest(http.MethodPut, "/_nelvi/files/upload", bytes.NewReader(content))
	request.Header.Set("Authorization", "NelviFile "+token)
	upload := httptest.NewRecorder()
	s.fileDataHandler().ServeHTTP(upload, request)
	if upload.Code != http.StatusCreated {
		t.Fatalf("upload %d: %s", upload.Code, upload.Body.String())
	}
	var source map[string]any
	if err := json.Unmarshal(upload.Body.Bytes(), &source); err != nil {
		t.Fatal(err)
	}
	sourceID := source["id"].(string)
	copied := dispatchFileTest(t, s, admin, "files.copy", map[string]any{"id": sourceID, "path": "copy.txt"})
	if !copied.OK {
		t.Fatalf("files.copy: %+v", copied.Error)
	}
	copyID := resultObject(t, copied.Result)["id"].(string)
	copyRecord, ok := mustS1eFileByID(t, dataStore, copyID)
	if !ok {
		t.Fatal("copy missing")
	}
	original, _ := mustS1eFileByID(t, dataStore, sourceID)
	if copyRecord.BlobKey != original.BlobKey || copyRecord.Path == original.Path {
		t.Fatalf("copy must have independent path and shared immutable blob: %+v", copyRecord)
	}
	deleted := dispatchFileTest(t, s, admin, "files.delete", map[string]any{"id": sourceID})
	if !deleted.OK {
		t.Fatalf("source removal failed: %+v", deleted.Error)
	}
	blob, err := s.fileBlobs.Open(copyRecord.BlobKey)
	if err != nil {
		t.Fatalf("copy blob lost after source removal: %v", err)
	}
	defer blob.Close()
	actual, err := io.ReadAll(blob)
	if err != nil || !bytes.Equal(actual, content) {
		t.Fatalf("copy data: %q err=%v", actual, err)
	}
}

func TestLocalizedDefaultUserFoldersKeepStorageIdentity(t *testing.T) {
	s, db, admin := fileTestServer(t)
	list := func() map[string]map[string]any {
		t.Helper()
		r := dispatchFileTest(t, s, admin, "files.list", map[string]any{"scope": "user", "path": "/"})
		if !r.OK {
			t.Fatalf("list: %+v", r.Error)
		}
		result := map[string]map[string]any{}
		for _, raw := range resultObject(t, r.Result)["items"].([]any) {
			item := raw.(map[string]any)
			result[item["name"].(string)] = item
		}
		return result
	}
	en := list()
	if en["Bilder"]["displayName"] != "Pictures" || en["Dokumente"]["displayName"] != "Documents" {
		t.Fatalf("English names: %#v", en)
	}
	if _, err := db.SetSetting(context.Background(), store.SettingScopeUser, admin.ID, "ui", "locale", "de-DE"); err != nil {
		t.Fatal(err)
	}
	de := list()
	if de["Bilder"]["displayName"] != "Bilder" || de["Bilder"]["id"] != en["Bilder"]["id"] || len(de) != len(en) {
		t.Fatalf("German identity changed: %#v", de)
	}
	r := dispatchFileTest(t, s, admin, "files.folder.create", map[string]any{"scope": "user", "path": "/Pictures"})
	if !r.OK {
		t.Fatalf("custom folder: %+v", r.Error)
	}
	if _, err := db.SetSetting(context.Background(), store.SettingScopeUser, admin.ID, "ui", "locale", "en-US"); err != nil {
		t.Fatal(err)
	}
	collision := list()
	if collision["Pictures"]["displayName"] != "Pictures" || collision["Bilder"]["displayName"] != "Pictures (Nelvi)" || collision["Bilder"]["id"] != en["Bilder"]["id"] {
		t.Fatalf("collision: %#v", collision)
	}
	names, readErr := s.userFolderNames(s1dTestContext(), admin, "en-US")
	if readErr != nil {
		t.Fatal(readErr)
	}
	if names.canonicalPath("/Pictures/one") != "/Pictures/one" || names.canonicalPath("/Pictures (Nelvi)/one") != "/Bilder/one" || names.displayPath("/Bilder/one") != "/Pictures (Nelvi)/one" {
		t.Fatalf("ambiguous path: %#v", names)
	}
}
