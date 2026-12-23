package store

import "context"

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestComposeThemeDraftSnapshotRollbackAndTenantIsolation(t *testing.T) {
	dir := t.TempDir()
	s, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, _ := s.CreateOrganization(context.Background(), "Designer", "designer")
	other, _ := s.CreateOrganization(context.Background(), "Other", "other-design")
	site, err := s.CreateComposeSite(context.Background(), org.ID, "Designer", "designer")
	if err != nil {
		t.Fatal(err)
	}
	if site.Theme != DefaultComposeTheme() {
		t.Fatalf("default theme: %+v", site.Theme)
	}
	_, err = s.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Start", json.RawMessage(`{"version":3,"nodes":[{"type":"text","template":"text.body","text":"Start"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.BindComposeDomain(context.Background(), org.ID, site.ID, "localhost:4300")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/"); ok {
		t.Fatal("unpublished draft exposed")
	}
	original, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision, 0)
	if err != nil {
		t.Fatal(err)
	}
	if original.Theme != DefaultComposeTheme() {
		t.Fatalf("snapshot default %+v", original.Theme)
	}
	fresh := ComposeTheme{Background: "#101820", Surface: "#202f41", Text: "#fefefe", Accent: "#80d2fc", Font: "serif", Spacing: "relaxed"}
	if _, err = s.UpdateComposeSiteTheme(context.Background(), other.ID, site.ID, fresh, site.Revision); !errors.Is(err, ErrComposeNotFound) {
		t.Fatalf("cross org: %v", err)
	}
	for _, candidate := range []ComposeTheme{
		{Background: "url(javascript:evil)", Surface: "#ffffff", Text: "#000000", Accent: "#2459b5", Font: "sans", Spacing: "normal"},
		{Background: "#123456", Surface: "#ffffff", Text: "#000000", Accent: "#2459b5", Font: "url(foo)", Spacing: "normal"},
		{Background: "#123456", Surface: "#ffffff", Text: "#000000", Accent: "#2459b5", Font: "sans", Spacing: "100px"},
	} {
		if _, err = s.UpdateComposeSiteTheme(context.Background(), org.ID, site.ID, candidate, site.Revision); !errors.Is(err, ErrComposeInvalid) {
			t.Fatalf("accepted hostile tokens: %+v, %v", candidate, err)
		}
	}
	updated, err := s.UpdateComposeSiteTheme(context.Background(), org.ID, site.ID, fresh, site.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Revision != site.Revision+1 {
		t.Fatal("theme revision not bumped")
	}
	if _, err = s.UpdateComposeSiteTheme(context.Background(), org.ID, site.ID, fresh, site.Revision); !errors.Is(err, ErrComposeConflict) {
		t.Fatalf("stale save accepted: %v", err)
	}
	before, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if !ok || before.Theme != DefaultComposeTheme() {
		t.Fatalf("draft style leaked: %+v", before)
	}
	if _, err = s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision, original.Revision); !errors.Is(err, ErrComposeConflict) {
		t.Fatalf("old revision publish accepted: %v", err)
	}
	next, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, updated.Revision, original.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if next.Theme != fresh {
		t.Fatalf("published style mismatch: %+v", next.Theme)
	}
	got, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if !ok || got.Theme != fresh {
		t.Fatalf("public style mismatch: %+v", got)
	}
	reopened, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	got, ok = mustS1fPublicComposePageByHost(t, reopened, "localhost:4300", "/")
	if !ok || got.Theme != fresh {
		t.Fatalf("theme not persisted: %+v", got)
	}
	restored, err := reopened.RestoreComposePublication(context.Background(), org.ID, site.ID, original.Revision, next.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Revision != next.Revision+1 {
		t.Fatal("restore revision")
	}
	got, ok = mustS1fPublicComposePageByHost(t, reopened, "localhost:4300", "/")
	if !ok || got.Theme != DefaultComposeTheme() {
		t.Fatalf("restore failed to restore style: %+v", got)
	}
}
