package nar

import (
	"path/filepath"
	"testing"
)

func TestReferenceArtifactsDecode(t *testing.T) {
	root := filepath.Join("..", "..", "..", "examples", "nar")
	cases := []struct{ name, format string }{
		{"example-notes.napp", FormatApp},
		{"example-mail-sync.nservice", FormatService},
		{"example-echo.naddon", FormatAddon},
		{"example-product.nbundle", FormatBundle},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := ReadFile(filepath.Join(root, tc.name))
			if err != nil {
				t.Fatal(err)
			}
			if doc.Format != tc.format {
				t.Fatalf("format=%s want=%s", doc.Format, tc.format)
			}
		})
	}
}
