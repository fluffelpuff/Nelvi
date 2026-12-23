package store

import "context"

import (
	"testing"
	"time"
)

func TestCleanupExpiredTemporaryFolderRemovesDescendants(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	expired := time.Now().UTC().Add(-time.Minute)
	later := time.Now().UTC().Add(time.Hour)
	folder, err := s.CreateFolder(context.Background(), FileCreateInput{Kind: FileKindFolder, Name: "export", Path: "/temp/user-1/export", ParentPath: "/temp/user-1", Scope: FileScopeTemp, OwnerID: "user-1", Temporary: true, ExpiresAt: &expired})
	if err != nil {
		t.Fatal(err)
	}
	child, err := s.CreateFile(context.Background(), FileCreateInput{Kind: FileKindFile, Name: "result.txt", Path: "/temp/user-1/export/result.txt", ParentPath: folder.Path, Scope: FileScopeTemp, OwnerID: "user-1", MIME: "text/plain", Size: 6, SHA256: "abc", BlobKey: "abc", Temporary: true, ExpiresAt: &later})
	if err != nil {
		t.Fatal(err)
	}
	removed, err := s.CleanupExpiredFiles(context.Background(), time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 2 {
		t.Fatalf("removed=%d %#v", len(removed), removed)
	}
	if _, ok := mustS1eFileByID(t, s, folder.ID); ok {
		t.Fatal("expired temporary folder still exists")
	}
	if _, ok := mustS1eFileByID(t, s, child.ID); ok {
		t.Fatal("descendant of expired temporary folder still exists")
	}
}
