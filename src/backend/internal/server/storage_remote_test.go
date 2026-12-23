package server

import "context"

import (
	"strings"
	"testing"

	"nelvi/internal/store"
)

func TestRemoteFileIDsAreOpaqueAndPathBound(t *testing.T) {
	gotID := remoteFileID("storage-abc", "/Report 2026/notes.txt")
	if strings.Contains(gotID, "Report") || !strings.HasPrefix(gotID, remoteFilePrefix) {
		t.Fatalf("remote file ID leaked underlying path: %q", gotID)
	}
	source, p, err := parseRemoteFileID(gotID)
	if err != nil || source != "storage-abc" || p != "/Report 2026/notes.txt" {
		t.Fatalf("bad external ID roundtrip: %q %q %v", source, p, err)
	}
	for _, invalid := range []string{"external:", "file:123", remoteFileID("storage-abc", "/../../etc/passwd"), remoteFileID("", "/file"), remoteFileID("storage-abc", "/foo/../bar")} {
		if _, _, err := parseRemoteFileID(invalid); err == nil {
			t.Fatalf("unsafe remote ID was accepted: %q", invalid)
		}
	}
}

func TestRemoteAccessReevaluatedAfterAssignmentRevocation(t *testing.T) {
	s, db, admin := fileTestServer(t)
	created := dispatchFileTest(t, s, admin, "storage.sources.save", map[string]any{"name": "Company WebDAV", "provider": "webdav", "endpoint": "https://storage.example.invalid/dav", "root": "/files"})
	if !created.OK {
		t.Fatalf("create source: %+v", created.Error)
	}
	src := created.Result.(store.StorageSource)
	grantResult := dispatchFileTest(t, s, admin, "storage.assignments.create", map[string]any{"principalId": admin.OrganizationID, "targetId": src.ID, "mode": "write"})
	if !grantResult.OK {
		t.Fatalf("assignment: %+v", grantResult.Error)
	}
	grant := grantResult.Result.(store.StorageAssignment)
	reader, err := db.CreateUser(context.Background(), "storage-remote-reader", "Remote reader", "user", "StorageReader123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetOrganizationAssignment(context.Background(), admin.OrganizationID, reader.ID, "member", nil); err != nil {
		t.Fatal(err)
	}
	member, ok := mustContextualUserRead(t, db, reader.ID, admin.OrganizationID)
	if !ok {
		t.Fatal("missing organization context")
	}
	if _, err := s.userExternalSource(s1dTestContext(), member, src.ID, true); err != nil {
		t.Fatalf("expected write access: %v", err)
	}
	if result := dispatchFileTest(t, s, admin, "storage.assignments.revoke", map[string]any{"id": grant.ID}); !result.OK {
		t.Fatalf("revoke: %+v", result.Error)
	}
	if _, err := s.userExternalSource(s1dTestContext(), member, src.ID, false); err == nil {
		t.Fatal("revoked source remained accessible")
	}
	// Opaque file IDs are never authority: an ID cannot bypass the revoked grant.
	parsedSource, _, err := parseRemoteFileID(remoteFileID(src.ID, "/private.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.userExternalSource(s1dTestContext(), member, parsedSource, false); err == nil {
		t.Fatal("opaque file ID bypassed revocation")
	}
}
