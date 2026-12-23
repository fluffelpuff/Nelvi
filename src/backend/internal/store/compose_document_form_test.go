package store

import "context"

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

const composeFormDocument = `{"version":3,"logic":{"state":{"formEmail1":"","formDone1":false},"actions":{"formComplete1":[{"type":"set","key":"formDone1","value":true}]}},"nodes":[{"type":"section","template":"section.default","children":[{"type":"form","template":"form.local","label":"Lokal bestätigen","action":"formComplete1","children":[{"type":"input","template":"input.default","label":"E-Mail","stateKey":"formEmail1","inputKind":"email","placeholder":"beispiel@example.org","required":true},{"type":"text","template":"text.muted","text":"Lokal verarbeitet – nichts versendet","visibleWhen":"formDone1"}]}]}]}`

func TestComposeLocalFormPublicationSnapshot(t *testing.T) {
	db, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	site, err := db.CreateComposeSite(context.Background(), DefaultOrganizationID, "Form", "local-form")
	if err != nil {
		t.Fatal(err)
	}
	page, err := db.CreateComposePage(context.Background(), DefaultOrganizationID, site.ID, "/", "Form", json.RawMessage(composeFormDocument))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.BindComposeDomain(context.Background(), DefaultOrganizationID, site.ID, "localhost:4319"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.BuildComposePublication(context.Background(), DefaultOrganizationID, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	published, ok := mustS1fPublicComposePageByHost(t, db, "localhost:4319", "/")
	if !ok || len(published.Document.Nodes) == 0 {
		t.Fatal("published form missing")
	}
	form := published.Document.Nodes[0].Children[0]
	if form.Action != "formComplete1" || form.Children[0].InputKind != "email" || !form.Children[0].Required {
		t.Fatalf("form lost data: %+v", form)
	}
	form.Children[0].Label = "attacker"
	published.Document.Logic.State["formEmail1"] = json.RawMessage(`"attacker"`)
	again, _ := mustS1fPublicComposePageByHost(t, db, "localhost:4319", "/")
	if again.Document.Nodes[0].Children[0].Children[0].Label != "E-Mail" || string(again.Document.Logic.State["formEmail1"]) != `""` {
		t.Fatal("publication snapshot is mutable")
	}
	changed := strings.Replace(composeFormDocument, "Lokal bestätigen", "Bestätigen", 1)
	if _, err := db.UpdateComposePage(context.Background(), DefaultOrganizationID, site.ID, page.ID, "Form", json.RawMessage(changed), page.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := db.BuildComposePublication(context.Background(), DefaultOrganizationID, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RestoreComposePublication(context.Background(), DefaultOrganizationID, site.ID, 1, 2); err != nil {
		t.Fatal(err)
	}
	rolled, _ := mustS1fPublicComposePageByHost(t, db, "localhost:4319", "/")
	if rolled.Document.Nodes[0].Children[0].Label != "Lokal bestätigen" {
		t.Fatal("form rollback failed")
	}
}

func TestComposeLocalFormFailClosed(t *testing.T) {
	if _, err := parseComposeDocument(json.RawMessage(composeFormDocument)); err != nil {
		t.Fatalf("valid form rejected: %v", err)
	}
	cases := []struct{ name, old, replacement string }{
		{"script field", `"inputKind":"email"`, `"inputKind":"script"`},
		{"non-string state", `"formEmail1":""`, `"formEmail1":false`},
		{"nonexistent state", `"stateKey":"formEmail1"`, `"stateKey":"unknown"`},
		{"unknown action", `"action":"formComplete1"`, `"action":"missing"`},
		{"forged endpoint", `"template":"form.local"`, `"template":"form.local","endpoint":"https://evil.example"`},
		{"arbitrary css", `"inputKind":"email"`, `"inputKind":"email","style":"display:none"`},
		{"form js", `"label":"Lokal bestätigen"`, `"label":"Lokal bestätigen","onclick":"send()"`},
		{"invalid text control", `"placeholder":"beispiel@example.org"`, `"placeholder":"abc\nxyz"`},
		{"form nested", `"type":"input","template":"input.default"`, `"type":"form","template":"form.local"`},
		{"wrong template", `"template":"input.default"`, `"template":"input.remote"`},
	}
	for _, tc := range cases {
		value := strings.Replace(composeFormDocument, tc.old, tc.replacement, 1)
		if value == composeFormDocument {
			t.Fatalf("test mutation %s missing", tc.name)
		}
		if _, err := parseComposeDocument(json.RawMessage(value)); !errors.Is(err, ErrComposeInvalid) {
			t.Errorf("accepted invalid %s: %v", tc.name, err)
		}
	}
	// Even a well-typed standalone input cannot appear outside an logic form.
	standalone := `{"version":3,"logic":{"state":{"data":""},"actions":{}},"nodes":[{"type":"input","template":"input.default","label":"Eingabe","stateKey":"data","inputKind":"text"}]}`
	if _, err := parseComposeDocument(json.RawMessage(standalone)); !errors.Is(err, ErrComposeInvalid) {
		t.Fatalf("standalone input accepted: %v", err)
	}
}
