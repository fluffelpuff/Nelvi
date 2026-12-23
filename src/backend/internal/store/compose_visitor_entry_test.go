package store

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestComposeVisitorEntryIsPresentationOnlyAndStrictlyValidated(t *testing.T) {
	for _, entry := range []string{"", "login", "register"} {
		block := map[string]any{"type": "app", "template": "app.page", "appId": "com.example.portal", "display": "page", "visitorRegistrationAllowed": true}
		if entry != "" {
			block["visitorEntry"] = entry
		}
		raw, _ := json.Marshal(map[string]any{"version": composeDocumentVersion, "nodes": []any{block}})
		doc, err := parseComposeDocument(raw)
		if err != nil || len(doc.Nodes) != 1 || doc.Nodes[0].VisitorEntry != entry {
			t.Fatalf("valid visitor entry %q: %v", entry, err)
		}
		publicComposeNodes(doc.Nodes)
		if doc.Nodes[0].AppID != "" || doc.Nodes[0].GuestAllowed || doc.Nodes[0].VisitorRegistrationAllowed != nil {
			t.Fatalf("redaction failed for %q", entry)
		}
		if doc.Nodes[0].VisitorEntry != entry {
			t.Fatalf("presentation preference lost for %q", entry)
		}
	}
	for _, raw := range []string{
		`{"version":3,"nodes":[{"type":"app","template":"app.page","appId":"com.example.portal","display":"page","visitorEntry":"admin"}]}`,
		`{"version":3,"nodes":[{"type":"app","template":"app.page","appId":"com.example.portal","display":"page","visitorEntry":"javascript:alert(1)"}]}`,
		`{"version":3,"nodes":[{"type":"text","template":"text.body","text":"Hi","visitorEntry":"register"}]}`,
		`{"version":3,"nodes":[{"type":"text","template":"text.body","text":"Hi","visitorRegistrationAllowed":true}]}`,
		`{"version":3,"nodes":[{"type":"app","template":"app.page","appId":"com.example.portal","display":"page","visitorEntry":123}]}`,
	} {
		if _, err := parseComposeDocument(json.RawMessage(raw)); !errors.Is(err, ErrComposeInvalid) {
			t.Fatalf("invalid entry accepted: %s, err %v", raw, err)
		}
	}
}
