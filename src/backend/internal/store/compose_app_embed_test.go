package store

import "context"

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestComposeV1AppBlocksInlineAndWholePage(t *testing.T) {
	valid := []string{
		`{"version":3,"nodes":[{"type":"heading","template":"heading.hero","level":1,"text":"Hello"},{"type":"app","template":"app.inline","appId":"org.example.booking","display":"inline"}]}`,
		`{"version":3,"nodes":[{"type":"section","template":"section.wide","children":[{"type":"app","template":"app.inline","appId":"org.example.booking","display":"inline"}]}]}`,
		`{"version":3,"nodes":[{"type":"app","template":"app.page","appId":"org.example.booking","display":"page"}]}`,
	}
	for _, raw := range valid {
		if _, err := parseComposeDocument(json.RawMessage(raw)); err != nil {
			t.Fatalf("valid app document failed: %s: %v", raw, err)
		}
	}
	invalid := []string{
		`{"version":3,"nodes":[{"type":"app","template":"app.page","appId":"org.example.booking","display":"page"},{"type":"text","template":"text.body","text":"not alone"}]}`,
		`{"version":3,"nodes":[{"type":"section","template":"section.default","children":[{"type":"app","template":"app.page","appId":"org.example.booking","display":"page"}]}]}`,
		`{"version":3,"nodes":[{"type":"app","template":"app.public","appId":"org.example.booking","display":"public"}]}`,
		`{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"admin...broken","display":"inline"}]}`,
		`{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"org.example.booking","display":"inline","html":"<script>evil</script>"}]}`,
		`{"version":3,"nodes":[{"type":"text","template":"text.body","text":"x","appId":"org.example.booking"}]}`,
		`{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"org.example.booking","display":"inline","token":"secret"}]}`,
	}
	for _, raw := range invalid {
		if _, err := parseComposeDocument(json.RawMessage(raw)); err == nil {
			t.Errorf("unsafe app accepted: %s", raw)
		}
	}
}
func TestComposeV1AppPublishedSnapshotRemainsPrivateAndNonExecutable(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, err := s.CreateOrganization(context.Background(), "Test owner", "owner")
	if err != nil {
		t.Fatal(err)
	}
	site, err := s.CreateComposeSite(context.Background(), org.ID, "Example", "example")
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Home", json.RawMessage(`{"version":3,"nodes":[{"type":"heading","template":"heading.hero","text":"Example","level":1},{"type":"app","template":"app.inline","appId":"org.example.booking","display":"inline"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CreateComposePage(context.Background(), org.ID, site.ID, "/booking", "Book", json.RawMessage(`{"version":3,"nodes":[{"type":"app","template":"app.page","appId":"org.example.booking","display":"page"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.BindComposeDomain(context.Background(), org.ID, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		path    string
		index   int
		display string
	}{{"/", 1, "inline"}, {"/booking", 0, "page"}} {
		pub, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", test.path)
		if !ok {
			t.Fatalf("no page %s", test.path)
		}
		block := pub.Document.Nodes[test.index]
		if block.Type != "app" || block.Display != test.display || block.AppID != "" {
			t.Fatalf("public leaked app reference: %+v", block)
		}
		encoded, _ := json.Marshal(pub)
		if strings.Contains(string(encoded), "org.example.booking") {
			t.Fatal("published app identifier leaked to anonymous browser")
		}
	}
}
