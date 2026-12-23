package store

import (
	"context"
	"testing"
)

func mustOrganizationByIDRead(t testing.TB, db interface {
	OrganizationByID(context.Context, string) (Organization, bool, error)
}, id string) (Organization, bool) {
	t.Helper()
	v, ok, err := db.OrganizationByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return v, ok
}
func mustOrganizationInSubtreeRead(t testing.TB, db interface {
	OrganizationInSubtree(context.Context, string, string) (bool, error)
}, id, ancestor string) bool {
	t.Helper()
	v, err := db.OrganizationInSubtree(context.Background(), id, ancestor)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func mustOrganizationAssignmentRead(t testing.TB, db interface {
	OrganizationAssignment(context.Context, string) (OrganizationAssignment, bool, error)
}, id string) (OrganizationAssignment, bool) {
	t.Helper()
	v, ok, e := db.OrganizationAssignment(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
}
func mustCanAccessOrganizationRead(t testing.TB, db interface {
	CanAccessOrganization(context.Context, string, string) (OrganizationAssignment, bool, error)
}, id, org string) (OrganizationAssignment, bool) {
	t.Helper()
	v, ok, e := db.CanAccessOrganization(context.Background(), id, org)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
}
func mustOrganizationBundleAllowedRead(t testing.TB, db interface {
	OrganizationBundleAllowed(context.Context, string, string) (bool, error)
}, org, bundle string) bool {
	t.Helper()
	v, e := db.OrganizationBundleAllowed(context.Background(), org, bundle)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustOrganizationAppAllowedForUserRead(t testing.TB, db *Store, user PublicUser, bundle string) bool {
	t.Helper()
	v, e := db.OrganizationAppAllowedForUser(context.Background(), user, bundle)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
