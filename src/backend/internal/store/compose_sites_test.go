package store

import "context"

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestComposeSitesPersistentAndRevisionSafe(t *testing.T) {
	dir := t.TempDir()
	s, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, err := s.CreateOrganization(context.Background(), "Example", "example")
	if err != nil {
		t.Fatal(err)
	}
	site, err := s.CreateComposeSite(context.Background(), org.ID, "Main Site", "main")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateComposeSite(context.Background(), org.ID, "Duplicate", "main"); !errors.Is(err, ErrComposeConflict) {
		t.Fatalf("duplicate site: %v", err)
	}
	other, err := s.CreateOrganization(context.Background(), "Other", "other")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateComposeSite(context.Background(), other.ID, "Main Site", "main"); err != nil {
		t.Fatalf("same slug across tenants should be allowed: %v", err)
	}
	if _, err = s.CreateComposeSite(context.Background(), "unknown", "Bad", "bad"); !errors.Is(err, ErrComposeNotFound) {
		t.Fatalf("unknown tenant: %v", err)
	}
	if _, err = s.CreateComposeSite(context.Background(), org.ID, "Bad", "../escape"); !errors.Is(err, ErrComposeInvalid) {
		t.Fatalf("invalid slug: %v", err)
	}
	body := json.RawMessage(`{"version":3,"nodes":[{"type":"text","template":"text.body","text":"Hello"}]}`)
	page, err := s.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Start", body)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Dup", body); !errors.Is(err, ErrComposeConflict) {
		t.Fatalf("duplicate route: %v", err)
	}
	if _, err = s.CreateComposePage(context.Background(), org.ID, site.ID, "/../../secret", "Bad", body); !errors.Is(err, ErrComposeInvalid) {
		t.Fatalf("unsafe path: %v", err)
	}
	if _, err = s.CreateComposePage(context.Background(), org.ID, site.ID, "/okay", "Bad", json.RawMessage(`null`)); !errors.Is(err, ErrComposeInvalid) {
		t.Fatalf("invalid document: %v", err)
	}
	if _, err = s.UpdateComposePage(context.Background(), other.ID, site.ID, page.ID, "Poison", body, 1); !errors.Is(err, ErrComposeNotFound) {
		t.Fatalf("cross tenant write: %v", err)
	}
	updated, err := s.UpdateComposePage(context.Background(), org.ID, site.ID, page.ID, "Startseite", json.RawMessage(`{"version":3,"nodes":[]}`), 1)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Revision != 2 {
		t.Fatalf("expected revision 2, got %d", updated.Revision)
	}
	if _, err = s.UpdateComposePage(context.Background(), org.ID, site.ID, page.ID, "stale", body, 1); !errors.Is(err, ErrComposeConflict) {
		t.Fatalf("stale write accepted: %v", err)
	}
	revs := mustS1fListComposePageRevisions(t, s, org.ID, site.ID, page.ID)
	if len(revs) != 2 || string(revs[0].Document) != string(body) || revs[1].Title != "Startseite" {
		t.Fatalf("immutable revisions missing: %+v", revs)
	}
	// A caller must not modify internal state through returned RawMessage slices.
	revs[0].Document[0] = 'x'
	page.Document[0] = 'x'
	if revs2 := mustS1fListComposePageRevisions(t, s, org.ID, site.ID, page.ID); string(revs2[0].Document) != string(body) {
		t.Fatal("revision aliasing")
	}
	if _, err = s.UpdateComposeSite(context.Background(), org.ID, site.ID, "New", 0, false); !errors.Is(err, ErrComposeInvalid) {
		t.Fatalf("missing revision accepted: %v", err)
	}
	if _, err = s.UpdateComposeSite(context.Background(), org.ID, site.ID, "New", site.Revision, false); err != nil {
		t.Fatal(err)
	}
	// Read the same state from disk to establish durable website and page records.
	reopened, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	got, ok := mustS1fComposePageByID(t, reopened, org.ID, site.ID, page.ID)
	if !ok || got.Revision != 2 || got.Title != "Startseite" {
		t.Fatalf("round-trip failed: %+v %v", got, ok)
	}
	if len(mustS1fListComposeSites(t, reopened, other.ID)) != 1 || len(mustS1fListComposeSites(t, reopened, org.ID)) != 1 {
		t.Fatal("tenant isolation lost")
	}
	current, _ := mustS1fComposeSiteByID(t, reopened, site.ID)
	if _, err = reopened.UpdateComposeSite(context.Background(), org.ID, site.ID, "", current.Revision, true); err != nil {
		t.Fatal(err)
	}
	if _, ok = mustS1fComposePageByID(t, reopened, org.ID, site.ID, page.ID); ok {
		t.Fatal("archived site exposed page")
	}
}

func TestComposeSitesSharedAcrossCoordinatedNodes(t *testing.T) {
	backend := &coordinatedMemoryBackend{}
	a, _, err := OpenWithBackend(backend, "", "admin", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := OpenWithBackend(backend, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	org, err := a.CreateOrganization(context.Background(), "Shared", "shared")
	if err != nil {
		t.Fatal(err)
	}
	site, err := b.CreateComposeSite(context.Background(), org.ID, "Web", "web")
	if err != nil {
		t.Fatal(err)
	}
	if sites := mustS1fListComposeSites(t, a, org.ID); len(sites) != 1 || sites[0].ID != site.ID {
		t.Fatalf("node A did not see site created on node B: %+v", sites)
	}
	page, err := a.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Start", json.RawMessage(`{"version":3,"nodes":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := mustS1fComposePageByID(t, b, org.ID, site.ID, page.ID); !ok || got.Revision != 1 {
		t.Fatalf("node B did not see page: %+v %v", got, ok)
	}
	if _, err = b.UpdateComposePage(context.Background(), org.ID, site.ID, page.ID, "Updated", json.RawMessage(`{"version":3,"nodes":[]}`), 1); err != nil {
		t.Fatal(err)
	}
	if _, err = a.UpdateComposePage(context.Background(), org.ID, site.ID, page.ID, "Stale", json.RawMessage(`{"version":3,"nodes":[]}`), 1); !errors.Is(err, ErrComposeConflict) {
		t.Fatalf("cross-node stale overwrite: %v", err)
	}
	if got, ok := mustS1fComposePageByID(t, a, org.ID, site.ID, page.ID); !ok || got.Title != "Updated" || got.Revision != 2 {
		t.Fatalf("shared revision mismatch: %+v", got)
	}
}
