package jobqueue

import (
	"context"
	"nelvi/internal/store"
	"testing"
)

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
