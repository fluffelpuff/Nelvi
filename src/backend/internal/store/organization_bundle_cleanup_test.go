package store

import (
	"context"
	"testing"
)

func TestUnassignAllOrganizationBundlesByInstallationDoesNotReviveGrants(t *testing.T) {
	dir := t.TempDir()
	s, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.CreateOrganization(context.Background(), "Clean A", "clean-a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.CreateOrganization(context.Background(), "Clean B", "clean-b")
	if err != nil {
		t.Fatal(err)
	}
	for _, org := range []string{a.ID, b.ID} {
		if _, err := s.AssignOrganizationBundle(context.Background(), org, "removed.napp", "removed.napp", true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = s.AssignOrganizationBundle(context.Background(), b.ID, "kept.napp", "kept.napp", true); err != nil {
		t.Fatal(err)
	}
	removed, err := s.UnassignAllOrganizationBundlesByInstallation(context.Background(), "removed.napp")
	if err != nil || removed != 2 {
		t.Fatalf("removed=%d err=%v", removed, err)
	}
	if removed, err = s.UnassignAllOrganizationBundlesByInstallation(context.Background(), "removed.napp"); err != nil || removed != 0 {
		t.Fatalf("retry removed=%d err=%v", removed, err)
	}
	reopened, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	for _, org := range []string{a.ID, b.ID} {
		if mustOrganizationBundleAllowedRead(t, reopened, org, "removed.napp") {
			t.Fatalf("obsolete grant survived in %s", org)
		}
	}
	if !mustOrganizationBundleAllowedRead(t, reopened, b.ID, "kept.napp") {
		t.Fatal("unrelated grant removed")
	}
	if _, err := reopened.AssignOrganizationBundle(context.Background(), a.ID, "removed.napp", "removed.napp", true); err != nil {
		t.Fatal(err)
	}
	if !mustOrganizationBundleAllowedRead(t, reopened, a.ID, "removed.napp") || mustOrganizationBundleAllowedRead(t, reopened, b.ID, "removed.napp") {
		t.Fatal("reinstallation silently revived other organization's grant")
	}
}
