package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nelvi/internal/bundle"
	"nelvi/internal/filestore"
	"nelvi/internal/store"
	"nelvi/internal/workspace"
)

func TestCreateVerifyRestore(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	blobsDir := filepath.Join(root, "blobs")
	bundlesDir := filepath.Join(root, "bundles")
	repo, _, err := store.Open(data, "admin", "very-secure-password")
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	blobs, err := filestore.NewLocalBlobStore(blobsDir)
	if err != nil {
		t.Fatal(err)
	}
	bundles, err := bundle.NewManager(bundlesDir, data)
	if err != nil {
		t.Fatal(err)
	}
	put, err := blobs.Put(bytes.NewBufferString("hello"), 100)
	if err != nil {
		t.Fatal(err)
	}
	_, err = repo.CreateFile(context.Background(), store.FileCreateInput{Kind: store.FileKindFile, Name: "hello.txt", Path: "/organizations/default/users/test/hello.txt", ParentPath: "/organizations/default/users/test", Scope: store.FileScopeUser, OwnerID: "test", MIME: "text/plain", Size: 5, SHA256: put.SHA256, BlobKey: put.BlobKey})
	if err != nil {
		t.Fatal(err)
	}
	workspaces, err := workspace.OpenLocal(data)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now().UTC()
	ws, err := workspaces.Create(ctx, workspace.CreateInput{UserID: "user-a", OrganizationID: "org-a"})
	if err != nil {
		t.Fatal(err)
	}
	leased, err := workspaces.AcquireLease(ctx, workspace.AcquireLeaseInput{SessionID: ws.ID, UserID: "user-a", ClientInstanceID: "client-a", ConnectionID: "conn-a", Now: now, TTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := workspaces.ApplyRecovery(ctx, workspace.ApplyInput{SessionID: ws.ID, ClientInstanceID: "client-a", ConnectionID: "conn-a", LeaseGeneration: leased.Lease.Generation, ExpectedRevision: 0, MutationID: "backup-v1", Providers: []workspace.ProviderMutation{{ProviderID: "app:wiki", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{"draft":"backed-up"}`)}}}); err != nil {
		t.Fatal(err)
	}
	mgr, err := NewWithWorkspace(repo, workspaces, blobs, bundles, "test", "")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "backup.nelvi-backup")
	manifest, err := mgr.Create(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.BlobCount != 1 {
		t.Fatalf("blob count=%d", manifest.BlobCount)
	}
	if manifest.WorkspaceSessionCount != 1 {
		t.Fatalf("workspace session count=%d", manifest.WorkspaceSessionCount)
	}
	if _, err := Verify(context.Background(), path); err != nil {
		t.Fatal(err)
	}
	if err := blobs.Delete(put.BlobKey); err != nil {
		t.Fatal(err)
	}
	if _, err := workspaces.ApplyRecovery(ctx, workspace.ApplyInput{SessionID: ws.ID, ClientInstanceID: "client-a", ConnectionID: "conn-a", LeaseGeneration: leased.Lease.Generation, ExpectedRevision: 1, MutationID: "after-backup", Providers: []workspace.ProviderMutation{{ProviderID: "app:wiki", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{"draft":"newer"}`)}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Restore(context.Background(), path); err != nil {
		t.Fatal(err)
	}
	r, err := blobs.Open(put.BlobKey)
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	restored, err := workspaces.Get(ctx, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Session.Status != workspace.StatusSuspended || restored.Session.Lease != nil || restored.Session.Revision != 1 || len(restored.Providers) != 1 || string(restored.Providers[0].Payload) != `{"draft":"backed-up"}` {
		t.Fatalf("workspace backup was not restored safely: %#v %#v", restored.Session, restored.Providers)
	}
	freshLease, err := workspaces.AcquireLease(ctx, workspace.AcquireLeaseInput{SessionID: ws.ID, UserID: "user-a", ClientInstanceID: "client-b", ConnectionID: "conn-b", Now: time.Now().UTC(), TTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if freshLease.Lease == nil || freshLease.Lease.Generation <= leased.Lease.Generation {
		t.Fatalf("restored workspace did not advance fencing generation: old=%d new=%#v", leased.Lease.Generation, freshLease.Lease)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreLegacyBackupWithoutWorkspaceEntryClearsRC7Workspaces(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	repo, _, err := store.Open(data, "admin", "very-secure-password")
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	blobs, err := filestore.NewLocalBlobStore(filepath.Join(root, "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	bundles, err := bundle.NewManager(filepath.Join(root, "bundles"), data)
	if err != nil {
		t.Fatal(err)
	}
	workspaces, err := workspace.OpenLocal(data)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := workspaces.Create(ctx, workspace.CreateInput{UserID: "user-a"}); err != nil {
		t.Fatal(err)
	}

	// New() represents the pre-RC7 backup writer: no workspace entry is added.
	legacy, err := New(repo, blobs, bundles, "1.0.0-rc.6.56", "")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "legacy.nelvi-backup")
	if _, err := legacy.Create(ctx, path); err != nil {
		t.Fatal(err)
	}

	restore, err := NewWithWorkspace(repo, workspaces, blobs, bundles, "1.0.0-rc.7.17", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restore.Restore(ctx, path); err != nil {
		t.Fatal(err)
	}
	items, err := workspaces.ListRecoverable(ctx, "user-a", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("legacy backup must restore an empty RC7 workspace set, got %#v", items)
	}
}
