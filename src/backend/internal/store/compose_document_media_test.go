package store

import "context"

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

const composeMediaDocument = `{"version":3,"nodes":[{"type":"container","template":"container.default","children":[{"type":"card","template":"card.default","children":[{"type":"image","template":"image.default","src":"https://images.example.org/landscape.jpg","alt":"Ein See im Gebirge","fit":"cover","aspect":"wide"},{"type":"heading","template":"heading.section","level":2,"text":"Berge"},{"type":"divider","template":"divider.default"},{"type":"text","template":"text.body","text":"Ein neues Reiseziel"}]}]}]}`

func TestComposeMediaCardsPublicationAndRollback(t *testing.T) {
	db, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org := DefaultOrganizationID
	site, err := db.CreateComposeSite(context.Background(), org, "Media", "media")
	if err != nil {
		t.Fatal(err)
	}
	page, err := db.CreateComposePage(context.Background(), org, site.ID, "/", "Home", json.RawMessage(composeMediaDocument))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.BindComposeDomain(context.Background(), org, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	if _, ok := mustS1fPublicComposePageByHost(t, db, "localhost:4300", "/"); ok {
		t.Fatal("draft leaked")
	}
	if _, err = db.BuildComposePublication(context.Background(), org, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	got, ok := mustS1fPublicComposePageByHost(t, db, "localhost:4300", "/")
	if !ok || len(got.Document.Nodes) == 0 {
		t.Fatal("published media missing")
	}
	img := got.Document.Nodes[0].Children[0].Children[0]
	if img.Type != "image" || img.Alt != "Ein See im Gebirge" || img.Aspect != "wide" {
		t.Fatalf("media fields lost: %+v", img)
	}
	got.Document.Nodes[0].Children[0].Children[0].Src = "https://attacker.example/pixel"
	again, _ := mustS1fPublicComposePageByHost(t, db, "localhost:4300", "/")
	if again.Document.Nodes[0].Children[0].Children[0].Src != "https://images.example.org/landscape.jpg" {
		t.Fatal("mutable publication")
	}
	update := strings.Replace(composeMediaDocument, "Ein See im Gebirge", "Ein anderer See", 1)
	if _, err = db.UpdateComposePage(context.Background(), org, site.ID, page.ID, "Home", json.RawMessage(update), page.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err = db.BuildComposePublication(context.Background(), org, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	newPage, _ := mustS1fPublicComposePageByHost(t, db, "localhost:4300", "/")
	if newPage.Document.Nodes[0].Children[0].Children[0].Alt != "Ein anderer See" {
		t.Fatal("republish ignored alt text")
	}
	if _, err = db.RestoreComposePublication(context.Background(), org, site.ID, 1, 2); err != nil {
		t.Fatal(err)
	}
	rolled, _ := mustS1fPublicComposePageByHost(t, db, "localhost:4300", "/")
	if rolled.Document.Nodes[0].Children[0].Children[0].Alt != "Ein See im Gebirge" {
		t.Fatal("rollback did not restore media")
	}
}

func TestComposeRejectsUnsafeMediaAndCardProperties(t *testing.T) {
	if _, err := parseComposeDocument(json.RawMessage(composeMediaDocument)); err != nil {
		t.Fatalf("valid media rejected: %v", err)
	}
	for _, tc := range []struct{ name, old, replace string }{
		{"script scheme", `https://images.example.org/landscape.jpg`, `javascript:alert(1)`},
		{"data scheme", `https://images.example.org/landscape.jpg`, `data:image/svg+xml;base64,PHN2Zz4=`},
		{"local IP", `https://images.example.org/landscape.jpg`, `https://127.0.0.1/private.png`},
		{"internal DNS", `https://images.example.org/landscape.jpg`, `https://metadata.internal/test.png`},
		{"http", `https://images.example.org/landscape.jpg`, `http://images.example.org/photo`},
		{"credentials", `https://images.example.org/landscape.jpg`, `https://me:pass@images.example.org/photo`},
		{"fragment", `https://images.example.org/landscape.jpg`, `https://images.example.org/image#secret`},
		{"missing alt", `"alt":"Ein See im Gebirge"`, `"alt":""`},
		{"bad fit", `"fit":"cover"`, `"fit":"position:absolute"`},
		{"bad aspect", `"aspect":"wide"`, `"aspect":"calc(1)"`},
		{"script attr", `"alt":"Ein See im Gebirge"`, `"alt":"Ein See im Gebirge","onclick":"execute()"`},
		{"custom CSS", `"template":"card.default"`, `"template":"card.default","style":"color:red"`},
		{"app capability in card", `"template":"card.default"`, `"template":"card.default","guestAllowed":true`},
		{"invalid child count", `"type":"card","template":"card.default","children":`, `"type":"card","template":"card.default","children":[] ,"unused":`},
	} {
		bad := strings.Replace(composeMediaDocument, tc.old, tc.replace, 1)
		if bad == composeMediaDocument {
			t.Fatalf("case %s didn't mutate", tc.name)
		}
		if _, err := parseComposeDocument(json.RawMessage(bad)); !errors.Is(err, ErrComposeInvalid) {
			t.Errorf("%s accepted: %v", tc.name, err)
		}
	}
}
