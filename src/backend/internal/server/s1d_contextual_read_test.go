package server

import (
	"context"
	"nelvi/internal/store"
	"testing"
)

func mustContextualUserRead(t testing.TB, db interface {
	ContextualUser(context.Context, string, string) (store.PublicUser, bool, error)
}, user, org string) (store.PublicUser, bool) {
	t.Helper()
	v, ok, err := db.ContextualUser(context.Background(), user, org)
	if err != nil {
		t.Fatal(err)
	}
	return v, ok
}
func mustListOrganizationsRead(t testing.TB, db interface {
	ListOrganizations(context.Context) ([]store.Organization, error)
}) []store.Organization {
	t.Helper()
	v, err := db.ListOrganizations(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return v
}
