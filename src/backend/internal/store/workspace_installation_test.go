package store

import "context"

import (
	"testing"
)

func TestInstallationWorkspaceDomainIsRootOnlyAndAtomic(t *testing.T) {
	dir := t.TempDir()
	db, _, err := Open(dir, "", "")
	if err != nil {
		t.Fatal(err)
	}
	domain, err := db.EnsureInstallationWorkspaceDomain(context.Background(), "WORKSPACE.gneizieg.de:443")
	if err != nil {
		t.Fatal(err)
	}
	if domain.Hostname != "workspace.gneizieg.de" || domain.Status != "verified" || domain.AccessMode != "selected" || len(domain.AllowedOrganizationIDs) != 1 || domain.AllowedOrganizationIDs[0] != DefaultOrganizationID {
		t.Fatalf("unsafe initial domain: %+v", domain)
	}
	if allowed, err := db.WorkspaceDomainAllowsOrganization(context.Background(), domain, "org-foreign"); err != nil || allowed {
		t.Fatal("foreign tenant permitted")
	}
	if _, err := db.EnsureInstallationWorkspaceDomain(context.Background(), "other.gneizieg.de"); err == nil {
		t.Fatal("different installation host silently registered")
	}
	if !func() bool {
		required, err := db.SetupRequired(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return required
	}() {
		t.Fatal("install host created a user")
	}
	if _, err := db.CompleteInitialSetupForDomain(context.Background(), "admin", "Administrator", "LongSecurePassword123!", "", domain.Hostname); err == nil {
		t.Fatal("empty tenant permitted")
	}
	if !func() bool {
		required, err := db.SetupRequired(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return required
	}() || len(mustListOrganizationsRead(t, db)) != 1 {
		t.Fatal("invalid setup mutated state")
	}
	user, err := db.CompleteInitialSetupForDomain(context.Background(), "admin", "Administrator", "LongSecurePassword123!", "Gneizieg", domain.Hostname)
	if err != nil {
		t.Fatal(err)
	}
	if user.ID == "" || func() bool {
		required, err := db.SetupRequired(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return required
	}() {
		t.Fatal("first admin missing")
	}
	domains, err := db.ListWorkspaceDomains(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(domains) != 1 || len(domains[0].AllowedOrganizationIDs) != 2 {
		t.Fatalf("primary org not bound: %+v", domains)
	}
	orgs := mustListOrganizationsRead(t, db)
	if len(orgs) != 2 || orgs[0].Name != "Gneizieg" && orgs[1].Name != "Gneizieg" {
		t.Fatalf("primary org not created: %+v", orgs)
	}
	if _, err := db.CompleteInitialSetupForDomain(context.Background(), "root2", "Another", "LongSecurePassword123!", "Other", domain.Hostname); err == nil {
		t.Fatal("repeat setup succeeded")
	}
	if _, err := db.EnsureInstallationWorkspaceDomain(context.Background(), domain.Hostname); err != nil {
		t.Fatalf("restart host lost: %v", err)
	}
	db2, _, err := Open(dir, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got, ok, err := db2.WorkspaceDomainByHost(context.Background(), domain.Hostname); err != nil || !ok || len(got.AllowedOrganizationIDs) != 2 {
		t.Fatalf("install domain lost after restart: %+v %v", got, ok)
	}
}

func TestInstallationRootDomainGuard(t *testing.T) {
	db, _, err := Open(t.TempDir(), "admin", "LongSecurePassword123!")
	if err != nil {
		t.Fatal(err)
	}
	root, err := db.EnsureInstallationWorkspaceDomain(context.Background(), "workspace.gneizieg.de")
	if err != nil {
		t.Fatal(err)
	}
	if allowed, err := db.CanDisableLastRootDomain(context.Background(), root.ID, nil); err != nil || allowed {
		t.Fatal("last admin domain removable")
	}
	if allowed, err := db.CanDisableLastRootDomain(context.Background(), root.ID, &WorkspaceDomain{AccessMode: "selected", AllowedOrganizationIDs: []string{"tenant"}}); err != nil || allowed {
		t.Fatal("last admin login removable")
	}
	if allowed, err := db.CanDisableLastRootDomain(context.Background(), root.ID, &WorkspaceDomain{AccessMode: "selected", AllowedOrganizationIDs: []string{DefaultOrganizationID}}); err != nil || !allowed {
		t.Fatal("unchanged root domain refused")
	}
}
