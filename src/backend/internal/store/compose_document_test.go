package store

import "context"

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

const composeHomeDocument = `{"version":3,"nodes":[{"type":"section","template":"section.wide","children":[{"type":"heading","template":"heading.hero","level":1,"text":"Welcome"},{"type":"text","template":"text.body","text":"The real published page page"},{"type":"button","template":"button.primary","label":"About","href":"/about"}]},{"type":"navigation","template":"navigation.default"}]}`

func TestComposePublicPagesAndCompatibility(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, err := s.CreateOrganization(context.Background(), "Publisher", "publisher")
	if err != nil {
		t.Fatal(err)
	}
	site, err := s.CreateComposeSite(context.Background(), org.ID, "Studio", "studio")
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Home", json.RawMessage(composeHomeDocument))
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CreateComposePage(context.Background(), org.ID, site.ID, "/about", "About", json.RawMessage(`{"version":3,"nodes":[{"type":"heading","template":"heading.hero","text":"Legacy alive","level":1}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.BindComposeDomain(context.Background(), org.ID, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	if _, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/"); ok {
		t.Fatal("private page draft leaked")
	}
	if _, err = s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	got, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if !ok || got.Document.Version != 3 || len(got.Document.Nodes) == 0 || got.Document.Nodes[0].Children[0].Text != "Welcome" {
		t.Fatalf("page publication: %+v", got)
	}
	got.Document.Nodes[0].Children[0].Text = "tampered"
	again, _ := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if again.Document.Nodes[0].Children[0].Text != "Welcome" {
		t.Fatal("mutable public page projection")
	}
	legacy, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/about")
	if !ok || legacy.Document.Version != 3 || legacy.Document.Nodes[0].Text != "Legacy alive" {
		t.Fatalf("legacy page lost: %+v", legacy)
	}
	revision2 := strings.Replace(composeHomeDocument, "Welcome", "New draft", 1)
	if _, err = s.UpdateComposePage(context.Background(), org.ID, site.ID, page.ID, "Home", json.RawMessage(revision2), page.Revision); err != nil {
		t.Fatal(err)
	}
	unchanged, _ := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if unchanged.Document.Nodes[0].Children[0].Text != "Welcome" {
		t.Fatal("draft page leaked")
	}
	if _, err = s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	changed, _ := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if changed.Document.Nodes[0].Children[0].Text != "New draft" {
		t.Fatal("republish failed")
	}
	if _, err = s.RestoreComposePublication(context.Background(), org.ID, site.ID, 1, 2); err != nil {
		t.Fatal(err)
	}
	restored, _ := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if restored.Document.Nodes[0].Children[0].Text != "Welcome" {
		t.Fatal("page rollback failed")
	}
}

func TestComposeRejectsCodeCSSAndMalformedNodes(t *testing.T) {
	valid, err := parseComposeDocument(json.RawMessage(composeHomeDocument))
	if err != nil || len(valid.Nodes) == 0 {
		t.Fatalf("page missing: %v", err)
	}
	bad := []string{
		`"template":"button.primary","style":"color:red",`,
		`"template":"button.primary","class":"evil",`,
		`"template":"button.primary","css":"x",`,
		`"template":"button.primary","onclick":"eval(1)",`,
		`"template":"button.primary","innerHTML":"<script>",`,
		`"template":"button.primary","src":"https://evil.test/s.js",`,
	}
	for _, poison := range bad {
		document := strings.Replace(composeHomeDocument, `"template":"button.primary",`, poison, 1)
		if _, err = parseComposeDocument(json.RawMessage(document)); !errors.Is(err, ErrComposeInvalid) {
			t.Fatalf("forbidden author property %q accepted: %v", poison, err)
		}
	}
	for _, poison := range []string{
		strings.Replace(composeHomeDocument, `"button.primary"`, `"button.custom.css"`, 1),
		strings.Replace(composeHomeDocument, `"href":"/about"`, `"href":"javascript:alert(1)"`, 1),
		strings.Replace(composeHomeDocument, `"type":"button"`, `"type":"iframe"`, 1),
		strings.Replace(composeHomeDocument, `"type":"button"`, `"type":"script"`, 1),
		strings.Replace(composeHomeDocument, `"version":3`, `"version":4`, 1),
		strings.Replace(composeHomeDocument, `"href":"/about"`, `"href":"//evil.example"`, 1),
	} {
		if _, err = parseComposeDocument(json.RawMessage(poison)); !errors.Is(err, ErrComposeInvalid) {
			t.Fatalf("forbidden page accepted: %s", poison)
		}
	}
	tooDeep := ComposeNode{Type: "text", Text: "end"}
	for i := 0; i <= maxComposeDepth; i++ {
		tooDeep = ComposeNode{Type: "section", Children: []ComposeNode{tooDeep}}
	}
	if validComposeDocument(&ComposeDocument{Version: 3, Nodes: []ComposeNode{tooDeep}}) {
		t.Fatal("unbounded recursion")
	}
}
