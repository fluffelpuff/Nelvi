package store

import (
	"fmt"
	"regexp"
	"strings"
)

// A fragment is an authored but strictly typed page subtree. It cannot contain
// app capabilities, navigation, scripts, state actions, or other fragment refs.
// Only the Core expands a linked reference; the public runtime receives a
// fully materialized immutable tree.
type ComposeFragmentDefinition struct {
	Name string      `json:"name"`
	Root ComposeNode `json:"root"`
}

var composeFragmentID = regexp.MustCompile(`^fragment\.[a-z][a-z0-9-]{0,39}$`)
var composeFragmentField = regexp.MustCompile(`^(?:[0-3](?:\.[0-3]){0,3})\.(?:text|label|href)$`)

func validComposeFragmentName(name string) bool { return composeFragmentID.MatchString(name) }
func validComposeFragmentOverride(field, value string) bool {
	return composeFragmentField.MatchString(field) && len(value) > 0 && len(value) <= 4096 && validComposeText(value, 4096)
}
func validComposeFragmentDefinition(id string, d ComposeFragmentDefinition) bool {
	if !validComposeFragmentName(id) || d.Name != "" && (!validComposeText(d.Name, 80)) || (d.Root.Type != "section" && d.Root.Type != "layout") {
		return false
	}
	doc := &ComposeDocument{Version: composeDocumentVersion, Nodes: []ComposeNode{d.Root}}
	if !validComposeDocument(doc) {
		return false
	}
	total := 0
	var walk func(ComposeNode, int) bool
	walk = func(n ComposeNode, depth int) bool {
		total++
		if total > 32 || depth > 3 || n.Type == "app" || n.Type == "navigation" || n.Type == "fragment" || n.Action != "" || n.StateKey != "" || n.VisibleWhen != "" || n.Fragment != "" || len(n.Overrides) > 0 {
			return false
		}
		for _, ch := range n.Children {
			if !walk(ch, depth+1) {
				return false
			}
		}
		return true
	}
	return walk(d.Root, 0)
}

func applyComposeFragmentOverrides(root *ComposeNode, overrides map[string]string) error {
	if len(overrides) > 12 {
		return ErrComposeInvalid
	}
	for key, value := range overrides {
		if !validComposeFragmentOverride(key, value) {
			return ErrComposeInvalid
		}
		parts := strings.Split(key, ".")
		node := root
		for _, part := range parts[:len(parts)-1] {
			index := int(part[0] - '0')
			if len(part) != 1 || index >= len(node.Children) {
				return fmt.Errorf("%w: fragment slot not found", ErrComposeInvalid)
			}
			node = &node.Children[index]
		}
		switch parts[len(parts)-1] {
		case "text":
			if node.Type != "heading" && node.Type != "text" {
				return ErrComposeInvalid
			}
			node.Text = value
		case "label":
			if node.Type != "button" || len(value) > 120 {
				return ErrComposeInvalid
			}
			node.Label = value
		case "href":
			if node.Type != "button" || !validComposePublicLink(value) {
				return ErrComposeInvalid
			}
			node.Href = value
		default:
			return ErrComposeInvalid
		}
	}
	return nil
}

func expandComposeFragments(source *ComposeDocument, templates ComposeTemplates) (*ComposeDocument, error) {
	if source == nil {
		return nil, nil
	}
	if !validComposeDocument(source) {
		return nil, ErrComposeInvalid
	}
	copy := cloneComposeDocument(source)
	var walk func([]ComposeNode) error
	walk = func(nodes []ComposeNode) error {
		for i := range nodes {
			n := &nodes[i]
			if n.Type == "fragment" {
				definition, ok := templates.Fragments[n.Fragment]
				if !ok || !validComposeFragmentDefinition(n.Fragment, definition) {
					return fmt.Errorf("%w: fragment missing: %s", ErrComposeInvalid, n.Fragment)
				}
				root := cloneComposeDocument(&ComposeDocument{Version: composeDocumentVersion, Nodes: []ComposeNode{definition.Root}}).Nodes[0]
				if err := applyComposeFragmentOverrides(&root, n.Overrides); err != nil {
					return err
				}
				*n = root
			} else if err := walk(n.Children); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(copy.Nodes); err != nil {
		return nil, err
	}
	if !validComposeDocument(copy) {
		return nil, ErrComposeInvalid
	}
	return copy, nil
}

// System blocks provide a useful visual starter catalog without any stored CSS.
func systemComposeFragmentRegistry() map[string]ComposeFragmentDefinition {
	return map[string]ComposeFragmentDefinition{
		"fragment.hero": {Name: "Hero mit CTA", Root: ComposeNode{Type: "section", Template: "section.wide", Children: []ComposeNode{
			{Type: "heading", Template: "heading.hero", Level: 1, Text: "Deine Botschaft"},
			{Type: "text", Template: "text.body", Text: "Beschreibe hier dein Angebot und den Mehrwert für Besucher."},
			{Type: "button", Template: "button.primary", Label: "Mehr erfahren", Href: "/"},
		}}},
		"fragment.features": {Name: "Zweispaltige Vorteile", Root: ComposeNode{Type: "layout", Template: "layout.grid", Columns: 2, Gap: "normal", Children: []ComposeNode{
			{Type: "section", Template: "section.default", Children: []ComposeNode{{Type: "heading", Template: "heading.section", Level: 2, Text: "Vorteil eins"}, {Type: "text", Text: "Kurze Beschreibung des ersten Vorteils."}}},
			{Type: "section", Template: "section.default", Children: []ComposeNode{{Type: "heading", Template: "heading.section", Level: 2, Text: "Vorteil zwei"}, {Type: "text", Text: "Kurze Beschreibung des zweiten Vorteils."}}},
		}}},
	}
}
