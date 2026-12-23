package repository

import (
	"path/filepath"
	"testing"
)

func TestDefaultRepositoryAndSourceLifecycle(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "repo"))
	if err != nil {
		t.Fatal(err)
	}
	sources := s.Sources()
	if len(sources) != 1 || sources[0].ID != "nelvi-default" || !sources[0].Builtin {
		t.Fatalf("unexpected default source: %#v", sources)
	}
	added, err := s.Add("Example", "https://example.invalid/index.json")
	if err != nil {
		t.Fatal(err)
	}
	if added.Provider != "http-index" {
		t.Fatalf("provider=%s", added.Provider)
	}
	if err := s.Remove(added.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove("nelvi-default"); err == nil {
		t.Fatal("builtin source must not be removable")
	}
}
func TestRejectsNonHTTPSRepository(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "repo"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Add("bad", "http://example.test/index.json"); err == nil {
		t.Fatal("expected HTTPS validation error")
	}
}
