package store

import (
	"context"
	"testing"
)

func mustS1fWorkerJob(t testing.TB, db interface {
	WorkerJob(context.Context, string) (WorkerJob, bool, error)
}, id string) (WorkerJob, bool) {
	t.Helper()
	v, ok, e := db.WorkerJob(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
}
func mustS1fEntity(t testing.TB, db interface {
	Entity(context.Context, string, string) (EntityRecord, bool, error)
}, typ, id string) (EntityRecord, bool) {
	t.Helper()
	v, ok, e := db.Entity(context.Background(), typ, id)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
}
func mustS1fListEntities(t testing.TB, db interface {
	ListEntities(context.Context, string) ([]EntityRecord, error)
}, typ string) []EntityRecord {
	t.Helper()
	v, e := db.ListEntities(context.Background(), typ)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
