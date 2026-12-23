package repository

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestRC1040AutoRefreshAndFailureRetainsLastKnownGoodCatalog(t *testing.T) {
	content := `{"schema":"nelvi.repository/v1","entries":[{"id":"org.example.notes","kind":"app","name":"Notes","version":"1.2.0","artifactUrl":"https://downloads.example.test/notes.napp"}]}`
	code := http.StatusOK
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		if code == http.StatusOK {
			_, _ = w.Write([]byte(content))
		}
	}))
	defer ts.Close()
	s, err := New(filepath.Join(t.TempDir(), "repos"))
	if err != nil {
		t.Fatal(err)
	}
	s.client = ts.Client()
	source, err := s.Add("Example", ts.URL+"/index.json")
	if err != nil {
		t.Fatal(err)
	}
	updated, err := s.RefreshContext(context.Background(), source.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.LastAttempt == "" || updated.LastRefresh == "" || updated.Error != "" {
		t.Fatalf("bad successful source status: %+v", updated)
	}
	if entries := s.Catalog(); len(entries) != 1 || entries[0].Version != "1.2.0" {
		t.Fatalf("initial catalog=%+v", entries)
	}
	code = http.StatusServiceUnavailable
	failed, err := s.RefreshContext(context.Background(), source.ID)
	if err == nil || !strings.Contains(failed.Error, "503") || failed.LastAttempt == "" {
		t.Fatalf("error not recorded: %+v, %v", failed, err)
	}
	if entries := s.Catalog(); len(entries) != 1 || entries[0].Version != "1.2.0" {
		t.Fatalf("failed refresh erased catalog: %+v", entries)
	}
	recovered, err := s.RefreshContext(context.Background(), "missing")
	if err == nil || !strings.Contains(err.Error(), "not found") || recovered.ID != "" {
		t.Fatalf("missing source: %+v %v", recovered, err)
	}
}

func TestRC1040RefreshCancellation(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer ts.Close()
	s, err := New(filepath.Join(t.TempDir(), "repos"))
	if err != nil {
		t.Fatal(err)
	}
	s.client = ts.Client()
	src, err := s.Add("Example", ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = s.RefreshContext(ctx, src.ID)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
