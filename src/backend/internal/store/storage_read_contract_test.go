package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"nelvi/internal/statebackend"
)

// Exercise each migrated reader against a live, unavailable, recovered and
// cancelled state authority. A read may never mutate the durable revision.
func TestS1eStorageReadContracts(t *testing.T) {
	ctx := context.Background()
	backend := &coordinatedMemoryBackend{}
	s, _, err := OpenWithBackend(backend, "", "admin", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	admin, ok, err := s.Authenticate(ctx, "admin", "0123456789abcdef")
	if err != nil || !ok {
		t.Fatalf("admin: %v", err)
	}
	org := DefaultOrganizationID
	member, err := s.CreateUser(context.Background(), "reader", "Reader", "user", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	folder, err := s.CreateFolder(context.Background(), FileCreateInput{OrganizationID: org, Name: "fixture", Path: "/fixture", ParentPath: "/", Scope: FileScopeUser, OwnerID: admin.ID})
	if err != nil {
		t.Fatal(err)
	}
	file, err := s.CreateFile(context.Background(), FileCreateInput{OrganizationID: org, Name: "sample.txt", Path: "/fixture/sample.txt", ParentPath: folder.Path, Scope: FileScopeUser, OwnerID: admin.ID, Size: 123, BlobKey: "test-blob"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetFileGrants(context.Background(), folder.ID, []FileGrant{{PrincipalType: "user", PrincipalID: member.ID, Permissions: []string{"read", "write"}}}); err != nil {
		t.Fatal(err)
	}
	grant := FileDelegation{ID: strings.Repeat("a", 64), SurfaceRouteID: strings.Repeat("b", 64), FileID: file.ID, OrganizationID: org, UserID: admin.ID, InstanceID: "test-instance", Mode: "write", ExpiresAt: time.Now().Add(time.Minute)}
	if err = s.GrantFileDelegation(context.Background(), grant); err != nil {
		t.Fatal(err)
	}
	if err = s.SetStorageQuota(context.Background(), "user", admin.ID, 4096); err != nil {
		t.Fatal(err)
	}
	secret, err := s.CreateSecret(context.Background(), "secret-test", "secret://secret-test", "fixture", "", SecretScopeOrganization, "", SecretEnvelope{Algorithm: "test", KeyID: "test", Nonce: "opaque", Ciphertext: "opaque"}, SecretAuditContext{OrganizationID: org})
	if err != nil {
		t.Fatal(err)
	}
	group, err := s.UpsertStorageGroup(context.Background(), StorageGroup{OrganizationID: org, Name: "fixture group"})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		read func(context.Context) (bool, error)
	}{
		{"file ID", func(c context.Context) (bool, error) {
			v, ok, e := s.FileByID(c, file.ID)
			return ok && v.ID == file.ID, e
		}},
		{"file path", func(c context.Context) (bool, error) {
			v, ok, e := s.FileByPath(c, file.Path)
			return ok && v.ID == file.ID, e
		}},
		{"files", func(c context.Context) (bool, error) {
			v, e := s.ListFiles(c, folder.Path)
			return len(v) == 1 && v[0].ID == file.ID, e
		}},
		{"inherited shared writer", func(c context.Context) (bool, error) { return s.ValidFileSharedWriter(c, member.ID, file.ID, org) }},
		{"shares", func(c context.Context) (bool, error) {
			v, e := s.ListFileShares(c, org)
			return len(v) == 1 && v[0].ID == folder.ID, e
		}},
		{"file counts", func(c context.Context) (bool, error) {
			f, d, b, e := s.FileCounts(c)
			return f == 1 && d == 1 && b == 123, e
		}},
		{"organization file counts", func(c context.Context) (bool, error) {
			f, d, b, e := s.FileCountsForOrganization(c, org)
			return f == 1 && d == 1 && b == 123, e
		}},
		{"delegation", func(c context.Context) (bool, error) {
			v, ok, e := s.ValidFileDelegation(c, grant.ID, file.ID, org, grant.InstanceID, "write")
			return ok && v.ID == grant.ID, e
		}},
		{"delegation ID", func(c context.Context) (bool, error) {
			v, f, ok, e := s.FileDelegationByID(c, grant.ID)
			return ok && v.ID == grant.ID && f.ID == file.ID, e
		}},
		{"sources", func(c context.Context) (bool, error) {
			v, e := s.StorageSources(c, org)
			return len(v) == 1 && v[0].ID == InternalStorageSourceID, e
		}},
		{"groups", func(c context.Context) (bool, error) {
			v, e := s.StorageGroups(c, org)
			return len(v) == 1 && v[0].ID == group.ID, e
		}},
		{"assignments", func(c context.Context) (bool, error) { v, e := s.StorageAssignments(c, org); return len(v) == 0, e }},
		{"primary", func(c context.Context) (bool, error) {
			v, e := s.StoragePrimary(c, org, admin.ID)
			return v.SourceID == InternalStorageSourceID, e
		}},
		{"accessible storage", func(c context.Context) (bool, error) {
			v, e := s.AccessibleStorage(c, org, admin.ID, nil)
			return len(v) == 0, e
		}},
		{"selection", func(c context.Context) (bool, error) {
			p, v, e := s.StorageSelectionOptions(c, org)
			return len(p) > 0 && len(v) > 0, e
		}},
		{"resolve selection", func(c context.Context) (bool, error) {
			p, v, e := s.ResolveStorageSelection(c, org, admin.ID, group.ID)
			return p == "user" && v == "group", e
		}},
		{"quota", func(c context.Context) (bool, error) {
			v, e := s.StorageQuota(c, "user", admin.ID)
			return v == 4096, e
		}},
		{"usage", func(c context.Context) (bool, error) { v, e := s.StorageUsage(c, "user", admin.ID); return v == 123, e }},
		{"quotas", func(c context.Context) (bool, error) {
			v, e := s.StorageQuotas(c)
			return len(v) == 1 && v[0].LimitBytes == 4096, e
		}},
		{"secret count", func(c context.Context) (bool, error) { v, e := s.SecretCount(c); return v == 1, e }},
		{"secrets", func(c context.Context) (bool, error) {
			v, e := s.ListSecrets(c)
			return len(v) == 1 && v[0].ID == secret.ID, e
		}},
		{"scoped secrets", func(c context.Context) (bool, error) {
			v, e := s.ListSecretsForOrganization(c, org)
			return len(v) == 1 && v[0].ID == secret.ID, e
		}},
		{"secret ID", func(c context.Context) (bool, error) {
			v, ok, e := s.SecretByID(c, secret.ID)
			return ok && v.ID == secret.ID, e
		}},
		{"scoped secret ID", func(c context.Context) (bool, error) {
			v, ok, e := s.SecretByIDForOrganization(c, org, secret.ID)
			return ok && v.ID == secret.ID, e
		}},
		{"secret reference", func(c context.Context) (bool, error) {
			v, ok, e := s.SecretByReference(c, secret.Reference)
			return ok && v.ID == secret.ID, e
		}},
		{"secret audit", func(c context.Context) (bool, error) {
			v, e := s.ListSecretAudit(c, 10)
			return len(v) == 1 && v[0].SecretID == secret.ID, e
		}},
		{"scoped audit", func(c context.Context) (bool, error) {
			v, e := s.ListSecretAuditForOrganization(c, org, 10)
			return len(v) == 1 && v[0].SecretID == secret.ID, e
		}},
		{"scoped audit count", func(c context.Context) (bool, error) {
			v, e := s.SecretAuditCountForOrganization(c, org)
			return v == 1, e
		}},
		{"audit count", func(c context.Context) (bool, error) { v, e := s.SecretAuditCount(c); return v == 1, e }},
	}
	rev := backend.rev
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if valid, e := tc.read(ctx); e != nil || !valid {
				t.Fatalf("initial: valid=%v err=%v", valid, e)
			}
			backend.failRead = true
			_, e := tc.read(ctx)
			backend.failRead = false
			if !errors.Is(e, statebackend.ErrUnavailable) {
				t.Fatalf("authority failure: %v", e)
			}
			if valid, e := tc.read(ctx); e != nil || !valid {
				t.Fatalf("recovery: valid=%v err=%v", valid, e)
			}
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			if _, e := tc.read(cancelled); !errors.Is(e, context.Canceled) {
				t.Fatalf("cancellation: %v", e)
			}
			if backend.rev != rev {
				t.Fatal("read modified durable revision")
			}
		})
	}
}
