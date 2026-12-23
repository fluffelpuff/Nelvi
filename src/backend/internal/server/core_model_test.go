package server

import "context"

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nelvi/internal/config"
	"nelvi/internal/store"
)

func testStore(t *testing.T) *store.Store {
	t.Helper()
	s, _, err := store.Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	return s
}

func TestServerRejectsPersistedUnregisteredEntityType(t *testing.T) {
	s := testStore(t)
	if _, err := s.CreateEntity(context.Background(), "example.removed.item", map[string]any{"name": "orphan"}); err != nil {
		t.Fatalf("create entity: %v", err)
	}
	bundleDir := t.TempDir()
	if _, err := newTestServer(t, config.Config{BundleDir: bundleDir, EventReplayCapacity: 32}, s); err == nil || !strings.Contains(err.Error(), "is not registered") {
		t.Fatalf("expected unregistered entity startup rejection, got %v", err)
	}
}

func TestServerRejectsPersistedEntityThatViolatesActiveSchema(t *testing.T) {
	s := testStore(t)
	if _, err := s.CreateEntity(context.Background(), "example.test.item", map[string]any{"title": ""}); err != nil {
		t.Fatalf("create entity: %v", err)
	}
	bundleDir := t.TempDir()
	manifestDir := filepath.Join(bundleDir, "test")
	if err := os.MkdirAll(manifestDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{
  "manifestVersion":"nelvi.bundle/1",
  "id":"example.test",
  "name":"Test",
  "version":"1.0.0",
  "requires":{"coreModel":"1","protocol":"nelvi/1"},
  "permissions":[
    {"id":"example.test.read","label":"Read"},
    {"id":"example.test.write","label":"Write"}
  ],
  "entities":[{
    "id":"example.test.item",
    "version":"1.0.0",
    "label":"Item",
    "pluralLabel":"Items",
    "displayField":"title",
    "permissions":{"read":"example.test.read","create":"example.test.write","update":"example.test.write","delete":"example.test.write"},
    "fields":[{"id":"title","label":"Title","type":"string","required":true,"constraints":{"minLength":1}}]
  }]
}`
	if err := os.WriteFile(filepath.Join(manifestDir, "nelvi-bundle.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newTestServer(t, config.Config{BundleDir: bundleDir, EventReplayCapacity: 32}, s); err == nil || !strings.Contains(err.Error(), "violates active schema") {
		t.Fatalf("expected schema startup rejection, got %v", err)
	}
}

func TestServerAcceptsPersistedEntityThatMatchesActiveSchema(t *testing.T) {
	s := testStore(t)
	if _, err := s.CreateEntity(context.Background(), "example.test.item", map[string]any{"title": "Valid"}); err != nil {
		t.Fatalf("create entity: %v", err)
	}
	bundleDir := t.TempDir()
	manifestDir := filepath.Join(bundleDir, "test")
	if err := os.MkdirAll(manifestDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{
  "manifestVersion":"nelvi.bundle/1",
  "id":"example.test",
  "name":"Test",
  "version":"1.0.0",
  "requires":{"coreModel":"1","protocol":"nelvi/1"},
  "permissions":[
    {"id":"example.test.read","label":"Read"},
    {"id":"example.test.write","label":"Write"}
  ],
  "entities":[{
    "id":"example.test.item",
    "version":"1.0.0",
    "label":"Item",
    "pluralLabel":"Items",
    "displayField":"title",
    "permissions":{"read":"example.test.read","create":"example.test.write","update":"example.test.write","delete":"example.test.write"},
    "fields":[{"id":"title","label":"Title","type":"string","required":true,"constraints":{"minLength":1}}]
  }]
}`
	if err := os.WriteFile(filepath.Join(manifestDir, "nelvi-bundle.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newTestServer(t, config.Config{BundleDir: bundleDir, EventReplayCapacity: 32}, s); err != nil {
		t.Fatalf("expected valid startup, got %v", err)
	}
}
