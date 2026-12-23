package store

import "context"

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestComposeTypedLayoutsAndDesignTokenPublicSnapshots(t *testing.T) {
	dir := t.TempDir()
	s, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, _ := s.CreateOrganization(context.Background(), "Layout Org", "layout-org")
	other, _ := s.CreateOrganization(context.Background(), "Other Layout Org", "other-layout-org")
	site, err := s.CreateComposeSite(context.Background(), org.ID, "Layout Site", "layout-site")
	if err != nil {
		t.Fatal(err)
	}
	base := `{"version":3,"nodes":[{"type":"layout","template":"layout.grid","columns":2,"gap":"normal","children":[{"type":"section","children":[{"type":"heading","level":2,"text":"A"}]},{"type":"section","children":[{"type":"text","text":"B"}]}]}]}`
	if _, err = parseComposeDocument(json.RawMessage(base)); err != nil {
		t.Fatalf("layout rejected: %v", err)
	}
	for _, poison := range []string{
		strings.Replace(base, `"columns":2`, `"columns":40`, 1),
		strings.Replace(base, `"columns":2`, `"columns":3`, 1),
		strings.Replace(base, `"gap":"normal"`, `"gap":"calc(100vw)"`, 1),
		strings.Replace(base, `"template":"layout.grid"`, `"template":"layout.custom"`, 1),
		strings.Replace(base, `"gap":"normal"`, `"css":"display:none"`, 1),
		strings.Replace(base, `"columns":2`, `"columns":2,"onClick":"alert(1)"`, 1),
		strings.Replace(base, `"template":"layout.grid"`, `"template":"layout.stack"`, 1),
	} {
		if _, err := parseComposeDocument(json.RawMessage(poison)); !errors.Is(err, ErrComposeInvalid) {
			t.Fatalf("accepted untyped layout: %s %v", poison, err)
		}
	}
	if _, err = s.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Home", json.RawMessage(base)); err != nil {
		t.Fatal(err)
	}
	if _, err = s.BindComposeDomain(context.Background(), org.ID, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	first, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision)
	if err != nil {
		t.Fatal(err)
	}
	before, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if !ok || before.Theme.Tokens.ContentWidth != "" || before.Document.Nodes[0].Columns != 2 {
		t.Fatalf("baseline publication %+v", before)
	}
	tokens := ComposeDesignTokens{ContentWidth: "wide", TextScale: "large", CornerStyle: "rounded", SectionGap: "relaxed", GridCollapse: "mobile"}
	theme := DefaultComposeTheme()
	theme.Tokens = tokens
	if _, err = s.UpdateComposeSiteTheme(context.Background(), other.ID, site.ID, theme, site.Revision); !errors.Is(err, ErrComposeNotFound) {
		t.Fatalf("cross tenant %v", err)
	}
	cases := []ComposeDesignTokens{
		{ContentWidth: "999px"}, {TextScale: "expression(1)"}, {CornerStyle: "url(bad)"}, {SectionGap: "var(--attacker)"}, {GridCollapse: "9999"},
	}
	for _, tok := range cases {
		attempt := DefaultComposeTheme()
		attempt.Tokens = tok
		if _, err = s.UpdateComposeSiteTheme(context.Background(), org.ID, site.ID, attempt, site.Revision); !errors.Is(err, ErrComposeInvalid) {
			t.Fatalf("invalid token persisted: %+v %v", tok, err)
		}
	}
	updated, err := s.UpdateComposeSiteTheme(context.Background(), org.ID, site.ID, theme, site.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.UpdateComposeSiteTheme(context.Background(), org.ID, site.ID, theme, site.Revision); !errors.Is(err, ErrComposeConflict) {
		t.Fatal("stale theme write accepted")
	}
	if old, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/"); !ok || old.Theme.Tokens.ContentWidth != "" {
		t.Fatal("draft leaked into publication")
	}
	next, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, updated.Revision)
	if err != nil {
		t.Fatal(err)
	}
	current, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if !ok || current.Theme.Tokens != tokens || current.Document.Nodes[0].Columns != 2 {
		t.Fatalf("published layout/theme mismatch %+v", current)
	}
	current.Document.Nodes[0].Children[0].Children[0].Text = "modified"
	stable, _ := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if stable.Document.Nodes[0].Children[0].Children[0].Text != "A" {
		t.Fatal("public tree alias")
	}
	reopened, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	again, _ := mustS1fPublicComposePageByHost(t, reopened, "localhost:4300", "/")
	if again.Theme.Tokens != tokens {
		t.Fatalf("tokens not persisted: %+v", again.Theme.Tokens)
	}
	if _, err = reopened.RestoreComposePublication(context.Background(), org.ID, site.ID, first.Revision, next.Revision); err != nil {
		t.Fatal(err)
	}
	old, _ := mustS1fPublicComposePageByHost(t, reopened, "localhost:4300", "/")
	if old.Theme.Tokens.ContentWidth != "" {
		t.Fatalf("rollback failed %+v", old.Theme)
	}
}
