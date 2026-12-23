package server

import (
	"context"
	"nelvi/internal/store"
	"testing"
)

func mustS1fResolveComposeHost(t testing.TB, db interface {
	ResolveComposeHost(context.Context, string) (store.ComposeSite, bool, error)
}, host string) (store.ComposeSite, bool) {
	t.Helper()
	v, ok, e := db.ResolveComposeHost(context.Background(), host)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
}
