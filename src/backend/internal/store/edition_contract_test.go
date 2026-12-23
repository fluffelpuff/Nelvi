package store

import (
	"context"
	"errors"
	"nelvi/internal/buildinfo"
	"testing"
)

func TestEditionDeploymentPreservesIdentityAndEnforcesOrganizationLimit(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, _, err := Open(dir, "admin", "AdminPassword123!", InstallationOptions{Edition: EditionBasic, PrimaryOrganization: "Basic organization"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := db.CreateUser(ctx, "member", "Member", "user", "MemberPassword123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateOrganization(ctx, "Second", "second"); !errors.Is(err, ErrBasicOrganizationLimit) {
		t.Fatalf("Basic admitted another organization: %v", err)
	}
	if _, _, err := Open(dir, "", "", InstallationOptions{Edition: EditionEnterprise, DomainIndependentAdmin: true}); err == nil {
		t.Fatal("edition changed without host apply")
	}
	apply := func(db *Store, id, source, target string) *Store {
		t.Helper()
		plan := EditionDeployment{OperationID: id, Source: source, Target: target, Artifact: buildinfo.Version}
		if err := db.BeginEditionDeployment(ctx, plan); err != nil {
			t.Fatal(err)
		}
		if err := db.CompleteEditionDeployment(ctx, id, plan.Artifact, target == EditionEnterprise); err == nil {
			t.Fatal("verified unapplied target")
		}
		if target == EditionBasic {
			if _, err := db.CreateOrganization(ctx, "Racing organization", "racing"); !errors.Is(err, ErrBasicOrganizationLimit) {
				t.Fatalf("downgrade fence failed: %v", err)
			}
		}
		next, _, err := Open(dir, "", "", InstallationOptions{Edition: target, DomainIndependentAdmin: target == EditionEnterprise, DeploymentArtifact: plan.Artifact})
		if err != nil {
			t.Fatal(err)
		}
		if err := next.CompleteEditionDeployment(ctx, "wrong-operation", plan.Artifact, target == EditionEnterprise); err == nil {
			t.Fatal("foreign operation accepted")
		}
		if err := next.CompleteEditionDeployment(ctx, id, plan.Artifact, target == EditionEnterprise); err != nil {
			t.Fatal(err)
		}
		state, err := next.EditionState(ctx)
		if err != nil || state.Edition != target || state.Deployment != nil {
			t.Fatalf("edition commit: %+v %v", state, err)
		}
		preserved, ok, err := next.Authenticate(ctx, "member", "MemberPassword123!")
		if err != nil || !ok || preserved.ID != user.ID {
			t.Fatalf("identity not preserved: %+v %v", preserved, err)
		}
		return next
	}
	db = apply(db, "12345678-1234-4234-8234-123456789ab1", EditionBasic, EditionEnterprise)
	extra, err := db.CreateOrganization(ctx, "Second", "second")
	if err != nil {
		t.Fatal(err)
	}
	plan := EditionDeployment{OperationID: "12345678-1234-4234-8234-123456789ab2", Source: EditionEnterprise, Target: EditionBasic, Artifact: buildinfo.Version}
	if err := db.BeginEditionDeployment(ctx, plan); !errors.Is(err, ErrBasicOrganizationLimit) {
		t.Fatalf("multi-organization downgrade accepted: %v", err)
	}
	if _, err := db.UpdateOrganization(ctx, extra.ID, extra.Name, false); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteOrganization(ctx, extra.ID); err != nil {
		t.Fatal(err)
	}
	db = apply(db, "12345678-1234-4234-8234-123456789ab3", EditionEnterprise, EditionBasic)
	if _, err := db.CreateOrganization(ctx, "Second", "second"); !errors.Is(err, ErrBasicOrganizationLimit) {
		t.Fatalf("Basic limit lost after transition: %v", err)
	}
}
