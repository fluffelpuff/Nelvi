package store

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestComposeEntityCollectionStrictScopedDefinition(t *testing.T) {
	valid := `{"version":3,"nodes":[{"type":"section","template":"section.default","children":[{"type":"app","template":"app.inline","appId":"example.blog","display":"inline","entityCollection":{"entityType":"example.blog.article","title":"Artikel","titleField":"title","summaryField":"summary","layout":"cards","limit":12}}]}]}`
	doc, err := parseComposeDocument(json.RawMessage(valid))
	if err != nil || doc.Nodes[0].Children[0].EntityCollection == nil {
		t.Fatalf("valid collection rejected: %v", err)
	}
	original := doc.Nodes[0].Children[0].EntityCollection
	cloned := cloneComposeDocument(&ComposeDocument{Nodes: doc.Nodes}).Nodes
	cloned[0].Children[0].EntityCollection.Title = "Mutated"
	if original.Title != "Artikel" {
		t.Fatal("published collection aliases mutable editor input")
	}
	publicComposeNodes(doc.Nodes)
	b := doc.Nodes[0].Children[0]
	if b.AppID != "" || b.EntityCollection == nil || b.EntityCollection.EntityType != "example.blog.article" {
		t.Fatal("unsafe projection or collection metadata removed")
	}
	cases := map[string]string{
		"collection outside app": `{"version":3,"nodes":[{"type":"text","template":"text.body","text":"hi","entityCollection":{"entityType":"example.blog.article","title":"Articles","titleField":"title","layout":"list","limit":10}}]}`,
		"nested accessor":        `{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"example.blog","display":"inline","entityCollection":{"entityType":"example.blog.article","title":"Articles","titleField":"profile.name","layout":"list","limit":10}}]}`,
		"owner reference":        `{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"example.blog","display":"inline","entityCollection":{"entityType":"example.blog.article","title":"Articles","titleField":"visitorOwnerId","layout":"list","limit":10}}]}`,
		"prototype":              `{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"example.blog","display":"inline","entityCollection":{"entityType":"example.blog.article","title":"Articles","titleField":"constructor","layout":"list","limit":10}}]}`,
		"same field":             `{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"example.blog","display":"inline","entityCollection":{"entityType":"example.blog.article","title":"Articles","titleField":"title","summaryField":"title","layout":"list","limit":10}}]}`,
		"unknown code":           `{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"example.blog","display":"inline","entityCollection":{"entityType":"example.blog.article","title":"Articles","titleField":"title","layout":"list","limit":10,"expression":"alert(1)"}}]}`,
		"unbounded":              `{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"example.blog","display":"inline","entityCollection":{"entityType":"example.blog.article","title":"Articles","titleField":"title","layout":"list","limit":99999}}]}`,
		"missing limit":          `{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"example.blog","display":"inline","entityCollection":{"entityType":"example.blog.article","title":"Articles","titleField":"title","layout":"list"}}]}`,
		"wrong layout":           `{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"example.blog","display":"inline","entityCollection":{"entityType":"example.blog.article","title":"Articles","titleField":"title","layout":"script","limit":10}}]}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := parseComposeDocument(json.RawMessage(raw)); err == nil {
				t.Fatal("invalid collection accepted")
			}
		})
	}
}

// These properties are purely declarative. The Core query and entities.get
// paths enforce schema permissions, visitor ownership and app grants separately.
func TestComposeEntityCollectionQueryAndRelationDefinitions(t *testing.T) {
	base := `{"entityType":"example.blog.article","title":"Artikel","titleField":"title","layout":"cards","limit":12,%s}`
	cases := []struct {
		name, extra string
		valid       bool
	}{
		{"bounded filter sort relation", `"filterField":"status","filterValue":"published","sortField":"title","sortDirection":"desc","relationType":"example.blog.author","relationField":"authorId","relationTitleField":"name"`, true},
		{"filter without value", `"filterField":"status"`, false},
		{"value without filter", `"filterValue":"published"`, false},
		{"owner filter", `"filterField":"visitorOwnerId","filterValue":"foreign"`, false},
		{"malicious filter", `"filterField":"title","filterValue":"x\nInjected"`, false},
		{"sort prototype", `"sortField":"constructor"`, false},
		{"direction without sort", `"sortDirection":"desc"`, false},
		{"invalid direction", `"sortField":"title","sortDirection":"random"`, false},
		{"missing relation key", `"relationType":"example.blog.author"`, false},
		{"nested relation field", `"relationType":"example.blog.author","relationField":"parent.id","relationTitleField":"name"`, false},
		{"foreign owner relation", `"relationType":"example.blog.author","relationField":"visitorAppId","relationTitleField":"name"`, false},
		{"unknown executable property", `"action":"eval"`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload := `{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"example.blog","display":"inline","entityCollection":` + fmt.Sprintf(base, tc.extra) + `}]}`
			doc, err := parseComposeDocument(json.RawMessage(payload))
			if tc.valid && err != nil {
				t.Fatalf("valid metadata rejected: %v", err)
			}
			if !tc.valid && err == nil {
				t.Fatalf("invalid metadata accepted: %#v", doc)
			}
			if tc.valid {
				v := doc.Nodes[0].EntityCollection
				if v.RelationType != "example.blog.author" || v.FilterValue != "published" || v.SortDirection != "desc" {
					t.Fatalf("metadata changed: %#v", v)
				}
			}
		})
	}
}
