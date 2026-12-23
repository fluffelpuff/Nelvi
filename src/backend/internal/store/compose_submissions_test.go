package store

import "context"

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestComposeSubmissionPublishedScopedPersistedAndRevoked(t *testing.T) {
	dir := t.TempDir()
	s, _, e := Open(dir, "admin", "AdminPass123!")
	if e != nil {
		t.Fatal(e)
	}
	org, e := s.CreateOrganization(context.Background(), "Submissions", "subs")
	if e != nil {
		t.Fatal(e)
	}
	other, e := s.CreateOrganization(context.Background(), "Other", "other-subs")
	if e != nil {
		t.Fatal(e)
	}
	site, e := s.CreateComposeSite(context.Background(), org.ID, "Contacts", "contacts")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.BindComposeDomain(context.Background(), org.ID, site.ID, "localhost:4300"); e != nil {
		t.Fatal(e)
	}
	f := &ComposeSubmissionForm{Kind: "contact", Title: "Contact", Fields: []ComposeEntityFormField{{Key: "email", Label: "Email", Kind: "email", Required: true}, {Key: "body", Label: "Message", Kind: "textarea", Required: true}}}
	raw, _ := json.Marshal(ComposeDocument{Version: 3, Nodes: []ComposeNode{{Type: "section", Template: "section.default", Children: []ComposeNode{{Type: "submission-form", Template: "submission-form.core", SubmissionForm: f}}}}})
	page, e := s.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Home", raw)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.SubmitPublishedComposeForm(context.Background(), "localhost:4300", "/", "0/children/0", map[string]string{"email": "hello@example.org", "body": "Before publish"}); !errors.Is(e, ErrComposeNotFound) {
		t.Fatalf("draft accepted: %v", e)
	}
	pub, e := s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision)
	if e != nil {
		t.Fatal(e)
	}
	public, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if !ok || public.Document.Nodes[0].Children[0].SubmissionForm == nil {
		t.Fatal("form missing in public snapshot")
	}
	for _, tc := range []struct {
		slot string
		v    map[string]string
	}{{"0", map[string]string{"email": "hello@example.org", "body": "wrong slot"}}, {"0/children/0", map[string]string{"email": "not-an-email", "body": "hi"}}, {"0/children/0", map[string]string{"email": "hello@example.org", "body": "hi", "owner": "victim"}}, {"0/children/0", map[string]string{"email": "hello@example.org"}}} {
		if e = s.SubmitPublishedComposeForm(context.Background(), "localhost:4300", "/", tc.slot, tc.v); e == nil {
			t.Fatalf("invalid input accepted: %+v", tc)
		}
	}
	good := map[string]string{"email": "hello@example.org", "body": "I need help"}
	if e = s.SubmitPublishedComposeForm(context.Background(), "localhost:4300", "/", "0/children/0", good); e != nil {
		t.Fatal(e)
	}
	mine, e := s.ListComposeSubmissions(context.Background(), org.ID, site.ID, 50)
	if e != nil || len(mine) != 1 || mine[0].Values["body"] != "I need help" {
		t.Fatalf("missing submission: %+v %v", mine, e)
	}
	mine[0].Values["body"] = "tampered"
	again, _ := s.ListComposeSubmissions(context.Background(), org.ID, site.ID, 50)
	if again[0].Values["body"] != "I need help" {
		t.Fatal("values alias private state")
	}
	if _, e = s.ListComposeSubmissions(context.Background(), other.ID, site.ID, 50); !errors.Is(e, ErrComposeNotFound) {
		t.Fatalf("cross org inbox: %v", e)
	}
	reopened, _, e := Open(dir, "admin", "AdminPass123!")
	if e != nil {
		t.Fatal(e)
	}
	persisted, _ := reopened.ListComposeSubmissions(context.Background(), org.ID, site.ID, 50)
	if len(persisted) != 1 || persisted[0].Values["email"] != "hello@example.org" {
		t.Fatalf("persistence: %+v", persisted)
	}
	// A deletion must check both organization and website, and must persist.
	if err := s.DeleteComposeSubmission(context.Background(), other.ID, site.ID, persisted[0].ID); !errors.Is(err, ErrComposeNotFound) {
		t.Fatalf("cross-organization delete permitted: %v", err)
	}
	secondSite, err := s.CreateComposeSite(context.Background(), org.ID, "Second Contacts", "second-contacts")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteComposeSubmission(context.Background(), org.ID, secondSite.ID, persisted[0].ID); !errors.Is(err, ErrComposeNotFound) {
		t.Fatalf("cross-site delete permitted: %v", err)
	}
	if err := s.DeleteComposeSubmission(context.Background(), org.ID, site.ID, persisted[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteComposeSubmission(context.Background(), org.ID, site.ID, persisted[0].ID); !errors.Is(err, ErrComposeNotFound) {
		t.Fatalf("repeat delete accepted: %v", err)
	}
	afterDelete, err := s.ListComposeSubmissions(context.Background(), org.ID, site.ID, 50)
	if err != nil || len(afterDelete) != 0 {
		t.Fatalf("deleted item still present: %+v, %v", afterDelete, err)
	}
	reopenedAgain, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	afterRestart, err := reopenedAgain.ListComposeSubmissions(context.Background(), org.ID, site.ID, 50)
	if err != nil || len(afterRestart) != 0 {
		t.Fatalf("deleted item restored by restart: %+v, %v", afterRestart, err)
	}
	// Changes in draft must not affect the published form.
	draft, _ := json.Marshal(ComposeDocument{Version: 3, Nodes: []ComposeNode{{Type: "text", Text: "Draft"}}})
	if _, e = s.UpdateComposePage(context.Background(), org.ID, site.ID, page.ID, "Home", draft, page.Revision); e != nil {
		t.Fatal(e)
	}
	if e = s.SubmitPublishedComposeForm(context.Background(), "localhost:4300", "/", "0/children/0", good); e != nil {
		t.Fatalf("draft changed live form: %v", e)
	}
	if e = s.UnpublishComposeSite(context.Background(), org.ID, site.ID, pub.Revision); e != nil {
		t.Fatal(e)
	}
	if e = s.SubmitPublishedComposeForm(context.Background(), "localhost:4300", "/", "0/children/0", good); !errors.Is(e, ErrComposeNotFound) {
		t.Fatalf("unpublished form accepted: %v", e)
	}
}
func TestComposeSubmissionFormRejectsInjectedSchema(t *testing.T) {
	good := `{"version":3,"nodes":[{"type":"submission-form","template":"submission-form.core","submissionForm":{"kind":"survey","title":"Question","fields":[{"key":"answer","label":"Answer","kind":"text","required":true}]}}]}`
	if _, e := parseComposeDocument(json.RawMessage(good)); e != nil {
		t.Fatal(e)
	}
	for _, invalid := range []string{
		strings.Replace(good, `"kind":"survey"`, `"kind":"javascript"`, 1),
		strings.Replace(good, `"key":"answer"`, `"key":"__proto__"`, 1),
		strings.Replace(good, `"title":"Question"`, `"title":"Question","html":"<script>"`, 1),
		strings.Replace(good, `"kind":"text"`, `"kind":"code"`, 1),
		strings.Replace(good, `"required":true`, `"required":true,"secret":true`, 1),
		strings.Replace(good, `"type":"submission-form"`, `"type":"text"`, 1),
	} {
		if _, e := parseComposeDocument(json.RawMessage(invalid)); !errors.Is(e, ErrComposeInvalid) {
			t.Errorf("invalid schema accepted %s: %v", invalid, e)
		}
	}
}
