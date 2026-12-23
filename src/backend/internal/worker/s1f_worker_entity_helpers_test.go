package worker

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
