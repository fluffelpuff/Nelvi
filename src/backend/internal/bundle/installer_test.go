package bundle

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func makeTestBundle(t *testing.T, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := map[string]string{
		"nelvi-bundle.json": `{"manifestVersion":"nelvi.bundle/1","id":"example.notes","name":"Notes","version":"` + version + `","requires":{"coreModel":"1","protocol":"nelvi/1"},"permissions":[{"id":"example.notes.read","label":"Read"}]}`,
	}
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func uploadBundle(t *testing.T, m *Manager, raw []byte) Review {
	t.Helper()
	sum := sha256.Sum256(raw)
	u, err := m.StartUpload("notes.nelvi", int64(len(raw)), hex.EncodeToString(sum[:]))
	if err != nil {
		t.Fatal(err)
	}
	for off := 0; off < len(raw); {
		end := off + uploadChunkSize
		if end > len(raw) {
			end = len(raw)
		}
		next, err := m.WriteChunk(u.ID, int64(off), base64.StdEncoding.EncodeToString(raw[off:end]))
		if err != nil {
			t.Fatal(err)
		}
		off = int(next)
	}
	review, err := m.FinishUpload(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	return review
}

func TestInstallerLifecycle(t *testing.T) {
	root := t.TempDir()
	data := t.TempDir()
	m, err := NewManager(root, data)
	if err != nil {
		t.Fatal(err)
	}
	review := uploadBundle(t, m, makeTestBundle(t, "1.0.0"))
	if review.Manifest.ID != "example.notes" || review.Signed {
		t.Fatalf("unexpected review: %+v", review)
	}
	candidate, err := m.CandidateManifests("notes-prod", review.StageID)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidate.Manifests) != 1 {
		t.Fatalf("expected one candidate, got %d", len(candidate.Manifests))
	}
	inst, err := m.Install(context.Background(), review.StageID, "notes-prod")
	if err != nil {
		t.Fatal(err)
	}
	if !inst.Enabled || inst.CurrentVersion != "1.0.0" {
		t.Fatalf("unexpected installation %+v", inst)
	}
	if !m.BlobReferenced(review.ArchiveHash) || inst.PackageBlobs["1.0.0"] != review.ArchiveHash {
		t.Fatalf("installed package blob not retained: %+v", inst.PackageBlobs)
	}
	active, err := m.ActiveManifests()
	if err != nil {
		t.Fatal(err)
	}
	if len(active.Manifests) != 1 {
		t.Fatalf("expected one active bundle")
	}
	review2 := uploadBundle(t, m, makeTestBundle(t, "1.1.0"))
	if review2.Existing == nil || review2.Existing.ID != "notes-prod" {
		t.Fatalf("update did not detect existing install")
	}
	if _, err := m.Install(context.Background(), review2.StageID, "notes-prod"); err != nil {
		t.Fatal(err)
	}
	list, err := m.List()
	if err != nil {
		t.Fatal(err)
	}
	if list[0].PreviousVersion != "1.0.0" || list[0].CurrentVersion != "1.1.0" {
		t.Fatalf("update state wrong: %+v", list[0])
	}
	if !m.BlobReferenced(review.ArchiveHash) || !m.BlobReferenced(review2.ArchiveHash) {
		t.Fatal("bundle version package blobs were not retained")
	}
	if _, err := m.Rollback(context.Background(), "notes-prod"); err != nil {
		t.Fatal(err)
	}
	list, _ = m.List()
	if list[0].CurrentVersion != "1.0.0" {
		t.Fatalf("rollback failed")
	}
	if _, err := m.SetEnabled(context.Background(), "notes-prod", false); err != nil {
		t.Fatal(err)
	}
	active, _ = m.ActiveManifests()
	if len(active.Manifests) != 0 {
		t.Fatalf("disabled bundle still active")
	}
	if _, err := m.Uninstall(context.Background(), "notes-prod", true); err != nil {
		t.Fatal(err)
	}
	if m.BlobReferenced(review.ArchiveHash) || m.BlobReferenced(review2.ArchiveHash) {
		t.Fatal("uninstalled bundle still retains package blob")
	}
	if _, err := os.Stat(filepath.Join(root, "notes-prod")); !os.IsNotExist(err) {
		t.Fatalf("files not removed")
	}
}

func TestArchiveTraversalRejected(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("../escape.txt")
	_, _ = w.Write([]byte("x"))
	_ = zw.Close()
	m, err := NewManager(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	u, err := m.StartUpload("evil.nelvi", int64(buf.Len()), hex.EncodeToString(sum[:]))
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.WriteChunk(u.ID, 0, base64.StdEncoding.EncodeToString(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.FinishUpload(u.ID); err == nil {
		t.Fatal("expected traversal bundle to be rejected")
	}
}

func TestPrepareFileUsesInstallerValidationPath(t *testing.T) {
	m, err := NewManager(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	raw := makeTestBundle(t, "1.0.0")
	sum := sha256.Sum256(raw)
	review, err := m.PrepareFile("notes.nelvi", bytes.NewReader(raw), int64(len(raw)), hex.EncodeToString(sum[:]))
	if err != nil {
		t.Fatal(err)
	}
	if review.Manifest.ID != "example.notes" || review.StageID == "" {
		t.Fatalf("unexpected review: %+v", review)
	}
	if _, err := m.PrepareFile("notes.zip", bytes.NewReader(raw), int64(len(raw)), hex.EncodeToString(sum[:])); err == nil {
		t.Fatal("non-.nelvi package accepted")
	}
}
