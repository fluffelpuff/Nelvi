package store

import "context"

import "testing"

func TestPrimaryOrganizationProvisionedBeforeAdministrator(t *testing.T) {
	db, _, err := Open(t.TempDir(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.EnsureInstallationWorkspaceDomain(context.Background(), "workspace.example.test"); err != nil {
		t.Fatal(err)
	}
	if err := db.EnsurePrimaryInstallationOrganization(context.Background(), "workspace.example.test", "Example Org"); err != nil {
		t.Fatal(err)
	}
	if !func() bool {
		required, err := db.SetupRequired(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return required
	}() {
		t.Fatal("installation must not create administrator")
	}
	if len(mustListOrganizationsRead(t, db)) != 2 {
		t.Fatal("primary org not created")
	}
	if err := db.EnsurePrimaryInstallationOrganization(context.Background(), "workspace.example.test", "Example Org"); err != nil {
		t.Fatal(err)
	}
	if len(mustListOrganizationsRead(t, db)) != 2 {
		t.Fatal("duplicate primary org")
	}
	if _, err := db.CompleteInitialSetupForDomain(context.Background(), "admin", "Administrator", "LongSecurePassword123!", "Example Org", "workspace.example.test"); err != nil {
		t.Fatal(err)
	}
	if func() bool {
		required, err := db.SetupRequired(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return required
	}() || len(mustListOrganizationsRead(t, db)) != 2 {
		t.Fatal("admin setup replaced primary org")
	}
}
