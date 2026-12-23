package store

import (
	"context"
	"testing"
)

func mustS1eAccessibleStorage(t testing.TB, db *Store, org, user string, groups []string) []StorageSource {
	t.Helper()
	v, e := db.AccessibleStorage(context.Background(), org, user, groups)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1eStorageSources(t testing.TB, db *Store, org string) []StorageSource {
	t.Helper()
	v, e := db.StorageSources(context.Background(), org)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1eStorageGroups(t testing.TB, db *Store, org string) []StorageGroup {
	t.Helper()
	v, e := db.StorageGroups(context.Background(), org)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1eStorageAssignments(t testing.TB, db *Store, org string) []StorageAssignment {
	t.Helper()
	v, e := db.StorageAssignments(context.Background(), org)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1eStoragePrimary(t testing.TB, db *Store, org, user string) PrimaryStorage {
	t.Helper()
	v, e := db.StoragePrimary(context.Background(), org, user)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1eStorageQuota(t testing.TB, db *Store, kind, id string) int64 {
	t.Helper()
	v, e := db.StorageQuota(context.Background(), kind, id)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1eStorageUsage(t testing.TB, db *Store, kind, id string) int64 {
	t.Helper()
	v, e := db.StorageUsage(context.Background(), kind, id)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1eFileByID(t testing.TB, db *Store, id string) (FileRecord, bool) {
	t.Helper()
	v, ok, e := db.FileByID(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
}
