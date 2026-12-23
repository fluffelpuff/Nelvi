package store

import "context"

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestComposeLayoutTreeValidationAndPublication(t *testing.T) {
	valid := json.RawMessage(`{"version":3,"nodes":[{"type":"section","template":"section.wide","children":[{"type":"heading","template":"heading.hero","level":1,"text":"Hello"},{"type":"container","template":"container.default","tone":"muted","children":[{"type":"layout","template":"layout.grid","columns":2,"children":[{"type":"section","template":"section.default","children":[{"type":"text","template":"text.body","text":"Left"}]},{"type":"section","template":"section.default","children":[{"type":"button","template":"button.primary","label":"Next","href":"/about"}]}]}]}]}]}`)
	doc, err := parseComposeDocument(valid)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Nodes) != 1 || doc.Nodes[0].Children[1].Children[0].Children[0].Children[0].Text != "Left" {
		t.Fatal("nested parse failed")
	}
	cloned := cloneComposeDocument(&doc).Nodes
	cloned[0].Children[1].Children[0].Children[0].Children[0].Text = "TAMPER"
	if doc.Nodes[0].Children[1].Children[0].Children[0].Children[0].Text != "Left" {
		t.Fatal("nested snapshot slice alias")
	}
	cases := []string{
		`{"version":3,"nodes":[{"type":"section","template":"section.default","width":"huge","children":[]}]}`,
		`{"version":3,"nodes":[{"type":"layout","template":"layout.grid","columns":1,"children":[{"type":"section","template":"section.default","children":[]}]}]}`,
		`{"version":3,"nodes":[{"type":"layout","template":"layout.grid","columns":4,"children":[{"type":"section","template":"section.default","children":[]},{"type":"section","template":"section.default","children":[]},{"type":"section","template":"section.default","children":[]},{"type":"section","template":"section.default","children":[]}]}]}`,
		`{"version":3,"nodes":[{"type":"container","template":"container.default","tone":"muted","children":[{"type":"text","template":"text.body","text":"x","html":"<script>"}]}]}`,
		`{"version":3,"nodes":[{"type":"section","template":"section.default","children":[{"type":"button","template":"button.primary","label":"Bad","href":"javascript:alert(1)"}]}]}`,
	}
	for _, tc := range cases {
		if _, err := parseComposeDocument(json.RawMessage(tc)); !errors.Is(err, ErrComposeInvalid) {
			t.Errorf("unsafe layout accepted: %s", tc)
		}
	}
	// The node limit counts the whole tree, however the nodes are distributed.
	tooMany := ComposeDocument{Version: 3}
	for i := 0; i < 5; i++ {
		container := ComposeNode{Type: "container", Template: "container.default", Children: make([]ComposeNode, 80)}
		for j := range container.Children {
			container.Children[j] = ComposeNode{Type: "text", Text: "ok"}
		}
		tooMany.Nodes = append(tooMany.Nodes, container)
	}
	raw, _ := json.Marshal(tooMany)
	if _, err := parseComposeDocument(raw); !errors.Is(err, ErrComposeInvalid) {
		t.Fatal("nested total block limit not enforced")
	}
	// Real store snapshot + domain projection remains immutable and isolated.
	repo, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, err := repo.CreateOrganization(context.Background(), "Layout owner", "layout-owner")
	if err != nil {
		t.Fatal(err)
	}
	site, err := repo.CreateComposeSite(context.Background(), org.ID, "Layout site", "layout-site")
	if err != nil {
		t.Fatal(err)
	}
	home, err := repo.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Home", valid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.BindComposeDomain(context.Background(), org.ID, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	if _, ok := mustS1fPublicComposePageByHost(t, repo, "localhost:4300", "/"); ok {
		t.Fatal("draft leaked")
	}
	if _, err := repo.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	result, ok := mustS1fPublicComposePageByHost(t, repo, "localhost:4300", "/")
	if !ok {
		t.Fatal("missing public page")
	}
	if result.Document.Nodes[0].Children[0].Text != "Hello" {
		t.Fatal("nested block lost")
	}
	result.Document.Nodes[0].Children[0].Text = "TAMPER"
	result.Document.Nodes[0].Children[1].Children[0].Children[0].Children[0].Text = "TAMPER"
	again, _ := mustS1fPublicComposePageByHost(t, repo, "localhost:4300", "/")
	if again.Document.Nodes[0].Children[0].Text != "Hello" || again.Document.Nodes[0].Children[1].Children[0].Children[0].Children[0].Text != "Left" {
		t.Fatal("mutable public projection")
	}
	changed := json.RawMessage(strings.ReplaceAll(string(valid), "Hello", "PRIVATE"))
	if _, err := repo.UpdateComposePage(context.Background(), org.ID, site.ID, home.ID, "Home", changed, home.Revision); err != nil {
		t.Fatal(err)
	}
	again, _ = mustS1fPublicComposePageByHost(t, repo, "localhost:4300", "/")
	if again.Document.Nodes[0].Children[0].Text != "Hello" {
		t.Fatal("draft was published without user intent")
	}
}
