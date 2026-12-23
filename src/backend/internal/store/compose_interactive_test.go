package store

import "context"

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestComposePublicInteractiveBlocksValidation(t *testing.T) {
	for _, tc := range []struct {
		kind  string
		items []ComposeInteractionItem
	}{
		{"tabs", []ComposeInteractionItem{{Label: "Overview", Text: "Overview content"}, {Label: "Details", Text: "Details content"}}},
		{"accordion", []ComposeInteractionItem{{Label: "Shipping", Text: "2 days"}, {Label: "Returns", Text: "30 days"}}},
		{"dialog", []ComposeInteractionItem{{Label: "More information", Text: "Read these details"}}},
	} {
		raw, _ := json.Marshal(ComposeDocument{Version: 3, Nodes: []ComposeNode{{Type: "interactive", Template: "interactive.default", Interaction: &ComposeInteraction{Kind: tc.kind, Items: tc.items}}}})
		doc, err := parseComposeDocument(raw)
		if err != nil {
			t.Fatalf("%s should publish: %v", tc.kind, err)
		}
		clone := cloneComposeDocument(&ComposeDocument{Nodes: doc.Nodes}).Nodes
		clone[0].Interaction.Items[0].Text = "Modified"
		if doc.Nodes[0].Interaction.Items[0].Text != ""+tc.items[0].Text {
			t.Fatal("mutable interaction snapshot")
		}
	}
	for _, raw := range []string{
		`{"version":3,"nodes":[{"type":"interactive","template":"interactive.default","interaction":{"kind":"script","items":[{"label":"Run","text":"x"}]}}]}`,
		`{"version":3,"nodes":[{"type":"interactive","template":"interactive.default","interaction":{"kind":"tabs","items":[{"label":"Only","text":"one"}]}}]}`,
		`{"version":3,"nodes":[{"type":"interactive","template":"interactive.default","interaction":{"kind":"dialog","items":[{"label":"A","text":"one"},{"label":"B","text":"two"}]}}]}`,
		`{"version":3,"nodes":[{"type":"interactive","template":"interactive.default","interaction":{"kind":"dialog","items":[{"label":"A","text":"one","html":"<script>alert(1)</script>"}]}}]}`,
		`{"version":3,"nodes":[{"type":"interactive","template":"interactive.default","interaction":{"kind":"dialog","items":[{"label":"A","text":"one"}]},"href":"javascript:alert(1)"}]}`,
		`{"version":3,"nodes":[{"type":"interactive","template":"interactive.default","interaction":{"kind":"dialog","items":[{"label":"A","text":"one"}]},"appId":"org.unsafe"}]}`,
		`{"version":3,"nodes":[{"type":"text","template":"text.body","text":"Hello","interaction":{"kind":"dialog","items":[{"label":"A","text":"one"}]}}]}`,
		`{"version":3,"nodes":[{"type":"interactive","template":"interactive.default","interaction":{"kind":"dialog","items":[{"label":"A","text":"line\nfeed"}]}}]}`,
		`{"version":3,"nodes":[{"type":"interactive","template":"interactive.default","interaction":{"kind":"dialog","items":[{"label":"A","text":"one"}],"other":true}}]}`,
	} {
		if _, err := parseComposeDocument(json.RawMessage(raw)); !errors.Is(err, ErrComposeInvalid) {
			t.Errorf("accepted invalid interaction: %s err=%v", raw, err)
		}
	}
	long := strings.Repeat("X", 2049)
	raw, _ := json.Marshal(ComposeDocument{Version: 3, Nodes: []ComposeNode{{Type: "interactive", Template: "interactive.default", Interaction: &ComposeInteraction{Kind: "dialog", Items: []ComposeInteractionItem{{Label: "Title", Text: long}}}}}})
	if _, err := parseComposeDocument(raw); !errors.Is(err, ErrComposeInvalid) {
		t.Fatal("unbounded interaction text accepted")
	}
}

func TestComposeInteractivePublishingAndReopening(t *testing.T) {
	repo, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, err := repo.CreateOrganization(context.Background(), "Interaction Org", "interaction-org")
	if err != nil {
		t.Fatal(err)
	}
	site, err := repo.CreateComposeSite(context.Background(), org.ID, "Interactive Site", "interaction-site")
	if err != nil {
		t.Fatal(err)
	}
	original := json.RawMessage(`{"version":3,"nodes":[{"type":"section","template":"section.default","children":[{"type":"interactive","template":"interactive.default","interaction":{"kind":"tabs","items":[{"label":"News","text":"Hello"},{"label":"FAQ","text":"World"}]}}]}]}`)
	page, err := repo.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Home", original)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = repo.BindComposeDomain(context.Background(), org.ID, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	if _, ok := mustS1fPublicComposePageByHost(t, repo, "localhost:4300", "/"); ok {
		t.Fatal("draft unexpectedly public")
	}
	if _, err = repo.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	got, ok := mustS1fPublicComposePageByHost(t, repo, "localhost:4300", "/")
	if !ok {
		t.Fatal("page missing")
	}
	target := got.Document.Nodes[0].Children[0].Interaction
	if target == nil || target.Kind != "tabs" || target.Items[1].Text != "World" {
		t.Fatalf("interaction not published: %+v", target)
	}
	target.Items[1].Text = "TAMPER"
	again, _ := mustS1fPublicComposePageByHost(t, repo, "localhost:4300", "/")
	if again.Document.Nodes[0].Children[0].Interaction.Items[1].Text != "World" {
		t.Fatal("public block aliased across reads")
	}
	if _, err = repo.UpdateComposePage(context.Background(), org.ID, site.ID, page.ID, "Home", json.RawMessage(`{"version":3,"nodes":[{"type":"text","template":"text.body","text":"New draft"}]}`), page.Revision); err != nil {
		t.Fatal(err)
	}
	again, _ = mustS1fPublicComposePageByHost(t, repo, "localhost:4300", "/")
	if again.Document.Nodes[0].Children[0].Interaction == nil {
		t.Fatal("draft mutation leaked into active publication")
	}
}
