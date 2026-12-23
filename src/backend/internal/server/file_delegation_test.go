package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nelvi/internal/filetransfer"
	"nelvi/internal/store"
)

// Delegated transfers carry the original Workspace session and use the
// internal service-only transfer route, just like serviceDelegatedFileHostCall.
func delegatedTransferTestContext(t *testing.T, s *Server, db *store.Store, user store.PublicUser) context.Context {
	t.Helper()
	_, session, err := db.CreateSession(context.Background(), user.ID, "file-delegation-test", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return serviceFileContext(context.Background(), &filetransfer.WorkspaceAuthority{
		Kind: s.workspaceAccessKind(context.Background()), Host: "example.com", SessionID: session.ID, UserID: user.ID, OrganizationID: session.OrganizationID,
	})
}

func TestDelegatedFileDownloadIsSingleFileAndImmediatelyRevocable(t *testing.T) {
	s, db, user := fileTestServer(t)
	payload := []byte("private test document")
	issued := dispatchFileTest(t, s, user, "files.upload.create", map[string]any{"scope": "user", "path": "original.txt", "size": len(payload)})
	if !issued.OK {
		t.Fatalf("upload request: %+v", issued.Error)
	}
	token := issued.Result.(map[string]any)["transferToken"].(string)
	upload := httptest.NewRequest(http.MethodPut, "/_nelvi/files/upload", bytes.NewReader(payload))
	upload.Header.Set("Authorization", "NelviFile "+token)
	received := httptest.NewRecorder()
	s.fileDataHandler().ServeHTTP(received, upload)
	if received.Code != http.StatusCreated {
		t.Fatalf("upload status %d: %s", received.Code, received.Body.String())
	}
	var entry struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(received.Body.Bytes(), &entry); err != nil {
		t.Fatal(err)
	}
	other, err := db.CreateFile(context.Background(), store.FileCreateInput{Kind: store.FileKindFile, OrganizationID: user.OrganizationID, Scope: store.FileScopeUser, OwnerID: user.ID, Name: "second.txt", Path: "/organizations/" + user.OrganizationID + "/users/" + user.ID + "/second.txt", ParentPath: "/organizations/" + user.OrganizationID + "/users/" + user.ID})
	if err != nil {
		t.Fatal(err)
	}
	delegation := store.FileDelegation{ID: strings.Repeat("a", 64), SurfaceRouteID: strings.Repeat("b", 64), FileID: entry.ID, OrganizationID: user.OrganizationID, UserID: user.ID, InstanceID: "instance-test", Mode: "read", ExpiresAt: time.Now().UTC().Add(time.Minute)}
	if err := db.GrantFileDelegation(context.Background(), delegation); err != nil {
		t.Fatal(err)
	}
	if _, ok := mustS1eValidFileDelegation(t, db, delegation.ID, other.ID, user.OrganizationID, delegation.InstanceID, "read"); ok {
		t.Fatal("delegation escaped single file")
	}
	if _, ok := mustS1eValidFileDelegation(t, db, delegation.ID, entry.ID, "another-org", delegation.InstanceID, "read"); ok {
		t.Fatal("delegation escaped tenant")
	}
	if _, ok := mustS1eValidFileDelegation(t, db, delegation.ID, entry.ID, user.OrganizationID, "other-instance", "read"); ok {
		t.Fatal("delegation escaped instance")
	}
	if _, ok := mustS1eValidFileDelegation(t, db, delegation.ID, entry.ID, user.OrganizationID, delegation.InstanceID, "write"); ok {
		t.Fatal("read grant became write grant")
	}
	file, ok := mustS1eFileByID(t, db, entry.ID)
	if !ok {
		t.Fatal("file missing")
	}
	out, err := s.createFileDownloadTicketWithDelegation(delegatedTransferTestContext(t, s, db, user), file, 0, user.ID, delegation.ID)
	if err != nil {
		t.Fatal(err)
	}
	url := out["downloadUrl"].(string)
	if url != "/_nelvi/internal/files/download" {
		t.Fatalf("delegated download escaped internal route: %s", url)
	}
	download := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, url, nil)
		req.Header.Set("Authorization", "NelviFile "+out["transferToken"].(string))
		rr := httptest.NewRecorder()
		s.fileDataHandler().ServeHTTP(rr, req)
		return rr
	}

	publicRequest := httptest.NewRequest(http.MethodGet, "/_nelvi/files/download", nil)
	publicRequest.Header.Set("Authorization", "NelviFile "+out["transferToken"].(string))
	denied := httptest.NewRecorder()
	s.fileDataHandler().ServeHTTP(denied, publicRequest)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("public route accepted delegated token: %d", denied.Code)
	}
	if rr := download(); rr.Code != http.StatusOK || rr.Body.String() != string(payload) {
		t.Fatalf("read failed: %d %s", rr.Code, rr.Body.String())
	}
	db.RevokeFileDelegationsForRoute(context.Background(), delegation.SurfaceRouteID)
	if rr := download(); rr.Code != http.StatusForbidden {
		t.Fatalf("revoked read ticket still works: %d", rr.Code)
	}
}

func TestFileDelegationRejectsUntrustedFileScopesAndExpiredTokens(t *testing.T) {
	_, db, user := fileTestServer(t)
	folder, err := db.CreateFolder(context.Background(), store.FileCreateInput{Kind: store.FileKindFolder, OrganizationID: user.OrganizationID, Scope: store.FileScopeUser, OwnerID: user.ID, Name: "box", Path: "/organizations/" + user.OrganizationID + "/users/" + user.ID + "/box", ParentPath: "/organizations/" + user.OrganizationID + "/users/" + user.ID})
	if err != nil {
		t.Fatal(err)
	}
	g := store.FileDelegation{ID: strings.Repeat("a", 64), SurfaceRouteID: strings.Repeat("b", 64), FileID: folder.ID, OrganizationID: user.OrganizationID, UserID: user.ID, InstanceID: "instance-test", Mode: "read", ExpiresAt: time.Now().Add(time.Minute)}
	if err := db.GrantFileDelegation(context.Background(), g); err == nil {
		t.Fatal("folder was delegated")
	}
	g.FileID = "invalid"
	if err := db.GrantFileDelegation(context.Background(), g); err == nil {
		t.Fatal("missing file was delegated")
	}
	g.ExpiresAt = time.Now().Add(-time.Minute)
	if err := db.GrantFileDelegation(context.Background(), g); err == nil {
		t.Fatal("expired grant accepted")
	}
}

// A delegated upload cannot silently overwrite a newer file version. The
// reservation's immutable expected version is also checked at blob commit.
func TestDelegatedUploadRejectsConcurrentWriteAndRevocation(t *testing.T) {
	s, db, user := fileTestServer(t)
	initial := []byte("initial")
	issued := dispatchFileTest(t, s, user, "files.upload.create", map[string]any{"scope": "user", "path": "conflict.txt", "size": len(initial)})
	if !issued.OK {
		t.Fatalf("initial ticket: %+v", issued.Error)
	}
	send := func(url, token string, data []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, url, bytes.NewReader(data))
		req.Header.Set("Authorization", "NelviFile "+token)
		rr := httptest.NewRecorder()
		s.fileDataHandler().ServeHTTP(rr, req)
		return rr
	}
	saved := send("/_nelvi/files/upload", issued.Result.(map[string]any)["transferToken"].(string), initial)
	if saved.Code != http.StatusCreated {
		t.Fatalf("initial write: %d %s", saved.Code, saved.Body.String())
	}
	var file store.FileRecord
	if err := json.Unmarshal(saved.Body.Bytes(), &file); err != nil {
		t.Fatal(err)
	}
	grant := store.FileDelegation{ID: strings.Repeat("d", 64), SurfaceRouteID: strings.Repeat("e", 64), FileID: file.ID, OrganizationID: user.OrganizationID, UserID: user.ID, InstanceID: "instance-test", Mode: "write", ExpiresAt: time.Now().UTC().Add(time.Minute)}
	if err := db.GrantFileDelegation(context.Background(), grant); err != nil {
		t.Fatal(err)
	}
	delegatedCtx := delegatedTransferTestContext(t, s, db, user)
	makeTicket := func(data []byte, expected int) (map[string]any, error) {
		return s.createFileUploadTicket(delegatedCtx, fileUploadTicketInput{File: store.FileCreateInput{Kind: store.FileKindFile, OrganizationID: file.OrganizationID, Name: file.Name, Path: file.Path, ParentPath: file.ParentPath, Scope: file.Scope, OwnerID: file.OwnerID, OwnerUsername: file.OwnerUsername, Size: int64(len(data))}, ReplaceFileID: file.ID, Overwrite: true, DelegationID: grant.ID, ExpectedVersion: expected})
	}
	stale, err := makeTicket([]byte("stale"), file.Version)
	if err != nil {
		t.Fatal(err)
	}

	if stale["uploadUrl"] != "/_nelvi/internal/files/upload" {
		t.Fatalf("delegated upload escaped internal route: %v", stale["uploadUrl"])
	}
	// An ordinary user upload commits before the delegated transfer.
	newer := []byte("newer")
	updated := dispatchFileTest(t, s, user, "files.upload.create", map[string]any{"scope": "user", "path": "conflict.txt", "size": len(newer), "overwrite": true})
	if !updated.OK {
		t.Fatalf("concurrent upload: %+v", updated.Error)
	}
	rr := send("/_nelvi/files/upload", updated.Result.(map[string]any)["transferToken"].(string), newer)
	if rr.Code != http.StatusCreated {
		t.Fatalf("concurrent write: %d %s", rr.Code, rr.Body.String())
	}
	rr = send(stale["uploadUrl"].(string), stale["transferToken"].(string), []byte("stale"))
	if rr.Code != http.StatusConflict {
		t.Fatalf("stale overwrite allowed: %d %s", rr.Code, rr.Body.String())
	}
	current, ok := mustS1eFileByID(t, db, file.ID)
	if !ok || current.Version <= file.Version {
		t.Fatalf("revision did not change: %+v", current)
	}
	if _, err := makeTicket([]byte("x"), file.Version); err == nil {
		t.Fatal("stale revision accepted at reservation")
	}
	live, err := makeTicket([]byte("fresh"), current.Version)
	if err != nil {
		t.Fatal(err)
	}
	db.RevokeFileDelegation(context.Background(), grant.ID)
	rr = send(live["uploadUrl"].(string), live["transferToken"].(string), []byte("fresh"))
	if rr.Code != http.StatusForbidden {
		t.Fatalf("revoked ticket committed: %d %s", rr.Code, rr.Body.String())
	}
	unchanged, _ := mustS1eFileByID(t, db, file.ID)
	if unchanged.Version != current.Version {
		t.Fatalf("revoked grant changed file: %+v", unchanged)
	}
}
