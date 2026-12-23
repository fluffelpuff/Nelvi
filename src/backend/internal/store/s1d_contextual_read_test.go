package store

import (
	"context"
	"testing"
)

func mustContextualUserRead(t testing.TB, db interface {
	ContextualUser(context.Context, string, string) (PublicUser, bool, error)
}, user, org string) (PublicUser, bool) {
	t.Helper()
	v, ok, err := db.ContextualUser(context.Background(), user, org)
	if err != nil {
		t.Fatal(err)
	}
	return v, ok
}
func mustListUserOrganizationsRead(t testing.TB, db interface {
	ListUserOrganizations(context.Context, string) ([]Organization, error)
}, user string) []Organization {
	t.Helper()
	v, err := db.ListUserOrganizations(context.Background(), user)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func mustListOrganizationsRead(t testing.TB, db interface {
	ListOrganizations(context.Context) ([]Organization, error)
}) []Organization {
	t.Helper()
	v, err := db.ListOrganizations(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func mustOrganizationDescendantCountRead(t testing.TB, db interface {
	OrganizationDescendantCount(context.Context, string) (int, error)
}, id string) int {
	t.Helper()
	v, err := db.OrganizationDescendantCount(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
