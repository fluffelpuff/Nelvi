package store

import "context"

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func quotaTestInput(org, owner, name string, size int64) FileCreateInput {
	return FileCreateInput{OrganizationID: org, OwnerID: owner, Scope: FileScopeUser, Path: "/" + name, ParentPath: "/", Name: name, Size: size, SHA256: "digest", BlobKey: "blob-" + name}
}
func TestRC12116ParallelReservationsAndDurableUsage(t *testing.T) {
	dir := t.TempDir()
	s, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	owner := mustListUsers(t, s)[0].ID
	if err := s.SetStorageQuota(context.Background(), "user", owner, 15); err != nil {
		t.Fatal(err)
	}
	const n = 30
	var wg sync.WaitGroup
	var mu sync.Mutex
	accepted := []string{}
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			input := quotaTestInput(DefaultOrganizationID, owner, fmt.Sprintf("p-%d", i), 3)
			id, err := s.ReserveFileUpload(context.Background(), input, false, "", 5, time.Now().Add(time.Minute), 100, 100)
			if err == nil {
				mu.Lock()
				accepted = append(accepted, id)
				mu.Unlock()
			} else if !errors.Is(err, ErrStorageQuota) {
				t.Errorf("reserve: %v", err)
			}
		}(i)
	}
	wg.Wait()
	if len(accepted) != 5 {
		t.Fatalf("got %d reservations, want 5", len(accepted))
	}
	if got := mustS1eStorageUsage(t, s, "user", owner); got != 0 {
		t.Fatalf("pending uploads counted committed: %d", got)
	}
	s2, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	if len(s2.data.FileReservations) != 5 {
		t.Fatalf("reservations not durable: %d", len(s2.data.FileReservations))
	}
	for _, id := range accepted {
		s.ReleaseFileReservation(context.Background(), id)
	}
	input := quotaTestInput(DefaultOrganizationID, owner, "done", 12)
	id, err := s.ReserveFileUpload(context.Background(), input, false, "", 5, time.Now().Add(time.Minute), 100, 100)
	if err != nil {
		t.Fatal(err)
	}
	f, _, err := s.CommitReservedFile(context.Background(), id, input, 5, 100, 100)
	if err != nil || f.Size != 12 {
		t.Fatalf("commit: %+v %v", f, err)
	}
	if _, err = s.ReserveFileUpload(context.Background(), quotaTestInput(DefaultOrganizationID, owner, "too-big", 4), false, "", 5, time.Now().Add(time.Minute), 100, 100); !errors.Is(err, ErrStorageQuota) {
		t.Fatalf("user quota bypass: %v", err)
	}
	if got := mustS1eStorageUsage(t, s, "user", owner); got != 12 {
		t.Fatalf("usage = %d", got)
	}
	// Overwrite retains a historical version, so the old 12 bytes stay charged.
	if _, err = s.ReserveFileUpload(context.Background(), quotaTestInput(DefaultOrganizationID, owner, "done", 4), true, f.ID, 5, time.Now().Add(time.Minute), 100, 100); !errors.Is(err, ErrStorageQuota) {
		t.Fatalf("retained version not accounted: %v", err)
	}
}
func TestRC12116HierarchyAndSharedFileBilling(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	owner := mustListUsers(t, s)[0].ID
	parent, err := s.CreateOrganizationUnder(context.Background(), "Dept", "dept-quota", DefaultOrganizationID)
	if err != nil {
		t.Fatal(err)
	}
	child, err := s.CreateOrganizationUnder(context.Background(), "Team", "team-quota", parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	sibling, err := s.CreateOrganizationUnder(context.Background(), "Other", "other-quota", DefaultOrganizationID)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetStorageQuota(context.Background(), "organization", parent.ID, 10); err != nil {
		t.Fatal(err)
	}
	if err = s.SetStorageQuota(context.Background(), "organization", child.ID, 20); !errors.Is(err, ErrStorageQuota) {
		t.Fatalf("child limit larger than parent allowed: %v", err)
	}
	if err = s.SetStorageQuota(context.Background(), "organization", child.ID, 9); err != nil {
		t.Fatal(err)
	}
	in := quotaTestInput(child.ID, owner, "share.txt", 8)
	in.Scope = FileScopeShared
	id, err := s.ReserveFileUpload(context.Background(), in, false, "", 5, time.Now().Add(time.Minute), 100, 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.CommitReservedFile(context.Background(), id, in, 5, 100, 100); err != nil {
		t.Fatal(err)
	}
	if got := mustS1eStorageUsage(t, s, "organization", parent.ID); got != 8 {
		t.Fatalf("parent usage %d", got)
	}
	if got := mustS1eStorageUsage(t, s, "organization", child.ID); got != 8 {
		t.Fatalf("child usage %d", got)
	}
	if got := mustS1eStorageUsage(t, s, "organization", sibling.ID); got != 0 {
		t.Fatalf("sibling data leaked: %d", got)
	}
	if got := mustS1eStorageUsage(t, s, "user", owner); got != 8 {
		t.Fatalf("shared counted other than once: %d", got)
	}
	if _, err = s.ReserveFileUpload(context.Background(), quotaTestInput(child.ID, owner, "new", 3), false, "", 5, time.Now().Add(time.Minute), 100, 100); !errors.Is(err, ErrStorageQuota) {
		t.Fatalf("hierarchical quota bypass: %v", err)
	}
}
func TestRC12116ReservationCannotBeReusedOrAltered(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	owner := mustListUsers(t, s)[0].ID
	in := quotaTestInput(DefaultOrganizationID, owner, "one", 5)
	id, err := s.ReserveFileUpload(context.Background(), in, false, "", 5, time.Now().Add(time.Minute), 100, 100)
	if err != nil {
		t.Fatal(err)
	}
	tampered := in
	tampered.Size = 7
	if _, _, err = s.CommitReservedFile(context.Background(), id, tampered, 5, 100, 100); !errors.Is(err, ErrFileReservation) {
		t.Fatalf("size alteration: %v", err)
	}
	if _, _, err = s.CommitReservedFile(context.Background(), id, in, 5, 100, 100); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.CommitReservedFile(context.Background(), id, in, 5, 100, 100); !errors.Is(err, ErrFileReservation) {
		t.Fatalf("reused reservation: %v", err)
	}
}

func TestUploadDeltaMatchesVersionCommit(t *testing.T) {
	for _, limit := range []int{0, 1, 2, 5} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
			if err != nil {
				t.Fatal(err)
			}
			input := quotaTestInput(DefaultOrganizationID, mustListUsers(t, s)[0].ID, "versioned", 100)
			input.Kind = FileKindFile
			file, _, err := s.UpsertFileContent(context.Background(), input, false, 0)
			if err != nil {
				t.Fatal(err)
			}
			input.Size = 200
			input.BlobKey = "second"
			file, _, err = s.UpsertFileContent(context.Background(), input, true, 0)
			if err != nil {
				t.Fatal(err)
			}
			before := fileLogicalBytes(file)
			input.Size = 50
			input.BlobKey = "third"
			delta := uploadDelta(file, true, input.Size, limit)
			updated, _, err := s.UpsertFileContent(context.Background(), input, true, limit)
			if err != nil {
				t.Fatal(err)
			}
			if got := fileLogicalBytes(updated) - before; got != delta {
				t.Fatalf("delta %d != committed %d", delta, got)
			}
		})
	}
}

func TestGCProtectsActiveReservation(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	input := quotaTestInput(DefaultOrganizationID, mustListUsers(t, s)[0].ID, "upload", 100)
	id, err := s.ReserveFileUpload(context.Background(), input, false, "", 5, time.Now().Add(time.Minute), 1000, 1000)
	if err != nil {
		t.Fatal(err)
	}
	called := false
	remove := func() (bool, error) { called = true; return true, nil }
	if deleted, err := s.DeleteUnreferencedFileBlob(context.Background(), input.BlobKey, remove); err != nil || deleted || called {
		t.Fatal("active reservation did not fence deletion")
	}
	s.ReleaseFileReservation(context.Background(), id)
	if deleted, err := s.DeleteUnreferencedFileBlob(context.Background(), input.BlobKey, remove); err != nil || !deleted || !called {
		t.Fatal("unreferenced blob not eligible after release")
	}
}
