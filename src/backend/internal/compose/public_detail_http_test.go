package compose

import "context"

import (
	"encoding/json"
	"nelvi/internal/store"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A real public host serves both the deep-link SPA document and its immutable
// JSON projection without exposing the draft, Entity IDs or private fields.
func TestPublicCuratedDetailHTTPDeepLink(t *testing.T) {
	s, _, err := store.Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, err := s.CreateOrganization(context.Background(), "Publisher", "publisher")
	if err != nil {
		t.Fatal(err)
	}
	site, err := s.CreateComposeSite(context.Background(), org.ID, "Blog", "blog")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.BindComposeDomain(context.Background(), org.ID, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	record, _, err := s.CreateEntityTransactional(context.Background(), "example.blog.article", map[string]any{"title": "A real post", "summary": "Visible text", "status": "published", "secret": "DO_NOT_EXPOSE"}, store.MutationMeta{OrganizationID: org.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Home", json.RawMessage(`{"version":3,"nodes":[{"type":"heading","template":"heading.hero","level":1,"text":"Home"}]}`)); err != nil {
		t.Fatal(err)
	}
	block := store.ComposeNode{Type: "public-collection", Template: "public-collection.curated", PublicCollection: &store.ComposePublicCollection{EntityType: "example.blog.article", Title: "Blog", TitleField: "title", SummaryField: "summary", Layout: "cards", RecordIDs: []string{record.ID}}}
	doc, err := json.Marshal(store.ComposeDocument{Version: 3, Nodes: []store.ComposeNode{block}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateComposePage(context.Background(), org.ID, site.ID, "/blog", "Blog", doc); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err = os.WriteFile(filepath.Join(root, "index.html"), []byte("<html>Public Compose shell</html>"), 0600); err != nil {
		t.Fatal(err)
	}
	s.SetComposePageCompiler(sourceCompiler{})
	h := RoutedPublicHandler(root, "test", func() bool { return true }, s)
	fetch := func(p string) (int, string) {
		r := httptest.NewRequest(http.MethodGet, "http://localhost"+p, nil)
		r.Host = "localhost:4300"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, withProgram(w.Body.String())
	}
	if code, _ := fetch("/blog/a-real-post"); code != 404 {
		t.Fatalf("unpublished deep link: %d", code)
	}
	pub, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if code, body := fetch("/blog/a-real-post"); code != 200 || !strings.Contains(body, "Public Compose shell") {
		t.Fatalf("deep-link shell: %d %s", code, body)
	}
	code, body := fetch("/_nelvi/compose/page.json?path=/blog/a-real-post")
	if code != 200 || !strings.Contains(body, "A real post") || !strings.Contains(body, "Visible text") || strings.Contains(body, record.ID) || strings.Contains(body, "DO_NOT_EXPOSE") || strings.Contains(body, "example.blog.article") {
		t.Fatalf("unsafe deep-link JSON: %d %s", code, body)
	}
	for _, p := range []string{"/blog/no-such-post", "/_nelvi/compose/page.json?path=/blog/no-such-post", "/blog/a-real-post/other"} {
		if code, _ := fetch(p); code != 404 {
			t.Fatalf("unexpected route %s: %d", p, code)
		}
	}
	if err = s.UnpublishComposeSite(context.Background(), org.ID, site.ID, pub.Revision); err != nil {
		t.Fatal(err)
	}
	if code, _ := fetch("/blog/a-real-post"); code != 404 {
		t.Fatalf("revoked route: %d", code)
	}
}
