package store

import "context"

import (
	"errors"
	"testing"
)

func TestStorageManagementPersistenceAndTenantBoundary(t *testing.T) {
	dir := t.TempDir()
	s, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org := DefaultOrganizationID
	other, err := s.CreateOrganization(context.Background(), "Other storage", "other-storage-test")
	if err != nil {
		t.Fatal(err)
	}
	owner := mustListUsers(t, s)[0]
	source, err := s.UpsertStorageSource(context.Background(), StorageSource{OrganizationID: org, Name: "Team files", Provider: "smb", Endpoint: "smb.example.invalid", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if source.ID == "" {
		t.Fatal("no stable source ID")
	}
	if _, err = s.UpsertStorageSource(context.Background(), StorageSource{OrganizationID: other.ID, Name: "Team files", Provider: "smb", ID: source.ID, Enabled: true}); !errors.Is(err, ErrStorageManagement) {
		t.Fatalf("cross-tenant update: %v", err)
	}
	if _, err = s.UpsertStorageSource(context.Background(), StorageSource{OrganizationID: org, Name: "plain password", Provider: "webdav", Endpoint: "https://user:secret@host.example.invalid"}); !errors.Is(err, ErrStorageManagement) {
		t.Fatalf("credential-in-URL accepted: %v", err)
	}
	group, err := s.UpsertStorageGroup(context.Background(), StorageGroup{OrganizationID: org, Name: "Project sources", SourceIDs: []string{source.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.UpsertStorageGroup(context.Background(), StorageGroup{OrganizationID: other.ID, Name: "Cross tenant", SourceIDs: []string{source.ID}}); !errors.Is(err, ErrStorageManagement) {
		t.Fatalf("cross-tenant group: %v", err)
	}
	grant, err := s.AssignStorage(context.Background(), StorageAssignment{OrganizationID: org, PrincipalKind: "organization", PrincipalID: org, TargetKind: "group", TargetID: group.ID, Mode: "read"})
	if err != nil {
		t.Fatal(err)
	}
	if len(mustS1eAccessibleStorage(t, s, other.ID, owner.ID, nil)) != 0 {
		t.Fatal("storage grant crossed organizations")
	}
	access := mustS1eAccessibleStorage(t, s, org, owner.ID, nil)
	if len(access) != 1 || access[0].ID != source.ID || !access[0].ReadOnly {
		t.Fatalf("read-only grant not enforced: %#v", access)
	}
	if err = s.DeleteStorageSource(context.Background(), org, source.ID); !errors.Is(err, ErrStorageManagement) {
		t.Fatalf("in-use source removed: %v", err)
	}
	again, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	if len(mustS1eStorageSources(t, again, org)) != 2 || len(mustS1eStorageGroups(t, again, org)) != 1 || len(mustS1eStorageAssignments(t, again, org)) != 1 {
		t.Fatal("management state not durable")
	}
	if err = again.RevokeStorageAssignment(context.Background(), other.ID, grant.ID); !errors.Is(err, ErrStorageManagement) {
		t.Fatalf("cross-tenant revoke: %v", err)
	}
	if err = again.RevokeStorageAssignment(context.Background(), org, grant.ID); err != nil {
		t.Fatal(err)
	}
	if len(mustS1eAccessibleStorage(t, again, org, owner.ID, nil)) != 0 {
		t.Fatal("revoked grant still effective")
	}
	if err = again.DeleteStorageGroup(context.Background(), org, group.ID); err != nil {
		t.Fatal(err)
	}
	if err = again.DeleteStorageSource(context.Background(), org, source.ID); err != nil {
		t.Fatal(err)
	}
	if len(mustS1eStorageSources(t, again, org)) != 1 {
		t.Fatal("builtin source missing")
	}
}

func TestStorageManagementPrimaryUsesCanonicalQuota(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	user := mustListUsers(t, s)[0]
	primary := mustS1eStoragePrimary(t, s, DefaultOrganizationID, user.ID)
	if primary.SourceID != InternalStorageSourceID {
		t.Fatalf("primary=%#v", primary)
	}
	if err = s.SetPrimaryStorage(context.Background(), DefaultOrganizationID, user.ID, "storage-source-nonexistent"); !errors.Is(err, ErrStorageManagement) {
		t.Fatalf("unsupported primary accepted: %v", err)
	}
	if err = s.SetPrimaryStorage(context.Background(), DefaultOrganizationID, user.ID, InternalStorageSourceID); err != nil {
		t.Fatal(err)
	}
	if err = s.SetStorageQuota(context.Background(), "user", user.ID, 16<<20); err != nil {
		t.Fatal(err)
	}
	if got := mustS1eStorageQuota(t, s, "user", user.ID); got != 16<<20 {
		t.Fatalf("quota path diverged: %d", got)
	}
}
