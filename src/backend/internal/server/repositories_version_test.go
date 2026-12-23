package server

import (
	"nelvi/internal/narstore"
	"nelvi/internal/repository"
	"strings"
	"testing"
)

func TestRepositoryUpgradePolicy(t *testing.T) {
	entry := repository.Entry{ID: "org.example.a", Version: "1.0.0-rc.10.36", Kind: "app"}
	current := narstore.Installation{ID: entry.ID, Version: "1.0.0-rc.10.35", ArtifactKind: "app", Replaceable: true}
	if err := checkRepositoryUpgrade(entry, current, true); err != nil {
		t.Fatal(err)
	}
	if err := checkRepositoryUpgrade(entry, current, false); err != nil {
		t.Fatal(err)
	}
	current.Version = entry.Version
	if err := checkRepositoryUpgrade(entry, current, true); err == nil {
		t.Fatal("reinstallation of same version accepted")
	}
	current.Version = "1.0.0-rc.10.37"
	if err := checkRepositoryUpgrade(entry, current, true); err == nil {
		t.Fatal("downgrade accepted")
	}
	current.Version = "1.0.0"
	if err := checkRepositoryUpgrade(entry, current, true); err == nil {
		t.Fatal("release downgraded to prerelease")
	}
	current.Version = "1.0.0-rc.10.35"
	current.Replaceable = false
	if err := checkRepositoryUpgrade(entry, current, true); err == nil || !strings.Contains(err.Error(), "cannot be replaced") {
		t.Fatalf("locked install accepted: %v", err)
	}
	current.Replaceable = true
	current.ArtifactKind = "service"
	if err := checkRepositoryUpgrade(entry, current, true); err == nil {
		t.Fatal("kind collision accepted")
	}
}
