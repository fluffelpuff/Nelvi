package store

import (
	"encoding/json"
	"testing"
)

func TestComposeEntityEditRequiresExplicitListAndApp(t *testing.T) {
	base := `{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"example.portal","display":"inline","entityForm":{"entityType":"example.runtime.item","title":"Tasks","fields":[{"key":"name","label":"Name","kind":"text","required":true}],"showList":true,"allowEdit":true,"allowDelete":true}}]}`
	doc, err := parseComposeDocument(json.RawMessage(base))
	if err != nil || doc.Nodes[0].EntityForm == nil || !doc.Nodes[0].EntityForm.AllowEdit || !doc.Nodes[0].EntityForm.AllowDelete {
		t.Fatalf("valid edit/delete configuration rejected: %v", err)
	}
	cloned := cloneComposeDocument(&ComposeDocument{Nodes: doc.Nodes}).Nodes
	if cloned[0].EntityForm == doc.Nodes[0].EntityForm || !cloned[0].EntityForm.AllowEdit {
		t.Fatal("form metadata must be deep copied")
	}
	publicComposeNodes(cloned)
	if cloned[0].AppID != "" || cloned[0].EntityForm == nil || !cloned[0].EntityForm.AllowDelete {
		t.Fatal("public snapshot must redact app identity but preserve form settings")
	}
	for _, name := range []string{
		`"showList":false,"allowEdit":true`,
		`"showList":false,"allowDelete":true`,
		`"showList":false,"allowEdit":true,"allowDelete":true`,
	} {
		bad := `{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"example.portal","display":"inline","entityForm":{"entityType":"example.runtime.item","title":"Tasks","fields":[{"key":"name","label":"Name","kind":"text"}],` + name + `}}]}`
		if _, err := parseComposeDocument(json.RawMessage(bad)); err == nil {
			t.Fatalf("allowed edit/delete without list: %s", name)
		}
	}
	for _, payload := range []string{
		`{"version":3,"nodes":[{"type":"text","template":"text.body","text":"Hello","entityForm":{"entityType":"example.runtime.item","title":"Tasks","fields":[{"key":"name","label":"Name","kind":"text"}],"showList":true,"allowEdit":true}}]}`,
		`{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"example.portal","display":"inline","entityForm":{"entityType":"example.runtime.item","title":"Tasks","fields":[{"key":"visitorOwnerId","label":"Owner","kind":"text"}],"showList":true,"allowEdit":true}}]}`,
	} {
		if _, err := parseComposeDocument(json.RawMessage(payload)); err == nil {
			t.Fatal("unsafe edit configuration accepted")
		}
	}
	legacy := `{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"example.portal","display":"inline","entityForm":{"entityType":"example.runtime.item","title":"Tasks","fields":[{"key":"name","label":"Name","kind":"text"}]}}]}`
	old, err := parseComposeDocument(json.RawMessage(legacy))
	if err != nil || old.Nodes[0].EntityForm.AllowEdit || old.Nodes[0].EntityForm.AllowDelete {
		t.Fatalf("existing forms must default to no edit/delete: %v", err)
	}
}
