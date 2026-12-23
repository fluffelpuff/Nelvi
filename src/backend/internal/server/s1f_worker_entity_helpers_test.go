package server

import (
	"context"
	"nelvi/internal/store"
	"testing"
)

func mustS1fWorkerJob(t testing.TB, db interface {
	WorkerJob(context.Context, string) (store.WorkerJob, bool, error)
}, id string) (store.WorkerJob, bool) {
	t.Helper()
	v, ok, e := db.WorkerJob(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
}
func mustS1fListWorkerJobs(t testing.TB, db interface {
	ListWorkerJobs(context.Context, int, string) ([]store.WorkerJob, error)
}, limit int, state string) []store.WorkerJob {
	t.Helper()
	v, e := db.ListWorkerJobs(context.Background(), limit, state)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1fEntityCounts(t testing.TB, db interface {
	EntityCounts(context.Context) (map[string]int, error)
}) map[string]int {
	t.Helper()
	v, e := db.EntityCounts(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1fWorkerCounts(t testing.TB, db interface {
	WorkerCounts(context.Context) (map[string]int, error)
}) map[string]int {
	t.Helper()
	v, e := db.WorkerCounts(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1fGet(t testing.TB, db interface {
	Get(context.Context, string) (store.WorkerJob, bool, error)
}, id string) (store.WorkerJob, bool) {
	t.Helper()
	v, ok, e := db.Get(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
}
