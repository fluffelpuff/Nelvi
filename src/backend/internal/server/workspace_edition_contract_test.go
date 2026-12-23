package server

import (
	"context"
	"nelvi/internal/buildinfo"
	"nelvi/internal/config"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
	"testing"
	"time"
)

func TestEditionWorkspaceIngressContract(t *testing.T) {
	ctx := context.Background()
	basic, _, err := store.Open(t.TempDir(), "admin", "AdminPassword123!", store.InstallationOptions{Edition: store.EditionBasic})
	if err != nil {
		t.Fatal(err)
	}
	basicServer := &Server{store: basic, cfg: config.Config{Edition: store.EditionBasic}}
	if _, err := basic.EnsureInstallationWorkspaceDomain(ctx, "workspace.example.org"); err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"192.0.2.1:8080", "nelvi.local:8080", "workspace.example.org"} {
		allowed, err := basicServer.workspaceHostAllows(ctx, host, store.DefaultOrganizationID)
		if err != nil || !allowed {
			t.Fatalf("Basic host %s denied: %v", host, err)
		}
	}
	enterprise, _, err := store.Open(t.TempDir(), "admin", "AdminPassword123!", store.InstallationOptions{Edition: store.EditionEnterprise, DomainIndependentAdmin: true})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), WorkspaceAdminAddr: ":8081", IngressProxySecret: "test-ingress-secret-32-characters-minimum", EventReplayCapacity: 32}, enterprise)
	if err != nil {
		t.Fatal(err)
	}
	adminCtx := adminWorkspaceContext(ctx, true)
	if _, _, recognized, err := srv.workspaceHostDomain(ctx, "192.0.2.1:8080"); err != nil || recognized {
		t.Fatalf("Consumer admitted unknown host: %v", err)
	}
	if _, _, recognized, err := srv.workspaceHostDomain(adminCtx, "192.0.2.1:8081"); err != nil || !recognized {
		t.Fatalf("Admin denied IP host: %v", err)
	}
	if _, err := enterprise.EnsureInstallationWorkspaceDomain(ctx, "workspace.example.org"); err != nil {
		t.Fatal(err)
	}
	if _, bound, recognized, err := srv.workspaceHostDomain(ctx, "workspace.example.org"); err != nil || !bound || !recognized {
		t.Fatalf("Consumer denied verified host: %v", err)
	}
	nested, err := enterprise.CreateGroup(ctx, "Nested administrators", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := enterprise.UpdateGroup(ctx, "nelvi-administrators", "Administrator", "", nil, []string{nested.ID}); err != nil {
		t.Fatal(err)
	}
	member, err := enterprise.CreateUser(ctx, "nested-admin", "Nested admin", "user", "NestedPassword123!", []string{nested.ID})
	if err != nil {
		t.Fatal(err)
	}
	ordinary, err := enterprise.CreateUser(ctx, "ordinary", "Ordinary", "user", "OrdinaryPassword123!")
	if err != nil {
		t.Fatal(err)
	}
	invoke := func(user store.PublicUser, admin bool, method string) protocol.Response {
		t.Helper()
		token, session, err := enterprise.CreateSession(ctx, user.ID, "edition-ingress-test", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		contextual, ok, err := enterprise.ContextualUser(ctx, user.ID, session.OrganizationID)
		if err != nil || !ok {
			t.Fatalf("contextual identity unavailable: %v", err)
		}
		c := &client{clientName: "test", clientInfo: protocol.ClientInfo{Name: "test", Version: "1", Kind: "web"}, adminWorkspace: admin, workspaceHost: "workspace.example.org"}
		if admin {
			c.workspaceHost = "192.0.2.1:8081"
		}
		c.setAuth(contextual, token, session)
		rc := &requestContext{Context: adminWorkspaceContext(ctx, admin), server: srv, client: c, request: protocol.Request{ID: "edition-ingress-test", Method: method}, startedAt: time.Now()}
		return srv.dispatch(rc).response
	}
	nestedUser, ok, err := enterprise.ContextualUser(ctx, member.ID, store.DefaultOrganizationID)
	if err != nil || !ok || !adminWorkspaceUserAllowed(nestedUser) {
		t.Fatalf("nested admin not authorized: %v", err)
	}
	if adminWorkspaceUserAllowed(ordinary) {
		t.Fatal("ordinary identity admitted as system administrator")
	}
	if got := invoke(member, false, "users.list"); got.OK || got.Error == nil || got.Error.Code != "WORKSPACE_ADMIN_REQUIRED" {
		t.Fatalf("Consumer admin API exposed: %+v", got)
	}
	if got := invoke(member, true, "users.list"); !got.OK {
		t.Fatalf("nested Admin API rejected: %+v", got.Error)
	}
	if got := invoke(ordinary, true, "users.list"); got.OK {
		t.Fatal("ordinary identity used Admin Workspace")
	}
	if got := invoke(member, true, "developer.access"); got.OK != (buildinfo.BuildMode == "DEV") {
		t.Fatalf("Developer Console dispatch does not match %s: %+v", buildinfo.BuildMode, got.Error)
	}
	if got := invoke(member, false, "developer.access"); got.OK {
		t.Fatal("Developer Console exposed in Consumer Workspace")
	}
}
