package systemapps

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestGeneratedCatalogIsSelfConsistent(t *testing.T) {
	seen := map[string]struct{}{}
	for _, definition := range All() {
		if definition.ID == "" || definition.Name == "" || definition.Version == "" || definition.Entry == "" {
			t.Fatalf("incomplete generated definition: %+v", definition)
		}
		if _, exists := seen[definition.ID]; exists {
			t.Fatalf("duplicate generated app ID %q", definition.ID)
		}
		seen[definition.ID] = struct{}{}
		raw, err := UI(definition.ID)
		if definition.Prebuilt() {
			if err == nil {
				t.Fatalf("prebuilt app %q must not embed its UI in the transitional core catalog", definition.ID)
			}
			continue
		}
		if err != nil {
			t.Fatalf("UI(%q): %v", definition.ID, err)
		}
		var root struct {
			XMLName xml.Name
			ID      string `xml:"id,attr"`
		}
		if err := xml.Unmarshal(raw, &root); err != nil {
			t.Fatalf("parse UI for %q: %v", definition.ID, err)
		}
		if root.XMLName.Local != "nelvi-app" || strings.TrimSpace(root.ID) != definition.ID {
			t.Fatalf("UI root mismatch for %q: element=%q id=%q", definition.ID, root.XMLName.Local, root.ID)
		}
	}
	if len(seen) == 0 {
		t.Fatal("generated app source catalog is empty")
	}
}
