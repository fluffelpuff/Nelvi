package store

import "context"

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestComposePublishingWorkflowRevisionIsolationAndPersistence(t *testing.T) {
	dir := t.TempDir()
	s, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, err := s.CreateOrganization(context.Background(), "Owner", "owner")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateOrganization(context.Background(), "Other", "other")
	if err != nil {
		t.Fatal(err)
	}
	site, err := s.CreateComposeSite(context.Background(), org.ID, "Website", "web")
	if err != nil {
		t.Fatal(err)
	}
	domain, err := s.BindComposeDomain(context.Background(), org.ID, site.ID, "localhost:4300")
	if err != nil || domain.Status != "verified" {
		t.Fatalf("domain %v: %+v", err, domain)
	}
	if _, err = s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision, 0); !errors.Is(err, ErrComposeInvalid) || !strings.Contains(err.Error(), "Startseite /") {
		t.Fatalf("missing home must explain the required page path: %v", err)
	}
	home, err := s.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Home", json.RawMessage(`{"version":3,"nodes":[{"type":"text","template":"text.body","text":"Version one"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.BuildComposePublication(context.Background(), other.ID, site.ID, site.Revision, 0); !errors.Is(err, ErrComposeNotFound) {
		t.Fatalf("foreign publish: %v", err)
	}
	p1, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision, 0); !errors.Is(err, ErrComposeConflict) {
		t.Fatalf("stale concurrent publish: %v", err)
	}
	if err = s.UnpublishComposeSite(context.Background(), other.ID, site.ID, p1.Revision); !errors.Is(err, ErrComposeNotFound) {
		t.Fatalf("foreign unpublish: %v", err)
	}
	if err = s.UnpublishComposeSite(context.Background(), org.ID, site.ID, p1.Revision+1); !errors.Is(err, ErrComposeConflict) {
		t.Fatalf("stale unpublish: %v", err)
	}
	if _, err = s.RestoreComposePublication(context.Background(), org.ID, site.ID, 999, p1.Revision); !errors.Is(err, ErrComposeNotFound) {
		t.Fatalf("missing restore: %v", err)
	}
	if _, err = s.RestoreComposePublication(context.Background(), other.ID, site.ID, p1.Revision, p1.Revision); !errors.Is(err, ErrComposeNotFound) {
		t.Fatalf("foreign restore: %v", err)
	}
	if err = s.UnpublishComposeSite(context.Background(), org.ID, site.ID, p1.Revision); err != nil {
		t.Fatal(err)
	}
	if _, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/"); ok {
		t.Fatal("unpublish still public")
	}
	if err = s.UnpublishComposeSite(context.Background(), org.ID, site.ID, p1.Revision); !errors.Is(err, ErrComposeConflict) {
		t.Fatalf("repeat unpublish: %v", err)
	}
	if _, err = s.RestoreComposePublication(context.Background(), org.ID, site.ID, p1.Revision, p1.Revision); !errors.Is(err, ErrComposeConflict) {
		t.Fatalf("stale restore: %v", err)
	}
	updated, err := s.UpdateComposePage(context.Background(), org.ID, site.ID, home.ID, "Home", json.RawMessage(`{"version":3,"nodes":[{"type":"text","template":"text.body","text":"Version two"}]}`), home.Revision)
	if err != nil {
		t.Fatal(err)
	}
	_ = updated
	p2, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision, 0)
	if err != nil {
		t.Fatal(err)
	}
	if p2.Revision != 2 {
		t.Fatalf("revision after unpublish %d", p2.Revision)
	}
	if _, err = s.RestoreComposePublication(context.Background(), org.ID, site.ID, 1, 0); !errors.Is(err, ErrComposeConflict) {
		t.Fatalf("stale rollback: %v", err)
	}
	restored, err := s.RestoreComposePublication(context.Background(), org.ID, site.ID, 1, p2.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Revision != 3 || !restored.Active {
		t.Fatalf("unexpected restored %+v", restored)
	}
	public, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if !ok || public.Document.Nodes[0].Text != "Version one" {
		t.Fatalf("rollback did not restore original content %+v", public)
	}
	pubs, err := s.ListComposePublications(context.Background(), org.ID, site.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pubs) != 3 || pubs[0].Revision != 3 || !pubs[0].Active || pubs[1].Active || pubs[2].Active {
		t.Fatalf("history %+v", pubs)
	}
	if _, err = s.ListComposePublications(context.Background(), other.ID, site.ID); !errors.Is(err, ErrComposeNotFound) {
		t.Fatalf("foreign history: %v", err)
	}
	// A restart may never reactivate a previous version or leak drafts.
	reopened, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	after, ok := mustS1fPublicComposePageByHost(t, reopened, "localhost:4300", "/")
	if !ok || after.Document.Nodes[0].Text != "Version one" {
		t.Fatalf("restored snapshot not durable: %+v", after)
	}
	if err = reopened.UnpublishComposeSite(context.Background(), org.ID, site.ID, 3); err != nil {
		t.Fatal(err)
	}
	restarted, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok = mustS1fPublicComposePageByHost(t, restarted, "localhost:4300", "/"); ok {
		t.Fatal("restart resurrected revoked site")
	}
}
