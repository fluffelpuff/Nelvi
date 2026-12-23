package server

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"nelvi/internal/coreapps"
	"nelvi/internal/nar"
	"nelvi/internal/narsource"
)

// This is an Admin Center package/API regression check, not a substitute for
// the mandatory Workspace initialization test.
func TestAdminCenterStartupPackageContract(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	source := filepath.Join(root, "apps", "admin-center")
	raw, err := coreapps.Artifact("nelvi.admin-center")
	if err != nil {
		t.Fatal(err)
	}
	rebuilt, _, err := narsource.BuildAppBytes(source)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, rebuilt) {
		t.Fatal("embedded Admin Center differs from the canonical source build")
	}
	for _, distribution := range []string{"nelvi", "nelvi-minimal", "nelvi-phase6-smoke"} {
		other, err := os.ReadFile(filepath.Join(root, "distributions", distribution, "artifacts", "nelvi.admin-center.napp"))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(raw, other) {
			t.Fatalf("Admin Center differs in %s", distribution)
		}
	}
	doc, err := nar.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if doc.App == nil || doc.ID != "nelvi.admin-center" {
		t.Fatal("wrong app identity")
	}
	initial := 0
	for _, window := range doc.App.Windows {
		if !window.Initial {
			continue
		}
		initial++
		program, ok := doc.Resource(window.UI)
		if !ok || program.Type != nar.ResourceTypeNexa || len(program.Content) == 0 {
			t.Fatal("missing initial Nexa program")
		}
	}
	if initial != 1 {
		t.Fatalf("expected one initial window, got %d", initial)
	}
}
