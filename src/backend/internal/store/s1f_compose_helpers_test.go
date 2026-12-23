package store

import (
	"context"
	"testing"
)

func mustS1fListComposeSites(t testing.TB, db interface {
	ListComposeSites(context.Context, string) ([]ComposeSite, error)
}, org string) []ComposeSite {
	t.Helper()
	v, e := db.ListComposeSites(context.Background(), org)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1fListComposePages(t testing.TB, db interface {
	ListComposePages(context.Context, string, string) ([]ComposePage, error)
}, org, site string) []ComposePage {
	t.Helper()
	v, e := db.ListComposePages(context.Background(), org, site)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1fListComposePageRevisions(t testing.TB, db interface {
	ListComposePageRevisions(context.Context, string, string, string) ([]ComposePageRevision, error)
}, org, site, page string) []ComposePageRevision {
	t.Helper()
	v, e := db.ListComposePageRevisions(context.Background(), org, site, page)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1fListComposeDomains(t testing.TB, db interface {
	ListComposeDomains(context.Context, string, string) ([]ComposeDomain, error)
}, org, site string) []ComposeDomain {
	t.Helper()
	v, e := db.ListComposeDomains(context.Background(), org, site)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1fComposeSiteByID(t testing.TB, db interface {
	ComposeSiteByID(context.Context, string) (ComposeSite, bool, error)
}, id string) (ComposeSite, bool) {
	t.Helper()
	v, ok, e := db.ComposeSiteByID(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
}
func mustS1fComposePageByID(t testing.TB, db interface {
	ComposePageByID(context.Context, string, string, string) (ComposePage, bool, error)
}, org, site, page string) (ComposePage, bool) {
	t.Helper()
	v, ok, e := db.ComposePageByID(context.Background(), org, site, page)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
}
func mustS1fResolveComposeHost(t testing.TB, db interface {
	ResolveComposeHost(context.Context, string) (ComposeSite, bool, error)
}, host string) (ComposeSite, bool) {
	t.Helper()
	v, ok, e := db.ResolveComposeHost(context.Background(), host)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
}
func mustS1fPublicComposePageByHost(t testing.TB, db interface {
	PublicComposePageByHost(context.Context, string, string) (ComposePublicPage, bool, error)
}, host, path string) (ComposePublicPage, bool) {
	t.Helper()
	v, ok, e := db.PublicComposePageByHost(context.Background(), host, path)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
}
func mustS1fResolvePublishedComposeApp(t testing.TB, db interface {
	ResolvePublishedComposeApp(context.Context, string, string, string) (string, string, bool, error)
}, host, path, slot string) (string, string, bool) {
	t.Helper()
	a, b, c, e := db.ResolvePublishedComposeApp(context.Background(), host, path, slot)
	if e != nil {
		t.Fatal(e)
	}
	return a, b, c
}
func mustS1fResolvePublishedComposeAppPolicy(t testing.TB, db interface {
	ResolvePublishedComposeAppPolicy(context.Context, string, string, string) (string, string, bool, bool, error)
}, host, path, slot string) (string, string, bool, bool) {
	t.Helper()
	a, b, c, d, e := db.ResolvePublishedComposeAppPolicy(context.Background(), host, path, slot)
	if e != nil {
		t.Fatal(e)
	}
	return a, b, c, d
}
func mustS1fResolvePublishedComposeAppAdmission(t testing.TB, db interface {
	ResolvePublishedComposeAppAdmission(context.Context, string, string, string) (string, string, bool, bool, bool, error)
}, host, path, slot string) (string, string, bool, bool, bool) {
	t.Helper()
	a, b, c, d, f, e := db.ResolvePublishedComposeAppAdmission(context.Background(), host, path, slot)
	if e != nil {
		t.Fatal(e)
	}
	return a, b, c, d, f
}

// activeComposeTemplates returns the templates the active publication is
// compiled with. Visitors receive only the compiled page.
func activeComposeTemplates(t *testing.T, s *Store) ComposeTemplates {
	t.Helper()
	for _, pub := range s.data.ComposePublications {
		if pub.Active {
			return resolvedComposeTemplates(pub.Templates)
		}
	}
	t.Fatal("no active publication")
	return ComposeTemplates{}
}
