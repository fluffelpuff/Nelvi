package store

import "testing"

func TestComposeResponsiveComponentPresets(t *testing.T) {
	section := ComposeNode{Type: "section", Template: "section.default", Width: "narrow", Children: []ComposeNode{{Type: "text", Template: "text.body", Text: "Test"}}}
	container := ComposeNode{Type: "container", Template: "container.default", Width: "wide", Children: []ComposeNode{{Type: "text", Template: "text.body", Text: "Test"}}}
	grid := ComposeNode{Type: "layout", Template: "layout.grid", Columns: 2, Collapse: "mobile", Children: []ComposeNode{section, container}}
	valid := func(node ComposeNode) bool {
		return validComposeDocument(&ComposeDocument{Version: 3, Nodes: []ComposeNode{node}})
	}
	if !valid(grid) {
		t.Fatal("typed per-component width/collapse should be admitted")
	}
	copied := cloneComposeDocument(&ComposeDocument{Version: 3, Nodes: []ComposeNode{grid}})
	if copied.Nodes[0].Collapse != "mobile" || copied.Nodes[0].Children[0].Width != "narrow" {
		t.Fatal("cloned publication lost responsive presets")
	}
	for _, bad := range []ComposeNode{
		{Type: "layout", Template: "layout.grid", Columns: 2, Collapse: "custom:970px", Children: []ComposeNode{section, container}},
		{Type: "layout", Template: "layout.stack", Collapse: "tablet", Children: []ComposeNode{section}},
		{Type: "layout", Template: "layout.grid", Columns: 2, Width: "wide", Children: []ComposeNode{section, container}},
		{Type: "section", Template: "section.default", Width: "calc(100% - 1px)", Children: []ComposeNode{}},
		{Type: "text", Template: "text.body", Width: "wide", Text: "bad"},
		{Type: "card", Template: "card.default", Width: "wide", Children: []ComposeNode{{Type: "text", Template: "text.body", Text: "bad"}}},
	} {
		if valid(bad) {
			t.Errorf("unsafe or misplaced page preset accepted: %+v", bad)
		}
	}
}
