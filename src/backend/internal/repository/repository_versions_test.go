package repository

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestRefreshVersionsLatestAndAtomicErrors(t *testing.T) {
	body := `{"schema":"nelvi.repository/v1","entries":[
      {"id":"org.example.app","name":"Example","version":"1.0.0-rc.10.9","kind":"app","artifactUrl":"https://example.org/v1.napp"},
      {"id":"org.example.app","name":"Example","version":"1.0.0-rc.10.36","kind":"app","artifactUrl":"https://example.org/v2.napp"},
      {"id":"org.example.other","name":"Other","version":"1.2.0","kind":"app","artifactUrl":"https://example.org/other.napp"}
    ]}`
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }))
	defer ts.Close()
	svc, err := New(filepath.Join(t.TempDir(), "repo"))
	if err != nil {
		t.Fatal(err)
	}
	svc.client = ts.Client()
	src, err := svc.Add("test", ts.URL+"/index.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Refresh(src.ID); err != nil {
		t.Fatal(err)
	}
	entries := svc.Catalog()
	if len(entries) != 2 {
		t.Fatalf("expected two unique IDs, got %+v", entries)
	}
	entry, ok := svc.Entry(src.ID, "org.example.app")
	if !ok || entry.Version != "1.0.0-rc.10.36" {
		t.Fatalf("latest selection: %+v", entry)
	}
	body = strings.Replace(body, `"version":"1.0.0-rc.10.36"`, `"version":"invalid"`, 1)
	if _, err := svc.Refresh(src.ID); err == nil {
		t.Fatal("invalid version accepted")
	}
	if entry, ok := svc.Entry(src.ID, "org.example.app"); !ok || entry.Version != "1.0.0-rc.10.36" {
		t.Fatal("failed refresh destroyed known-good cached catalog")
	}
	if _, err := New(filepath.Dir(svc.path)); err != nil {
		t.Fatal("catalog state cannot be reloaded")
	}
}

func TestDuplicateAndConflictingCatalogPackagesRejected(t *testing.T) {
	entries := []string{
		`{"id":"a","name":"A","version":"1.0.0","kind":"app","artifactUrl":"https://example.test/a.napp"}`,
		`{"id":"a","name":"A","version":"1.0.0","kind":"app","artifactUrl":"https://example.test/b.napp"}`,
	}
	body := `{"schema":"nelvi.repository/v1","entries":[` + strings.Join(entries, ",") + `]}`
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }))
	defer ts.Close()
	svc, _ := New(t.TempDir())
	svc.client = ts.Client()
	src, _ := svc.Add("test", ts.URL)
	if _, err := svc.Refresh(src.ID); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("duplicate accepted: %v", err)
	}
	body = strings.Replace(body, `"version":"1.0.0","kind":"app","artifactUrl":"https://example.test/b.napp"`, `"version":"2.0.0","kind":"service","artifactUrl":"https://example.test/b.napp"`, 1)
	if _, err := svc.Refresh(src.ID); err == nil || !strings.Contains(err.Error(), "multiple kinds") {
		t.Fatalf("conflicting package types accepted: %v", err)
	}
}

func TestArtifactSHA256Verification(t *testing.T) {
	payload := []byte("valid-content")
	hash := sha256.Sum256(payload)
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(payload) }))
	defer ts.Close()
	svc, _ := New(t.TempDir())
	svc.client = ts.Client()
	entry := Entry{ID: "app", ArtifactURL: ts.URL + "/app.napp", SHA256: hex.EncodeToString(hash[:])}
	name, got, err := svc.Download(entry)
	if err != nil || name != "app.napp" || string(got) != string(payload) {
		t.Fatalf("download=%s,%q,%v", name, got, err)
	}
	entry.SHA256 = strings.Repeat("0", 64)
	if _, _, err := svc.Download(entry); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("checksum mismatch accepted: %v", err)
	}
}
