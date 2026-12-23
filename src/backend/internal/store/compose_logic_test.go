package store

import "context"

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

const composeCounterDocument = `{"version":3,"logic":{"state":{"counter":0,"showDetails":false},"actions":{"counterUp":[{"type":"increment","key":"counter","amount":1}],"counterReset":[{"type":"reset","key":"counter"}],"toggleDetails":[{"type":"toggle","key":"showDetails"}]}},"nodes":[{"type":"section","children":[{"type":"heading","level":2,"text":"Interactive"},{"type":"text","text":"Klicks: ","stateKey":"counter"},{"type":"button","template":"button.primary","label":"More","action":"counterUp"},{"type":"button","template":"button.secondary","label":"Reset","action":"counterReset"},{"type":"button","template":"button.secondary","label":"Show","action":"toggleDetails"},{"type":"text","text":"Details","visibleWhen":"showDetails"}]}]}`

func TestComposeLogicIsOnlyTypedLocalState(t *testing.T) {
	valid, err := parseComposeDocument(json.RawMessage(composeCounterDocument))
	if err != nil || len(valid.Nodes) == 0 || valid.Logic.State["counter"] == nil {
		t.Fatalf("parse counter: %v", err)
	}
	rejects := []struct{ fragment, change string }{
		{`"amount":1`, `"amount":100000`},
		{`"amount":1`, `"amount":0`},
		{`"type":"increment"`, `"type":"fetch"`},
		{`"type":"increment"`, `"type":"eval"`},
		{`"type":"increment"`, `"type":"runScript"`},
		{`"type":"increment"`, `"type":"set"`},
		{`"key":"counter","amount":1`, `"key":"showDetails","amount":1`},
		{`"key":"showDetails"`, `"key":"prototype"`},
		{`"action":"counterUp"`, `"action":"unknown"`},
		{`"stateKey":"counter"`, `"stateKey":"missing"`},
		{`"visibleWhen":"showDetails"`, `"visibleWhen":"counter"`},
		{`"state":{"counter":0`, `"state":{"counter":{},`},
		{`"state":{"counter":0`, `"state":{"counter":null,`},
		{`"state":{"counter":0`, `"state":{"counter":0.5,`},
		{`"state":{"counter":0`, `"state":{"counter":1000001,`},
		{`"type":"toggle","key":"showDetails"`, `"type":"toggle","key":"showDetails","css":"red"`},
		{`"action":"counterUp"`, `"action":"counterUp","href":"/"`},
		{`"action":"counterUp"`, `"action":"counterUp","onclick":"danger()"`},
		{`"action":"counterUp"`, `"action":"counterUp","style":"color:red"`},
		{`"logic":{"state"`, `"logic":{"source":"eval(1)","state"`},
	}
	for _, item := range rejects {
		doc := strings.Replace(composeCounterDocument, item.fragment, item.change, 1)
		if doc == composeCounterDocument {
			t.Fatalf("bad test input %q", item.fragment)
		}
		if _, err := parseComposeDocument(json.RawMessage(doc)); !errors.Is(err, ErrComposeInvalid) {
			t.Errorf("accepted logic poison %s: %v", item.change, err)
		}
	}
	// Every operation is checked against a state key of the right type.
	for _, change := range []string{`"setState"`, `"download"`, `"window.location"`} {
		doc := strings.Replace(composeCounterDocument, `"counterUp"`, change, 1)
		if _, err := parseComposeDocument(json.RawMessage(doc)); !errors.Is(err, ErrComposeInvalid) {
			t.Errorf("undefined action accepted: %s", change)
		}
	}
}

func TestComposeLogicPublishedSnapshotsAndRollback(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, err := s.CreateOrganization(context.Background(), "Logic Org", "logic-org")
	if err != nil {
		t.Fatal(err)
	}
	site, err := s.CreateComposeSite(context.Background(), org.ID, "Logic Site", "logic-site")
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Home", json.RawMessage(composeCounterDocument))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.BindComposeDomain(context.Background(), org.ID, site.ID, "localhost:4327"); err != nil {
		t.Fatal(err)
	}
	if _, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4327", "/"); ok {
		t.Fatal("unpublished logic leaked")
	}
	if _, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	first, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4327", "/")
	if !ok || first.Document.Logic == nil {
		t.Fatal("logic snapshot missing")
	}
	first.Document.Logic.State["counter"][0] = '9'
	first.Document.Logic.Actions["counterUp"][0].Type = "eval"
	next, _ := mustS1fPublicComposePageByHost(t, s, "localhost:4327", "/")
	if string(next.Document.Logic.State["counter"]) != "0" || next.Document.Logic.Actions["counterUp"][0].Type != "increment" {
		t.Fatal("public logic mutated via reference")
	}
	updated := strings.Replace(composeCounterDocument, `"counter":0`, `"counter":12`, 1)
	if _, err := s.UpdateComposePage(context.Background(), org.ID, site.ID, page.ID, "Home", json.RawMessage(updated), page.Revision); err != nil {
		t.Fatal(err)
	}
	before, _ := mustS1fPublicComposePageByHost(t, s, "localhost:4327", "/")
	if string(before.Document.Logic.State["counter"]) != "0" {
		t.Fatal("draft leaked into published state")
	}
	if _, err := s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	after, _ := mustS1fPublicComposePageByHost(t, s, "localhost:4327", "/")
	if string(after.Document.Logic.State["counter"]) != "12" {
		t.Fatal("new logic not published")
	}
	if _, err := s.RestoreComposePublication(context.Background(), org.ID, site.ID, 1, 2); err != nil {
		t.Fatal(err)
	}
	rolled, _ := mustS1fPublicComposePageByHost(t, s, "localhost:4327", "/")
	if got := string(rolled.Document.Logic.State["counter"]); got != "0" {
		t.Fatal(fmt.Sprintf("logic not restored: %s", got))
	}
}
