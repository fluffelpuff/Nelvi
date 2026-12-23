package store

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestComposeMediaLinksAndButtonVariants(t *testing.T) {
	valid := json.RawMessage(`{"version":3,"nodes":[{"type":"section","template":"section.default","children":[{"type":"image","template":"image.default","fit":"contain","aspect":"natural","src":"https://cdn.example.org/team.jpg","alt":"Das Team","caption":"Unser Team"},{"type":"button","template":"button.secondary","label":"Kontakt","href":"/kontakt"},{"type":"link","template":"link.default","label":"Mehr","href":"https://example.org/about"}]}]}`)
	doc, err := parseComposeDocument(valid)
	if err != nil {
		t.Fatal(err)
	}
	blocks := doc.Nodes[0].Children
	if len(blocks) != 3 || blocks[0].Alt != "Das Team" || blocks[1].Template != "button.secondary" || blocks[2].Type != "link" {
		t.Fatalf("wrong media projection: %+v", blocks)
	}
	cloned := cloneComposeDocument(&doc).Nodes
	cloned[0].Children[0].Src = "https://evil.example/changed.jpg"
	if doc.Nodes[0].Children[0].Src != "https://cdn.example.org/team.jpg" {
		t.Fatal("aliased publication media")
	}
	unsafe := []string{
		`{"version":3,"nodes":[{"type":"image","template":"image.default","fit":"contain","aspect":"natural","src":"javascript:alert(1)","alt":"x"}]}`,
		`{"version":3,"nodes":[{"type":"image","template":"image.default","fit":"contain","aspect":"natural","src":"http://example.org/a.jpg","alt":"x"}]}`,
		`{"version":3,"nodes":[{"type":"image","template":"image.default","fit":"contain","aspect":"natural","src":"https://127.0.0.1/private","alt":"x"}]}`,
		`{"version":3,"nodes":[{"type":"image","template":"image.default","fit":"contain","aspect":"natural","src":"https://assets.local/photo.jpg","alt":"x"}]}`,
		`{"version":3,"nodes":[{"type":"image","template":"image.default","fit":"contain","aspect":"natural","src":"//example.org/a.jpg","alt":"x"}]}`,
		`{"version":3,"nodes":[{"type":"image","template":"image.default","fit":"contain","aspect":"natural","src":"https://user:pass@example.org/a.jpg","alt":"x"}]}`,
		`{"version":3,"nodes":[{"type":"image","template":"image.default","fit":"contain","aspect":"natural","src":"https://example.org/a.jpg#fragment","alt":"x"}]}`,
		`{"version":3,"nodes":[{"type":"image","template":"image.default","fit":"contain","aspect":"natural","src":"https://example.org/a.jpg","alt":""}]}`,
		`{"version":3,"nodes":[{"type":"image","template":"image.default","fit":"contain","aspect":"natural","src":"https://example.org/a.jpg","alt":"x","onload":"alert(1)"}]}`,
		`{"version":3,"nodes":[{"type":"button","template":"button.primary","variant":"css","label":"x","href":"/"}]}`,
		`{"version":3,"nodes":[{"type":"link","template":"link.default","label":"x","href":"data:text/html,hello"}]}`,
		`{"version":3,"nodes":[{"type":"text","template":"text.body","text":"ok","src":"https://example.org/x"}]}`,
		`{"version":3,"nodes":[{"type":"section","template":"section.wide","children":[],"src":"https://example.org/x"}]}`,
	}
	for _, raw := range unsafe {
		if _, err := parseComposeDocument(json.RawMessage(raw)); !errors.Is(err, ErrComposeInvalid) {
			t.Errorf("unsafe media accepted: %s", raw)
		}
	}
	// The plain cases stay valid.
	for _, raw := range []string{`{"version":3,"nodes":[{"type":"heading","template":"heading.hero","text":"Alt","level":1}]}`, `{"version":3,"nodes":[{"type":"button","template":"button.primary","label":"Start","href":"/"}]}`} {
		if _, err := parseComposeDocument(json.RawMessage(raw)); err != nil {
			t.Fatalf("backward compatibility %s: %v", raw, err)
		}
	}
}
