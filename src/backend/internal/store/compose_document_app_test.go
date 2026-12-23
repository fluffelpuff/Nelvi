package store

import "context"

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

const composeAppDocument = `{"version":3,"nodes":[{"type":"section","template":"section.default","children":[{"type":"heading","template":"heading.section","level":2,"text":"Apps"},{"type":"layout","template":"layout.stack","children":[{"type":"app","template":"app.inline","appId":"com.example.notes","display":"inline","guestAllowed":true,"visitorRegistrationAllowed":false,"visitorEntry":"login"}]}]},{"type":"app","template":"app.inline","appId":"com.example.booking","display":"inline","guestAllowed":false,"visitorRegistrationAllowed":true,"visitorEntry":"register"}]}`

func TestComposeAppPublicationAdmissionAndRedaction(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org := DefaultOrganizationID
	site, err := s.CreateComposeSite(context.Background(), org, "Page Apps", "page-apps")
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.CreateComposePage(context.Background(), org, site.ID, "/", "Home", json.RawMessage(composeAppDocument))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.BindComposeDomain(context.Background(), org, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	for _, slot := range []string{"0/children/1/children/0", "1"} {
		if _, _, _, _, ok := mustS1fResolvePublishedComposeAppAdmission(t, s, "localhost:4300", "/", slot); ok {
			t.Fatal("unpublished slot admitted", slot)
		}
	}
	if _, err = s.BuildComposePublication(context.Background(), org, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		slot, id       string
		guest, visitor bool
	}{
		{"0/children/1/children/0", "com.example.notes", true, false},
		{"1", "com.example.booking", false, true},
	} {
		id, owner, guest, visitor, ok := mustS1fResolvePublishedComposeAppAdmission(t, s, "localhost:4300", "/", tc.slot)
		if !ok || id != tc.id || owner != org || guest != tc.guest || visitor != tc.visitor {
			t.Fatalf("slot %s: got %q %q %v %v %v", tc.slot, id, owner, guest, visitor, ok)
		}
	}
	pub, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if !ok || len(pub.Document.Nodes) == 0 {
		t.Fatal("published page missing")
	}
	exposed, _ := json.Marshal(pub)
	if strings.Contains(string(exposed), "com.example.notes") || strings.Contains(string(exposed), "com.example.booking") || strings.Contains(string(exposed), "guestAllowed") || strings.Contains(string(exposed), "visitorRegistrationAllowed") {
		t.Fatal("app ID or authorization leaked into internet-facing snapshot")
	}
	nested := pub.Document.Nodes[0].Children[1].Children[0]
	if nested.Type != "app" || nested.AppID != "" || nested.Template != "app.inline" {
		t.Fatal("public app placeholder missing or contains ID")
	}
	pub.Document.Nodes[0].Children[1].Children[0].AppID = "tampered"
	unchanged, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if !ok || unchanged.Document.Nodes[0].Children[1].Children[0].AppID != "" {
		t.Fatal("public projection mutated")
	}
	for _, tc := range []struct{ host, path, slot string }{
		{"attacker.example", "/", "1"}, {"localhost:4300", "/other", "1"},
		{"localhost:4300", "/", "0"}, {"localhost:4300", "/", "0/children/0"},
		{"localhost:4300", "/", "0/children/1"}, {"localhost:4300", "/", "0/children/1/columns/0"},
		{"localhost:4300", "/", "00/children/1/children/0"}, {"localhost:4300", "/", "0/children/1/children/1"},
		{"localhost:4300", "/", "0/children/1/children/0/children/0"},
		{"localhost:4300", "/", "../1"},
	} {
		if _, _, _, _, ok := mustS1fResolvePublishedComposeAppAdmission(t, s, tc.host, tc.path, tc.slot); ok {
			t.Fatalf("forged slot accepted: %+v", tc)
		}
	}
	changed := strings.Replace(composeAppDocument, "com.example.booking", "com.example.updated", 1)
	_, err = s.UpdateComposePage(context.Background(), org, site.ID, page.ID, "Home", json.RawMessage(changed), page.Revision)
	if err != nil {
		t.Fatal(err)
	}
	id, _, _, _, _ := mustS1fResolvePublishedComposeAppAdmission(t, s, "localhost:4300", "/", "1")
	if id != "com.example.booking" {
		t.Fatal("unpublished draft changed current app")
	}
	if _, err = s.BuildComposePublication(context.Background(), org, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	id, _, _, _, _ = mustS1fResolvePublishedComposeAppAdmission(t, s, "localhost:4300", "/", "1")
	if id != "com.example.updated" {
		t.Fatal("republish did not update app")
	}
	if _, err = s.RestoreComposePublication(context.Background(), org, site.ID, 1, 2); err != nil {
		t.Fatal(err)
	}
	id, _, _, _, _ = mustS1fResolvePublishedComposeAppAdmission(t, s, "localhost:4300", "/", "1")
	if id != "com.example.booking" {
		t.Fatal("rollback did not restore app")
	}
	if err = s.UnpublishComposeSite(context.Background(), org, site.ID, 3); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, ok = mustS1fResolvePublishedComposeAppAdmission(t, s, "localhost:4300", "/", "1"); ok {
		t.Fatal("unpublished app resolved")
	}
}

func TestComposeRejectsInvalidAppDeclarations(t *testing.T) {
	good, err := parseComposeDocument(json.RawMessage(composeAppDocument))
	if err != nil || len(good.Nodes) == 0 {
		t.Fatalf("valid app rejected: %v", err)
	}
	for _, tc := range []struct{ name, needle, repl string }{
		{"css", "\"appId\":\"com.example.notes\"", "\"style\":\"display:block\",\"appId\":\"com.example.notes\""},
		{"html", "\"appId\":\"com.example.notes\"", "\"innerHTML\":\"<b>bad</b>\",\"appId\":\"com.example.notes\""},
		{"controller injection", "\"appId\":\"com.example.notes\"", "\"controller\":\"core.secret()\",\"appId\":\"com.example.notes\""},
		{"external target", "\"appId\":\"com.example.notes\"", "\"src\":\"https://attacker.invalid/app.js\",\"appId\":\"com.example.notes\""},
		{"wrong template", "\"app.inline\"", "\"app.fullscreen\""},
		{"wrong display", "\"display\":\"inline\"", "\"display\":\"page\""},
		{"invalid app id", "com.example.notes", "../private"},
		{"action escape", "\"appId\":\"com.example.notes\"", "\"action\":\"callCore\",\"appId\":\"com.example.notes\""},
		{"wrong guest type", "\"guestAllowed\":true", "\"guestAllowed\":\"true\""},
		{"foreign policy on heading", "\"text\":\"Apps\"", "\"text\":\"Apps\",\"guestAllowed\":true"},
	} {
		candidate := strings.Replace(composeAppDocument, tc.needle, tc.repl, 1)
		if candidate == composeAppDocument {
			t.Fatalf("case %s did not modify doc", tc.name)
		}
		if _, err = parseComposeDocument(json.RawMessage(candidate)); !errors.Is(err, ErrComposeInvalid) {
			t.Errorf("%s accepted: %v", tc.name, err)
		}
	}
}
