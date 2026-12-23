package compose

import (
	"context"
	"encoding/json"
	"nelvi/internal/composepage"
	"nelvi/internal/store"
	"testing"
)

func mustS1fListComposeDomains(t testing.TB, db interface {
	ListComposeDomains(context.Context, string, string) ([]store.ComposeDomain, error)
}, org, site string) []store.ComposeDomain {
	t.Helper()
	v, e := db.ListComposeDomains(context.Background(), org, site)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1fPublicComposePageByHost(t testing.TB, db interface {
	PublicComposePageByHost(context.Context, string, string) (store.ComposePublicPage, bool, error)
}, host, path string) (store.ComposePublicPage, bool) {
	t.Helper()
	v, ok, e := db.PublicComposePageByHost(context.Background(), host, path)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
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

// sourceCompiler keeps the generated source as the "program", so that tests of
// the public routes can look at the text of a page.
type sourceCompiler struct{}

func (sourceCompiler) Version() (string, error) { return "source", nil }

func (sourceCompiler) Compile(_ context.Context, pages []store.ComposePublishedPage, templates store.ComposeTemplates) ([][]byte, error) {
	programs := make([][]byte, len(pages))
	for i, page := range pages {
		source, err := composepage.Source(page, templates)
		if err != nil {
			return nil, err
		}
		programs[i] = []byte(source)
	}
	return programs, nil
}

// withProgram adds the readable program to the answer of page.json.
func withProgram(body string) string {
	var page store.ComposePublicPage
	if json.Unmarshal([]byte(body), &page) != nil {
		return body
	}
	return body + string(page.Program)
}
