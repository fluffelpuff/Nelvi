package store

import (
	"context"
	"testing"
)

func TestRC12114WorkspaceDomainPersistenceAndDNS(t *testing.T) {
	dir := t.TempDir()
	db, _, err := Open(dir, "root", "LongSecurePassword123!")
	if err != nil {
		t.Fatal(err)
	}
	a, _ := db.CreateOrganization(context.Background(), "Gneizieg", "gneizieg")
	b, _ := db.CreateOrganization(context.Background(), "Partner", "partner")
	d, err := db.SaveWorkspaceDomain(context.Background(), WorkspaceDomain{Hostname: "Workspace.Gneizieg.De:443", OwnerOrganizationID: a.ID, AccessMode: "selected", AllowedOrganizationIDs: []string{a.ID}, BrandingOrganizationID: a.ID})
	if err != nil {
		t.Fatal(err)
	}
	if d.Status != "pending" || d.Hostname != "workspace.gneizieg.de" || d.VerificationToken == "" {
		t.Fatalf("unexpected pending domain %+v", d)
	}
	if _, ok, err := db.WorkspaceDomainByHost(context.Background(), d.Hostname); err != nil || ok {
		t.Fatal("unverified domain activated")
	}
	if _, err := db.VerifyWorkspaceDomain(context.Background(), d.ID, func(_ context.Context, host string) ([]string, error) { return []string{"wrong"}, nil }); err == nil {
		t.Fatal("wrong DNS TXT accepted")
	}
	d, err = db.VerifyWorkspaceDomain(context.Background(), d.ID, func(_ context.Context, host string) ([]string, error) {
		if host != "_nelvi-workspace.workspace.gneizieg.de" {
			t.Fatalf("wrong TXT target %s", host)
		}
		return []string{d.VerificationToken}, nil
	})
	if err != nil || d.Status != "verified" {
		t.Fatalf("verify: %+v %v", d, err)
	}
	if _, ok, err := db.WorkspaceDomainByHost(context.Background(), d.Hostname); err != nil || !ok {
		t.Fatal("domain not activated")
	}
	aAllowed, aErr := db.WorkspaceDomainAllowsOrganization(context.Background(), d, a.ID)
	bAllowed, bErr := db.WorkspaceDomainAllowsOrganization(context.Background(), d, b.ID)
	if aErr != nil || bErr != nil || !aAllowed || bAllowed {
		t.Fatal("selected org was not enforced")
	}
	if _, err := db.SaveWorkspaceDomain(context.Background(), WorkspaceDomain{Hostname: d.Hostname, OwnerOrganizationID: b.ID, AccessMode: "all"}); err != ErrWorkspaceDomainConflict {
		t.Fatalf("duplicate host: %v", err)
	}
	site, err := db.CreateComposeSite(context.Background(), a.ID, "Workspace Collision", "workspace-collision")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.BindComposeDomain(context.Background(), a.ID, site.ID, d.Hostname); err != ErrComposeConflict {
		t.Fatalf("Compose bound Workspace access host: %v", err)
	}
	db2, _, err := Open(dir, "root", "LongSecurePassword123!")
	if err != nil {
		t.Fatal(err)
	}
	restored, ok, err := db2.WorkspaceDomainByHost(context.Background(), "WORKSPACE.GNEIZIEG.DE")
	if err != nil {
		t.Fatal(err)
	}
	if !ok || restored.ID != d.ID || restored.VerificationToken != "" {
		t.Fatalf("durable verification lost: %+v", restored)
	}
	if _, err := db2.SaveWorkspaceDomain(context.Background(), WorkspaceDomain{ID: d.ID, Hostname: "different.gneizieg.de", OwnerOrganizationID: a.ID, AccessMode: "all"}); err == nil {
		t.Fatal("hostname replaced without DNS verification")
	}
}

func TestRC12114DelegationAncestorsAndDescendants(t *testing.T) {
	db, _, err := Open(t.TempDir(), "root", "LongSecurePassword123!")
	if err != nil {
		t.Fatal(err)
	}
	parent, _ := db.CreateOrganization(context.Background(), "Parent", "delegated-parent")
	child, _ := db.CreateOrganizationUnder(context.Background(), "Child", "delegated-child", parent.ID)
	grandchild, _ := db.CreateOrganizationUnder(context.Background(), "Grandchild", "delegated-grandchild", child.ID)
	_, err = db.SetWorkspaceDomainDelegation(context.Background(), WorkspaceDomainDelegation{OrganizationID: child.ID, Manage: true, AllowExternalOrganizations: true})
	if err != nil {
		t.Fatal(err)
	}
	if grant, err := db.DomainDelegationEffective(context.Background(), child.ID); err != nil || grant.Manage {
		t.Fatal("child active without parent delegation")
	}
	_, err = db.SetWorkspaceDomainDelegation(context.Background(), WorkspaceDomainDelegation{OrganizationID: parent.ID, Manage: true, AllowExternalOrganizations: false})
	if err != nil {
		t.Fatal(err)
	}
	effective, err := db.DomainDelegationEffective(context.Background(), child.ID)
	if err != nil || !effective.Manage || effective.AllowExternalOrganizations {
		t.Fatalf("parent external limit bypass: %+v", effective)
	}
	if grant, err := db.DomainDelegationEffective(context.Background(), grandchild.ID); err != nil || grant.Manage {
		t.Fatal("grandchild got automatic delegation")
	}
	_, err = db.SetWorkspaceDomainDelegation(context.Background(), WorkspaceDomainDelegation{OrganizationID: grandchild.ID, Manage: true})
	if err != nil {
		t.Fatal(err)
	}
	if grant, err := db.DomainDelegationEffective(context.Background(), grandchild.ID); err != nil || !grant.Manage {
		t.Fatalf("grandchild delegation not effective: %v", err)
	}
	_, err = db.SetWorkspaceDomainDelegation(context.Background(), WorkspaceDomainDelegation{OrganizationID: parent.ID, Manage: false})
	if err != nil {
		t.Fatal(err)
	}
	childGrant, childErr := db.DomainDelegationEffective(context.Background(), child.ID)
	grandchildGrant, grandchildErr := db.DomainDelegationEffective(context.Background(), grandchild.ID)
	if childErr != nil || grandchildErr != nil || childGrant.Manage || grandchildGrant.Manage {
		t.Fatal("revoked parent did not revoke subtree")
	}
	if _, err := db.SetWorkspaceDomainDelegation(context.Background(), WorkspaceDomainDelegation{OrganizationID: DefaultOrganizationID, Manage: true}); err == nil {
		t.Fatal("root delegation should not be mutable")
	}
}
