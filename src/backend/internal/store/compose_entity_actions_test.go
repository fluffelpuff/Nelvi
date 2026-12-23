package store

import "testing"

func TestComposeEntityActionValidationAndClone(t *testing.T) {
	base := ComposeEntityCollection{EntityType: "example.blog.article", Title: "Artikel", TitleField: "title", Layout: "cards", Limit: 12, DetailAction: &ComposeEntityAction{Label: "Freigeben", Field: "status", Value: "published"}, AllowDelete: true}
	if !validComposeEntityCollection(&base) {
		t.Fatal("valid action rejected")
	}
	copy := cloneComposeDocument(&ComposeDocument{Nodes: []ComposeNode{{Type: "app", Template: "app.inline", AppID: "example.blog", Display: "inline", EntityCollection: &base}}}).Nodes
	copy[0].EntityCollection.DetailAction.Value = "draft"
	if base.DetailAction.Value != "published" {
		t.Fatal("nested action aliased")
	}
	for _, bad := range []ComposeEntityAction{
		{Label: "bad", Field: "visitorOwnerId", Value: "hacked"},
		{Label: "bad", Field: "constructor", Value: "hacked"},
		{Label: "bad", Field: "status", Value: ""},
		{Label: "bad\n", Field: "status", Value: "ok"},
		{Label: "ok", Field: "status", Value: "bad\x00"},
	} {
		v := base
		v.DetailAction = &bad
		if validComposeEntityCollection(&v) {
			t.Fatalf("unsafe action accepted: %+v", bad)
		}
	}
}
