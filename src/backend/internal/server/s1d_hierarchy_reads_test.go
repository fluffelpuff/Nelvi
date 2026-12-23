package server

import (
	"context"
	"nelvi/internal/distribution"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/serviceruntime"
	"nelvi/internal/store"
	"testing"
)

func mustOrganizationByIDRead(t testing.TB, db interface {
	OrganizationByID(context.Context, string) (store.Organization, bool, error)
}, id string) (store.Organization, bool) {
	t.Helper()
	v, ok, err := db.OrganizationByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return v, ok
}
func mustEffectiveBrandingRead(t testing.TB, s *Server, u store.PublicUser) map[string]any {
	t.Helper()
	v, e := s.effectiveBranding(context.Background(), u)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustEligibleGuestRead(t testing.TB, s *Server, h, p, slot string) (string, bool) {
	t.Helper()
	v, ok, e := s.eligiblePublishedComposeGuestApp(context.Background(), h, p, slot)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
}
func mustEligibleVisitorRead(t testing.TB, s *Server, h, p, slot string) (string, bool) {
	t.Helper()
	v, ok, e := s.eligiblePublishedComposeVisitorApp(context.Background(), h, p, slot)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
}
func mustOrganizationAssignmentRead(t testing.TB, db interface {
	OrganizationAssignment(context.Context, string) (store.OrganizationAssignment, bool, error)
}, id string) (store.OrganizationAssignment, bool) {
	t.Helper()
	v, ok, e := db.OrganizationAssignment(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
}
func mustCanAccessOrganizationRead(t testing.TB, db interface {
	CanAccessOrganization(context.Context, string, string) (store.OrganizationAssignment, bool, error)
}, id, org string) (store.OrganizationAssignment, bool) {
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
func mustInstalledNativeStreamRead(t testing.TB, s *Server, ctx context.Context, u store.PublicUser, auth, id string) (runtimeprovider.Provider, bool) {
	t.Helper()
	v, ok, e := s.installedNativeStreamProvider(ctx, u, auth, id)
	if e != nil {
		t.Fatal(e)
	}
	return v.Provider, ok
}
func mustFixtureStreamRead(t testing.TB, s *Server, ctx context.Context, u store.PublicUser, id string) (runtimeprovider.Provider, bool) {
	t.Helper()
	v, ok, e := s.nativeFixtureStreamProvider(ctx, u, id)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
}
func mustSystemSurfaceRead(t testing.TB, s *Server, u store.PublicUser, item distribution.SystemUISurface, id string) bool {
	t.Helper()
	v, e := s.systemSurfaceAuthorized(context.Background(), u, item, id)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustRuntimeStatusRead(t testing.TB, s *Server, u store.PublicUser) map[string]any {
	t.Helper()
	v, e := s.runtimeStatusFor(context.Background(), u)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustAllowedComposeRead(t testing.TB, s *Server, u store.PublicUser, h, p, slot string) (string, bool) {
	t.Helper()
	v, ok, e := s.allowedPublishedComposeApp(context.Background(), u, h, p, slot)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
}
func mustRuntimeSessionsRead(t testing.TB, s *Server, u store.PublicUser, sessions []runtimeprovider.Session) []runtimeprovider.Session {
	t.Helper()
	v, e := s.runtimeSessionsInScope(context.Background(), u, sessions)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustServiceInstanceRead(t testing.TB, s *Server, u store.PublicUser, id string) (serviceruntime.Instance, bool) {
	t.Helper()
	v, ok, e := s.serviceInstanceForUser(context.Background(), u, id)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
}
func mustServiceStatusRead(t testing.TB, s *Server, u store.PublicUser) serviceruntime.Status {
	t.Helper()
	v, e := s.serviceStatusForUser(context.Background(), u)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustNativeAdminSummaryRead(t testing.TB, s *Server, u store.PublicUser, sessions []runtimeprovider.Session, providers ...runtimeprovider.Provider) []map[string]any {
	t.Helper()
	v, e := s.nativeAdminSessionSummaries(context.Background(), u, sessions, providers...)
	if e != nil {
		t.Fatal(e)
	}
	return v
}

// Direct dispatcher fixtures need an explicit request context, just like live RPCs.
func s1dTestContext() context.Context { return context.Background() }
