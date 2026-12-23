package nar

import "testing"

func TestNexaWindowResourceRules(t *testing.T) {
	build := func(resourceType, content string) error {
		doc := NewDocument(FormatApp, "nelvi.demo", "26.12.0.26122114", "Demo")
		doc.Resources = []Resource{NewResource("ui.main", resourceType, "application/vnd.nexa.nxbf", []byte(content))}
		doc.App = &AppSpec{Windows: []WindowDefinition{{ID: "main", Title: "Demo", UI: "ui.main", Initial: true}}}
		return doc.Validate()
	}
	if err := build(ResourceTypeNexa, "NXBF-program"); err != nil {
		t.Fatalf("valid Nexa window rejected: %v", err)
	}
	if err := build(ResourceTypeNexa, "not a program"); err == nil {
		t.Fatal("Nexa resource without NXBF magic accepted")
	}
	if err := build("svg", "NXBF-program"); err == nil {
		t.Fatal("window with a non-Nexa resource accepted")
	}
}
