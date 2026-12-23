package store

import (
	"encoding/json"
	"testing"
)

func TestComposeEntityFormIsStrictlyAppBound(t *testing.T) {
	valid := `{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"example.portal","display":"inline","entityForm":{"entityType":"example.orders.item","title":"Anfrage","fields":[{"key":"name","label":"Name","kind":"text","required":true},{"key":"quantity","label":"Menge","kind":"number"},{"key":"approved","label":"Genehmigt","kind":"boolean"}],"showList":true}}]}`
	doc, err := parseComposeDocument(json.RawMessage(valid))
	if err != nil || doc.Nodes[0].EntityForm == nil {
		t.Fatalf("valid app form rejected: %v", err)
	}
	publicComposeNodes(doc.Nodes)
	if doc.Nodes[0].AppID != "" || doc.Nodes[0].EntityForm == nil {
		t.Fatal("public projection lost redaction or safe form metadata")
	}
	for name, payload := range map[string]string{
		"on text block":     `{"version":3,"nodes":[{"type":"text","template":"text.body","text":"test","entityForm":{"entityType":"example.orders.item","title":"Test","fields":[{"key":"name","label":"Name","kind":"text"}]}}]}`,
		"prototype":         `{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"example.portal","display":"inline","entityForm":{"entityType":"example.orders.item","title":"Test","fields":[{"key":"constructor","label":"Unsafe","kind":"text"}]}}]}`,
		"owner spoof":       `{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"example.portal","display":"inline","entityForm":{"entityType":"example.orders.item","title":"Test","fields":[{"key":"visitorOwnerId","label":"Owner","kind":"text"}]}}]}`,
		"duplicate":         `{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"example.portal","display":"inline","entityForm":{"entityType":"example.orders.item","title":"Test","fields":[{"key":"name","label":"Name","kind":"text"},{"key":"name","label":"Name 2","kind":"text"}]}}]}`,
		"wrong type":        `{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"example.portal","display":"inline","entityForm":{"entityType":"example.orders.item","title":"Test","fields":[{"key":"name","label":"Name","kind":"script"}]}}]}`,
		"unknown code":      `{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"example.portal","display":"inline","entityForm":{"entityType":"example.orders.item","title":"Test","fields":[{"key":"name","label":"Name","kind":"text","html":"<script>bad</script>"}]}}]}`,
		"empty":             `{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"example.portal","display":"inline","entityForm":{"entityType":"example.orders.item","title":"Test","fields":[]}}]}`,
		"unsupported block": `{"version":3,"nodes":[{"type":"entity-form","entityType":"example.orders.item"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseComposeDocument(json.RawMessage(payload)); err == nil {
				t.Fatal("unsafe form accepted")
			}
		})
	}
}
