package store

import "context"

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// Public content is a curated field projection of actual Core entities, not
// a route around the visitor-owned entities API.
func TestComposePublicCollectionOnlyExplicitPublishedOwnedByOrganization(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, err := s.CreateOrganization(context.Background(), "Publisher", "publisher")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateOrganization(context.Background(), "Other", "other")
	if err != nil {
		t.Fatal(err)
	}
	site, err := s.CreateComposeSite(context.Background(), org.ID, "Example", "example")
	if err != nil {
		t.Fatal(err)
	}
	domain, err := s.BindComposeDomain(context.Background(), org.ID, site.ID, "localhost:4300")
	if err != nil || domain.Status != "verified" {
		t.Fatalf("domain: %+v %v", domain, err)
	}
	create := func(organization, status, title string, visitor bool) EntityRecord {
		meta := MutationMeta{OrganizationID: organization}
		if visitor {
			meta.VisitorOwnerID = "visitor-123"
			meta.VisitorAppID = "example.public"
		}
		record, _, e := s.CreateEntityTransactional(context.Background(), "example.blog.article", map[string]any{"title": title, "summary": "Public synopsis", "status": status, "secret": "SECRET_NEVER_PUBLIC"}, meta)
		if e != nil {
			t.Fatal(e)
		}
		return record
	}
	good := create(org.ID, "published", "Public article", false)
	draft := create(org.ID, "draft", "Draft", false)
	foreign := create(other.ID, "published", "Other organization", false)
	private := create(org.ID, "published", "Private visitor", true)
	doc := func(ids ...string) json.RawMessage {
		b, _ := json.Marshal(ComposeDocument{Version: 3, Nodes: []ComposeNode{{Type: "public-collection", Template: "public-collection.curated", PublicCollection: &ComposePublicCollection{EntityType: "example.blog.article", Title: "Articles", TitleField: "title", SummaryField: "summary", Layout: "cards", RecordIDs: ids}}}})
		return b
	}
	page, err := s.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Home", doc(good.ID))
	if err != nil {
		t.Fatal(err)
	}
	pub, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if len(pub.Pages) != 2 || len(pub.Pages[0].Document.Nodes[0].PublicItems) != 1 || !pub.Pages[1].GeneratedDetail {
		t.Fatalf("projection missing: %+v", pub)
	}
	result, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if !ok {
		t.Fatal("no published page")
	}
	block := result.Document.Nodes[0]
	if block.PublicCollection != nil || len(block.PublicItems) != 1 || block.PublicItems[0].Title != "Public article" || block.PublicItems[0].Summary != "Public synopsis" || block.PublicItems[0].Href != "/public-article" || block.PublicTitle != "Articles" {
		t.Fatalf("unsafe/broken public projection: %+v", block)
	}
	payload, _ := json.Marshal(result)
	if strings.Contains(string(payload), good.ID) || strings.Contains(string(payload), "secret") || strings.Contains(string(payload), "SECRET_NEVER_PUBLIC") || strings.Contains(string(payload), "example.blog.article") || strings.Contains(string(payload), "visitorOwnerId") {
		t.Fatalf("public payload leaked source: %s", payload)
	}
	// A real, deep-linkable detail page is served from the same approved
	// projection, without leaking record IDs, source schema or private fields.
	detail, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/public-article")
	if !ok || detail.Path != "/public-article" || detail.Title != "Public article" || len(detail.Document.Nodes) != 3 || len(detail.Navigation) != 1 || detail.Navigation[0].Path != "/" {
		t.Fatalf("generated public detail unavailable: %+v", detail)
	}
	if payload, _ := json.Marshal(detail); strings.Contains(string(payload), good.ID) || strings.Contains(string(payload), "secret") || strings.Contains(string(payload), "example.blog.article") || strings.Contains(string(payload), "SECRET_NEVER_PUBLIC") {
		t.Fatalf("detail leaked private source: %s", payload)
	}
	if _, exists := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/draft-article"); exists {
		t.Fatal("unknown detail path was accepted")
	}
	// Detached snapshot cannot be altered by an external caller.
	block.PublicItems[0].Title = "Injected"
	unchanged, _ := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if unchanged.Document.Nodes[0].PublicItems[0].Title != "Public article" {
		t.Fatal("snapshot aliases public response")
	}
	for _, bad := range []EntityRecord{draft, foreign, private} {
		latest, ok := mustS1fComposeSiteByID(t, s, site.ID)
		if !ok {
			t.Fatal("site lost")
		}
		updated, e := s.UpdateComposePage(context.Background(), org.ID, site.ID, page.ID, "Home", doc(bad.ID), page.Revision)
		if e != nil {
			t.Fatal(e)
		}
		page = updated
		if _, e = s.BuildComposePublication(context.Background(), org.ID, site.ID, latest.Revision); !errors.Is(e, ErrComposeInvalid) {
			t.Fatalf("unauthorized %s was published: %v", bad.ID, e)
		}
		still, _ := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
		if still.Document.Nodes[0].PublicItems[0].Title != "Public article" {
			t.Fatal("failed publish changed active site")
		}
	}
	// Attacker cannot supply pre-filled public projection fields in drafts.
	poisoned := json.RawMessage(`{"version":3,"nodes":[{"type":"public-collection","template":"public-collection.curated","publicItems":[{"title":"Attacker"}],"publicCollection":{"entityType":"example.blog.article","title":"Articles","titleField":"title","layout":"cards","recordIds":["` + good.ID + `"]}}]}`)
	latest, _ := mustS1fComposeSiteByID(t, s, site.ID)
	if _, e := s.UpdateComposePage(context.Background(), org.ID, site.ID, page.ID, "Home", poisoned, page.Revision); e != nil {
		t.Fatal(e)
	}
	if _, e := s.BuildComposePublication(context.Background(), org.ID, site.ID, latest.Revision); !errors.Is(e, ErrComposeInvalid) {
		t.Fatalf("client-fabricated publicItems accepted: %v", e)
	}
	// Unpublish immediately revokes the anonymous projection.
	if e := s.UnpublishComposeSite(context.Background(), org.ID, site.ID, pub.Revision); e != nil {
		t.Fatal(e)
	}
	if _, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/"); ok {
		t.Fatal("unpublished content visible")
	}
	if _, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/public-article"); ok {
		t.Fatal("unpublished detail visible")
	}
}

// Both editor-authored pages and projected items have globally unique URLs.
// Duplicate titles must not create ambiguous or silently overwritten routes.
func TestComposePublicDetailRouteCollisionFailsAtomically(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, err := s.CreateOrganization(context.Background(), "Publisher", "publisher")
	if err != nil {
		t.Fatal(err)
	}
	site, err := s.CreateComposeSite(context.Background(), org.ID, "News", "news")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.BindComposeDomain(context.Background(), org.ID, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	first, _, err := s.CreateEntityTransactional(context.Background(), "example.blog.article", map[string]any{"title": "Hello World", "status": "published"}, MutationMeta{OrganizationID: org.ID})
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := s.CreateEntityTransactional(context.Background(), "example.blog.article", map[string]any{"title": "Hello World", "status": "published"}, MutationMeta{OrganizationID: org.ID})
	if err != nil {
		t.Fatal(err)
	}
	doc := func(ids ...string) json.RawMessage {
		b, _ := json.Marshal(ComposeDocument{Version: 3, Nodes: []ComposeNode{{Type: "public-collection", Template: "public-collection.curated", PublicCollection: &ComposePublicCollection{EntityType: "example.blog.article", Title: "Blog", TitleField: "title", Layout: "cards", RecordIDs: ids}}}})
		return b
	}
	_, err = s.CreateComposePage(context.Background(), org.ID, site.ID, "/blog", "Blog", doc(first.ID))
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Home", json.RawMessage(`{"version":3,"nodes":[{"type":"heading","template":"heading.hero","level":1,"text":"Home"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	pub, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if len(pub.Pages) != 3 {
		t.Fatalf("expected 2 pages + detail: %+v", pub.Pages)
	}
	generated, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/blog/hello-world")
	if !ok || generated.Title != "Hello World" {
		t.Fatalf("missing blog detail: %+v", generated)
	}
	// Adding an explicit page at a generated URL must fail publication.
	conflict, err := s.CreateComposePage(context.Background(), org.ID, site.ID, "/blog/hello-world", "Explicit", json.RawMessage(`{"version":3,"nodes":[{"type":"text","template":"text.body","text":"Explicit"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	latest, _ := mustS1fComposeSiteByID(t, s, site.ID)
	if _, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, latest.Revision); !errors.Is(err, ErrComposeInvalid) {
		t.Fatalf("explicit collision accepted: %v", err)
	}
	if _, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/blog/hello-world"); !ok {
		t.Fatal("failed publish modified active detail")
	}
	if _, err := s.ArchiveComposePage(context.Background(), org.ID, site.ID, conflict.ID, conflict.Revision); err != nil {
		t.Fatal(err)
	}
	// Two approved records with the same title also fail atomically.
	var page ComposePage
	for _, candidate := range mustS1fListComposePages(t, s, org.ID, site.ID) {
		if candidate.Path == "/blog" {
			page = candidate
			break
		}
	}
	if page.ID == "" {
		t.Fatal("missing draft page")
	}
	_, err = s.UpdateComposePage(context.Background(), org.ID, site.ID, page.ID, "Blog", doc(first.ID, second.ID), page.Revision)
	if err != nil {
		t.Fatal(err)
	}
	latest, _ = mustS1fComposeSiteByID(t, s, site.ID)
	if _, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, latest.Revision); !errors.Is(err, ErrComposeInvalid) {
		t.Fatalf("duplicate title collision accepted: %v", err)
	}
}
