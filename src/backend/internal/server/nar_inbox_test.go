package server

import (
	"os"
	"path/filepath"
	"testing"

	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/store"
)

func makeInboxTestApp(t *testing.T) []byte {
	t.Helper()
	doc := nar.NewDocument(nar.FormatApp, "com.example.inbox-proof", "1.0.0", "Inbox Proof")
	doc.Resources = []nar.Resource{nar.NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	doc.App = &nar.AppSpec{Windows: []nar.WindowDefinition{{ID: "main", Title: "Inbox", UI: "ui.main", Initial: true}}}
	b, err := nar.Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestInboxRejectsTraversalAndSymlinks(t *testing.T) {
	root := t.TempDir()
	b := makeInboxTestApp(t)
	if err := os.WriteFile(filepath.Join(root, "good.napp"), b, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readInboxNAR(root, "../good.napp"); err == nil {
		t.Fatal("parent traversal permitted")
	}
	if _, err := readInboxNAR(root, "folder/good.napp"); err == nil {
		t.Fatal("nested path permitted")
	}
	if _, err := readInboxNAR(root, "bad.txt"); err == nil {
		t.Fatal("unknown package permitted")
	}
	if err := os.Symlink(filepath.Join(root, "good.napp"), filepath.Join(root, "linked.napp")); err == nil {
		if _, err := readInboxNAR(root, "linked.napp"); err == nil {
			t.Fatal("symlink permitted")
		}
	}
	if raw, err := readInboxNAR(root, "good.napp"); err != nil || string(raw) != string(b) {
		t.Fatalf("valid staging file refused: %v", err)
	}
}

func TestInboxRequiresExplicitApprovalAndHashPinning(t *testing.T) {
	repo := testStore(t)
	root := t.TempDir()
	s, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), NARInboxDir: root, EventReplayCapacity: 32}, repo)
	if err != nil {
		t.Fatal(err)
	}
	admin, ok := mustContextualUserRead(t, repo, mustListUsers(t, repo)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("missing admin")
	}
	file := "staged.napp"
	if err := os.WriteFile(filepath.Join(root, file), makeInboxTestApp(t), 0600); err != nil {
		t.Fatal(err)
	}
	res := dispatchNARTest(t, s, admin, "nar.inbox.list", map[string]any{})
	if !res.OK {
		t.Fatalf("list denied: %#v", res.Error)
	}
	if _, installed, err := s.narStore.Get("com.example.inbox-proof"); err != nil || installed {
		t.Fatalf("inbox activated package without approval: %v", err)
	}
	inspected := dispatchNARTest(t, s, admin, "nar.inbox.inspect", map[string]any{"fileName": file})
	if !inspected.OK {
		t.Fatalf("inspect denied: %#v", inspected.Error)
	}
	payload := inspected.Result.(map[string]any)
	if payload["canInstall"] != true {
		t.Fatalf("package unexpectedly blocked: %#v", payload)
	}
	wrong := dispatchNARTest(t, s, admin, "nar.inbox.install", map[string]any{"fileName": file, "expectedSha256": "0", "expectedCurrentSha256": ""})
	if wrong.OK {
		t.Fatal("incorrect hash accepted")
	}
	if _, installed, err := s.narStore.Get("com.example.inbox-proof"); err != nil || installed {
		t.Fatalf("bad hash installed: %v", err)
	}
	// A legitimate administrator must explicitly install the *inspected bytes*.
	raw, err := os.ReadFile(filepath.Join(root, file))
	if err != nil {
		t.Fatal(err)
	}
	preview, err := narstore.InspectArtifact(file, raw)
	if err != nil {
		t.Fatal(err)
	}
	valid := dispatchNARTest(t, s, admin, "nar.inbox.install", map[string]any{"fileName": file, "expectedSha256": preview.SHA256, "expectedCurrentSha256": ""})
	if !valid.OK {
		t.Fatalf("explicit install: %#v", valid.Error)
	}
	if _, installed, err := s.narStore.Get("com.example.inbox-proof"); err != nil || !installed {
		t.Fatalf("approved package missing: %v", err)
	}
	// No automatic replacement of managed system or distribution packages.
	blocked := dispatchNARTest(t, s, admin, "nar.inbox.install", map[string]any{"fileName": file, "expectedSha256": preview.SHA256, "expectedCurrentSha256": "bad"})
	if blocked.OK {
		t.Fatal("stale replacement pin accepted")
	}
}
