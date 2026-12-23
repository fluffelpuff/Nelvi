package server

import (
	"testing"

	"nelvi/internal/narstore"
	"nelvi/internal/repository"
)

func TestRC1040RepositoryUpdateMatchingAndDeduplication(t *testing.T) {
	installed := []narstore.Installation{
		{ID: "org.test.alpha", ArtifactKind: "app", Version: "1.0.0", Replaceable: true},
		{ID: "org.test.locked", ArtifactKind: "app", Version: "1.0.0", Replaceable: false},
		{ID: "org.test.service", ArtifactKind: "service", Version: "1.0.0", Replaceable: true},
	}
	entries := []repository.Entry{
		{ID: "org.test.alpha", Kind: "app", Name: "Alpha", Version: "1.1.0", RepositoryID: "a"},
		{ID: "org.test.alpha", Kind: "app", Name: "Alpha", Version: "1.2.0", RepositoryID: "b"},
		{ID: "org.test.alpha", Kind: "app", Name: "Alpha", Version: "0.9.0", RepositoryID: "c"},
		{ID: "org.test.alpha", Kind: "service", Name: "Wrong kind", Version: "9.0.0", RepositoryID: "c"},
		{ID: "org.test.locked", Kind: "app", Name: "Locked", Version: "2.0.0", RepositoryID: "a"},
		{ID: "org.test.service", Kind: "service", Name: "Service", Version: "1.0.0", RepositoryID: "a"},
	}
	updates := repositoryUpdates(entries, installed)
	if len(updates) != 1 || updates[0].ID != "org.test.alpha" || updates[0].AvailableVersion != "1.2.0" || updates[0].RepositoryID != "b" {
		t.Fatalf("update matching failed: %+v", updates)
	}
}

func TestRC1040RepositorySyncStatusMethodRegistered(t *testing.T) {
	method, ok := coreMethod("repositories.sync-status")
	if !ok || !method.ReadOnly || !method.AppCallable || len(method.Permissions) != 1 || method.Permissions[0] != "nelvi.repositories.read" {
		t.Fatalf("sync-status method is not safely callable from the Store: %+v (found=%v)", method, ok)
	}
}
