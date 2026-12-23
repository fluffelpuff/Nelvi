package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

type fakePageCompiler struct {
	version string
	err     error
	during  func()
	calls   int
}

func (f *fakePageCompiler) Version() (string, error) { return f.version, nil }

func (f *fakePageCompiler) Compile(_ context.Context, pages []ComposePublishedPage, _ ComposeTemplates) ([][]byte, error) {
	f.calls++
	if f.during != nil {
		f.during()
	}
	if f.err != nil {
		return nil, f.err
	}
	programs := make([][]byte, len(pages))
	for i, page := range pages {
		programs[i] = []byte(f.version + " " + page.Path)
	}
	return programs, nil
}

func TestComposeProgramsFollowThePublication(t *testing.T) {
	ctx := context.Background()
	s, _, err := Open(t.TempDir(), "admin", "test-password-long-enough")
	if err != nil {
		t.Fatal(err)
	}
	org := DefaultOrganizationID
	site, err := s.CreateComposeSite(ctx, org, "Site", "site")
	if err != nil {
		t.Fatal(err)
	}
	document := func(text string) json.RawMessage {
		return json.RawMessage(`{"version":3,"nodes":[{"type":"text","template":"text.body","text":"` + text + `"}]}`)
	}
	page, err := s.CreateComposePage(ctx, org, site.ID, "/", "Start", document("One"))
	if err != nil {
		t.Fatal(err)
	}
	active := func() (ComposePublication, bool) {
		for _, pub := range s.data.ComposePublications {
			if pub.Active {
				return pub, true
			}
		}
		return ComposePublication{}, false
	}
	compiler := &fakePageCompiler{version: "one"}
	s.SetComposePageCompiler(compiler)
	first, err := s.BuildComposePublication(ctx, org, site.ID, site.Revision, 0)
	if err != nil || string(first.Pages[0].Program) != "one /" || first.Compiler != "one" {
		t.Fatalf("publish: %v %+v", err, first)
	}

	// A page that cannot be compiled leaves the published version in place.
	compiler.err = errors.New("limit")
	if _, err := s.BuildComposePublication(ctx, org, site.ID, site.Revision, first.Revision); err == nil {
		t.Fatal("published without a program")
	}
	if pub, ok := active(); !ok || pub.Revision != first.Revision || string(pub.Pages[0].Program) != "one /" {
		t.Fatalf("published version lost: %+v", pub)
	}
	compiler.err = nil

	// Content saved while compiling must not be published with an old program.
	compiler.during = func() {
		if _, err := s.UpdateComposePage(ctx, org, site.ID, page.ID, "Start", document("Two"), page.Revision); err != nil {
			t.Error(err)
		}
	}
	if _, err := s.BuildComposePublication(ctx, org, site.ID, site.Revision, first.Revision); !errors.Is(err, ErrComposeConflict) {
		t.Fatalf("expected a conflict: %v", err)
	}
	compiler.during = nil

	second, err := s.BuildComposePublication(ctx, org, site.ID, site.Revision, first.Revision)
	if err != nil {
		t.Fatal(err)
	}
	for _, pub := range s.data.ComposePublications {
		if !pub.Active && (pub.Compiler != "" || pub.Pages[0].Program != nil) {
			t.Fatal("an old publication keeps its program")
		}
	}

	// Another compiler version compiles active publications once more.
	compiler.version, compiler.err = "two", errors.New("broken")
	if err := s.RefreshComposePrograms(ctx); err == nil {
		t.Fatal("failure not reported")
	}
	if pub, _ := active(); string(pub.Pages[0].Program) != "one /" {
		t.Fatal("a failed refresh removed the program")
	}
	compiler.err = nil
	if err := s.RefreshComposePrograms(ctx); err != nil {
		t.Fatal(err)
	}
	if pub, _ := active(); pub.Revision != second.Revision || pub.Compiler != "two" || string(pub.Pages[0].Program) != "two /" {
		t.Fatalf("not compiled again: %+v", pub)
	}
	calls := compiler.calls
	if err := s.RefreshComposePrograms(ctx); err != nil || compiler.calls != calls {
		t.Fatalf("compiled without need: %v", err)
	}

	if _, err := s.RestoreComposePublication(ctx, org, site.ID, first.Revision, second.Revision); err != nil {
		t.Fatal(err)
	}
	if pub, _ := active(); pub.Pages[0].Document.Nodes[0].Text != "One" || string(pub.Pages[0].Program) != "two /" {
		t.Fatalf("restored without a program: %+v", pub)
	}
}
