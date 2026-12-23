package server

import (
	"context"
	"testing"

	secretservice "nelvi/internal/secrets"
	"nelvi/internal/serviceruntime"
	"nelvi/internal/store"
)

func TestPlatformRootAdminCanManageServiceInstancesAcrossOrganizations(t *testing.T) {
	srv, db, defaultInstance := installServiceConfigFixture(t)
	baseAdmin := mustListUsers(t, db)[0]
	admin, ok := mustContextualUserRead(t, db, baseAdmin.ID, store.DefaultOrganizationID)
	if !ok || !platformRootAdmin(admin) {
		t.Fatal("fixture did not produce a platform-root administrator")
	}
	orgA, err := db.CreateOrganization(context.Background(), "Service tenant A", "service-tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	orgB, err := db.CreateOrganization(context.Background(), "Service tenant B", "service-tenant-b")
	if err != nil {
		t.Fatal(err)
	}
	group, err := db.CreateOrganizationGroup(context.Background(), orgA.ID, "Service readers", "Read service state", []string{"nelvi.background.read"})
	if err != nil {
		t.Fatal(err)
	}
	tenant, err := db.CreateUserInOrganization(context.Background(), "service-tenant-user", "Tenant user", "user", "TenantPass123!", nil, orgA.ID, "admin", []string{group.ID})
	if err != nil {
		t.Fatal(err)
	}
	tenant, ok = mustContextualUserRead(t, db, tenant.ID, orgA.ID)
	if !ok {
		t.Fatal("tenant context missing")
	}

	if _, denied := srv.serviceOrganizationTarget(context.Background(), tenant, orgB.ID, false); denied == nil {
		t.Fatal("organization administrator crossed into a sibling organization")
	}
	if target, denied := srv.serviceOrganizationTarget(context.Background(), admin, orgB.ID, true); denied != nil || target != orgB.ID {
		t.Fatalf("platform root administrator could not target another organization: target=%q denied=%v", target, denied)
	}

	installation, exists, err := srv.narStore.Get(defaultInstance.BundleID)
	if err != nil || !exists {
		t.Fatalf("service bundle installation missing: exists=%v err=%v", exists, err)
	}
	if _, err := db.AssignOrganizationBundle(context.Background(), orgB.ID, installation.ID, installation.BundleID, true); err != nil {
		t.Fatal(err)
	}
	started := dispatchAuthenticatedIdentityTest(t, srv, db, admin, "nar.services.start", map[string]any{
		"serviceId": defaultInstance.ServiceID, "organizationId": orgB.ID,
	})
	if !started.OK {
		t.Fatalf("platform root admin could not start service for another organization: %+v", started.Error)
	}
	instance, ok := started.Result.(serviceruntime.Instance)
	if !ok || instance.OrganizationID != orgB.ID {
		t.Fatalf("service started in the wrong organization: %#v", started.Result)
	}
	config := dispatchAuthenticatedIdentityTest(t, srv, db, admin, "nar.services.config.get", map[string]any{"id": instance.ID})
	if !config.OK {
		t.Fatalf("platform root admin could not read cross-organization service configuration: %+v", config.Error)
	}
	created, err := srv.secrets.Create(context.Background(), secretservice.CreateInput{Name: "Tenant SMTP password", Scope: store.SecretScopeOrganization, Value: "tenant-secret-value"}, store.SecretAuditContext{OrganizationID: orgB.ID})
	if err != nil {
		t.Fatal(err)
	}
	bound := dispatchAuthenticatedIdentityTest(t, srv, db, admin, "nar.services.secrets.bind", map[string]any{"id": instance.ID, "alias": "smtp.password", "secretId": created.ID})
	if !bound.OK {
		t.Fatalf("platform root admin could not bind a secret for another organization: %+v", bound.Error)
	}
	if _, found := mustServiceInstanceRead(t, srv, tenant, instance.ID); found {
		t.Fatal("tenant administrator could inspect a sibling organization's service instance")
	}
	if _, found := mustServiceInstanceRead(t, srv, admin, instance.ID); !found {
		t.Fatal("platform root administrator could not inspect the cross-organization service instance")
	}
	for _, item := range mustServiceStatusRead(t, srv, admin).Instances {
		if item.ID == instance.ID {
			return
		}
	}
	t.Fatal("platform root administrator's service inventory omitted the cross-organization instance")
}

func TestPlatformRootAdminCanListOrganizationSecretsForServiceBinding(t *testing.T) {
	srv, db, _ := installServiceConfigFixture(t)
	admin := mustListUsers(t, db)[0]
	orgA, err := db.CreateOrganization(context.Background(), "Secret tenant A", "secret-tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	orgB, err := db.CreateOrganization(context.Background(), "Secret tenant B", "secret-tenant-b")
	if err != nil {
		t.Fatal(err)
	}
	group, err := db.CreateOrganizationGroup(context.Background(), orgA.ID, "Secret readers", "Read organization secrets", []string{"nelvi.secrets.read"})
	if err != nil {
		t.Fatal(err)
	}
	tenant, err := db.CreateUserInOrganization(context.Background(), "secret-tenant-user", "Secret tenant", "user", "TenantPass123!", nil, orgA.ID, "admin", []string{group.ID})
	if err != nil {
		t.Fatal(err)
	}
	tenant, ok := mustContextualUserRead(t, db, tenant.ID, orgA.ID)
	if !ok {
		t.Fatal("tenant context missing")
	}
	created, err := srv.secrets.Create(context.Background(), secretservice.CreateInput{Name: "SMTP credentials", Scope: store.SecretScopeOrganization, Value: "service-secret-value"}, store.SecretAuditContext{OrganizationID: orgB.ID})
	if err != nil {
		t.Fatal(err)
	}

	rootList := dispatchAuthenticatedIdentityTest(t, srv, db, admin, "secrets.list", map[string]any{"organizationId": orgB.ID, "limit": 100})
	if !rootList.OK {
		t.Fatalf("platform root admin could not list target organization secrets: %+v", rootList.Error)
	}
	page, ok := rootList.Result.(listPage[store.PublicSecret])
	if !ok {
		t.Fatalf("unexpected secrets list payload: %#v", rootList.Result)
	}
	found := false
	for _, item := range page.Items {
		if item.ID == created.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("target organization secret %q was not returned", created.ID)
	}

	tenantList := dispatchAuthenticatedIdentityTest(t, srv, db, tenant, "secrets.list", map[string]any{"organizationId": orgB.ID, "limit": 100})
	if tenantList.OK {
		t.Fatal("organization administrator listed secrets from a sibling organization")
	}
}
