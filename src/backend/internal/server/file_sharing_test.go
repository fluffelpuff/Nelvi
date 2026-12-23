package server

import "context"

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"nelvi/internal/store"
)

func fileShareMember(t *testing.T, db *store.Store, orgID, username string) store.PublicUser {
	t.Helper()
	created, err := db.CreateUserInOrganization(context.Background(), username, username, "user", "test-password-safe", nil, orgID, "member", nil)
	if err != nil {
		t.Fatal(err)
	}
	member, ok := mustContextualUserRead(t, db, created.ID, orgID)
	if !ok {
		t.Fatal("member has no organization context")
	}
	return member
}

func fileShareTestFile(t *testing.T, db *store.Store, owner store.PublicUser) store.FileRecord {
	t.Helper()
	root := "/organizations/" + owner.OrganizationID + "/users/" + owner.ID
	file, err := db.CreateFile(context.Background(), store.FileCreateInput{
		OrganizationID: owner.OrganizationID, Scope: store.FileScopeUser, Kind: store.FileKindFile,
		Name: "shared-test.txt", Path: root + "/shared-test.txt", ParentPath: root,
		OwnerID: owner.ID, OwnerUsername: owner.Username,
		MIME: "text/plain", BlobKey: "initial-blob-key", SHA256: "initial-sha256", Size: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	return file
}

func TestFilesOrganizationMemberSharingAndRevocation(t *testing.T) {
	server, db, owner := fileTestServer(t)
	bob := fileShareMember(t, db, owner.OrganizationID, "share-bob")
	outsiderOrg, err := db.CreateOrganization(context.Background(), "Other organization", "other-sharing-org")
	if err != nil {
		t.Fatal(err)
	}
	outsider := fileShareMember(t, db, outsiderOrg.ID, "share-outsider")
	file := fileShareTestFile(t, db, owner)
	if response := dispatchFileTest(t, server, owner, "files.shares.set", map[string]any{"id": file.ID, "recipient": "user:" + outsider.ID, "mode": "read"}); response.OK {
		t.Fatal("a user in another organization received an ACL grant")
	}
	if response := dispatchFileTest(t, server, bob, "files.stat", map[string]any{"id": file.ID}); response.OK {
		t.Fatal("unshared personal file was visible")
	}
	if response := dispatchFileTest(t, server, owner, "files.shares.set", map[string]any{"id": file.ID, "recipient": "user:" + bob.ID, "mode": "read"}); !response.OK {
		t.Fatalf("grant: %+v", response.Error)
	}
	if response := dispatchFileTest(t, server, bob, "files.stat", map[string]any{"id": file.ID}); !response.OK {
		t.Fatalf("recipient cannot read shared file: %+v", response.Error)
	}
	// A download capability issued while the share was live becomes useless
	// immediately after revocation; it does not keep access until its TTL.
	issued := dispatchFileTest(t, server, bob, "files.download.create", map[string]any{"id": file.ID})
	if !issued.OK {
		t.Fatalf("download ticket: %+v", issued.Error)
	}
	oldDownloadToken := resultObject(t, issued.Result)["transferToken"].(string)
	incoming := dispatchFileTest(t, server, bob, "files.list", map[string]any{"scope": "shared", "path": "/", "view": "with-me"})
	if !incoming.OK {
		t.Fatalf("incoming shared list: %+v", incoming.Error)
	}
	items := resultObject(t, incoming.Result)["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != file.ID || items[0].(map[string]any)["canDelete"] != false {
		t.Fatalf("incoming list escaped ACL: %+v", items)
	}
	if response := dispatchFileTest(t, server, bob, "files.delete", map[string]any{"id": file.ID}); response.OK {
		t.Fatal("recipient deleted shared personal file")
	}
	if response := dispatchFileTest(t, server, bob, "files.shares.set", map[string]any{"id": file.ID, "recipient": "user:" + outsider.ID, "mode": "read"}); response.OK {
		t.Fatal("recipient re-shared another user's file")
	}
	if response := dispatchFileTest(t, server, owner, "files.shares.set", map[string]any{"id": file.ID, "recipient": "user:" + bob.ID, "mode": "remove"}); !response.OK {
		t.Fatalf("revoke: %+v", response.Error)
	}
	if response := dispatchFileTest(t, server, bob, "files.stat", map[string]any{"id": file.ID}); response.OK {
		t.Fatal("revoked recipient retained file access")
	}
	req := httptest.NewRequest(http.MethodGet, "/_nelvi/files/download", nil)
	req.Header.Set("Authorization", "NelviFile "+oldDownloadToken)
	rr := httptest.NewRecorder()
	server.fileDataHandler().ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("revoked download ticket still worked: %d %s", rr.Code, rr.Body.String())
	}
	after := dispatchFileTest(t, server, bob, "files.list", map[string]any{"scope": "shared", "path": "/", "view": "with-me"})
	if after.OK && len(resultObject(t, after.Result)["items"].([]any)) != 0 {
		t.Fatal("revoked share is still listed")
	}
}

func TestFilesOrganizationGroupsAndSharedWriteTicketRevocation(t *testing.T) {
	srv, db, owner := fileTestServer(t)
	bob := fileShareMember(t, db, owner.OrganizationID, "share-group-bob")
	group, err := db.CreateOrganizationGroup(context.Background(), owner.OrganizationID, "Share Writers", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.SetOrganizationAssignment(context.Background(), owner.OrganizationID, bob.ID, "member", []string{group.ID}); err != nil {
		t.Fatal(err)
	}
	bob, _ = mustContextualUserRead(t, db, bob.ID, owner.OrganizationID)
	file := fileShareTestFile(t, db, owner)
	if response := dispatchFileTest(t, srv, owner, "files.shares.set", map[string]any{"id": file.ID, "recipient": "group:" + group.ID, "mode": "write"}); !response.OK {
		t.Fatalf("group grant: %+v", response.Error)
	}
	if response := dispatchFileTest(t, srv, bob, "files.stat", map[string]any{"id": file.ID}); !response.OK {
		t.Fatalf("group member cannot stat: %+v", response.Error)
	}
	start := dispatchFileTest(t, srv, bob, "files.upload.create", map[string]any{"id": file.ID, "size": 3, "overwrite": true, "expectedVersion": file.Version})
	if !start.OK {
		t.Fatalf("shared write ticket: %+v", start.Error)
	}
	ticket := resultObject(t, start.Result)["transferToken"].(string)
	if response := dispatchFileTest(t, srv, owner, "files.shares.set", map[string]any{"id": file.ID, "recipient": "group:" + group.ID, "mode": "remove"}); !response.OK {
		t.Fatalf("revoke group: %+v", response.Error)
	}
	req := httptest.NewRequest(http.MethodPut, "/_nelvi/files/upload", bytes.NewReader([]byte("new")))
	req.Header.Set("Authorization", "NelviFile "+ticket)
	rr := httptest.NewRecorder()
	srv.fileDataHandler().ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("old write ticket remained valid: %d %s", rr.Code, rr.Body.String())
	}
	if _, ok := mustS1eFileByID(t, db, file.ID); !ok {
		t.Fatal("shared file lost after denied upload")
	}
	if response := dispatchFileTest(t, srv, owner, "files.shares.set", map[string]any{"id": file.ID, "recipient": "group:" + group.ID, "mode": "write"}); !response.OK {
		t.Fatalf("regrant: %+v", response.Error)
	}
	// A newly issued upload passes the same normal File Service data plane.
	fresh := dispatchFileTest(t, srv, bob, "files.upload.create", map[string]any{"id": file.ID, "size": 3, "overwrite": true, "expectedVersion": file.Version})
	if !fresh.OK {
		t.Fatalf("new write ticket: %+v", fresh.Error)
	}
	token := resultObject(t, fresh.Result)["transferToken"].(string)
	req = httptest.NewRequest(http.MethodPut, "/_nelvi/files/upload", bytes.NewReader([]byte("new")))
	req.Header.Set("Authorization", "NelviFile "+token)
	rr = httptest.NewRecorder()
	srv.fileDataHandler().ServeHTTP(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("shared upload failed: %d %s", rr.Code, rr.Body.String())
	}
	var updated map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated["version"].(float64) != float64(file.Version+1) || updated["ownerId"] != owner.ID {
		t.Fatalf("shared write changed ownership or did not version: %+v", updated)
	}
	stale := dispatchFileTest(t, srv, bob, "files.upload.create", map[string]any{"id": file.ID, "size": 3, "overwrite": true, "expectedVersion": file.Version})
	if stale.OK || stale.Error.Code != "FILE_VERSION_CONFLICT" {
		t.Fatalf("stale shared write accepted: %+v", stale)
	}
}
