package server

import (
	"context"
	"nelvi/internal/store"
	"testing"
)

func mustS1eFileByID(t testing.TB, db interface {
	FileByID(context.Context, string) (store.FileRecord, bool, error)
}, id string) (store.FileRecord, bool) {
	t.Helper()
	v, ok, e := db.FileByID(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
}
func mustS1eFileByPath(t testing.TB, db interface {
	FileByPath(context.Context, string) (store.FileRecord, bool, error)
}, path string) (store.FileRecord, bool) {
	t.Helper()
	v, ok, e := db.FileByPath(context.Background(), path)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
}
func mustS1eValidFileDelegation(t testing.TB, db interface {
	ValidFileDelegation(context.Context, string, string, string, string, string) (store.FileDelegation, bool, error)
}, id, file, org, instance, mode string) (store.FileDelegation, bool) {
	t.Helper()
	v, ok, e := db.ValidFileDelegation(context.Background(), id, file, org, instance, mode)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
}
func mustS1eStorageQuotas(t testing.TB, db interface {
	StorageQuotas(context.Context) ([]store.StorageQuota, error)
}) []store.StorageQuota {
	t.Helper()
	v, e := db.StorageQuotas(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1eListSecretAudit(t testing.TB, db interface {
	ListSecretAudit(context.Context, int) ([]store.SecretAuditEntry, error)
}, limit int) []store.SecretAuditEntry {
	t.Helper()
	v, e := db.ListSecretAudit(context.Background(), limit)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
