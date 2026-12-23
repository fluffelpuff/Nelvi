package server

import (
	"context"
	"nelvi/internal/persistence"
	"nelvi/internal/statebackend"
	"nelvi/internal/store"
	"net/http"
	"net/http/httptest"
	"testing"
)

type domainReadFault struct {
	persistence.Repository
	managed, login, policy bool
}

func (f *domainReadFault) ManagedDomainByHost(ctx context.Context, host string) (store.WorkspaceDomain, bool, error) {
	if f.managed {
		return store.WorkspaceDomain{}, false, statebackend.ErrUnavailable
	}
	return f.Repository.ManagedDomainByHost(ctx, host)
}
func (f *domainReadFault) ListWorkspaceLoginDomains(ctx context.Context) ([]store.WorkspaceDomain, error) {
	if f.login {
		return nil, statebackend.ErrUnavailable
	}
	return f.Repository.ListWorkspaceLoginDomains(ctx)
}
func (f *domainReadFault) WorkspaceDomainAllowsOrganization(ctx context.Context, d store.WorkspaceDomain, org string) (bool, error) {
	if f.policy {
		return false, statebackend.ErrUnavailable
	}
	return f.Repository.WorkspaceDomainAllowsOrganization(ctx, d, org)
}
func TestWorkspaceDomainReadFailureDoesNotAuthorizeUnknownHost(t *testing.T) {
	srv, db, _ := fileTestServer(t)
	fault := &domainReadFault{Repository: db}
	srv.store = fault
	calls := 0
	handler := srv.workspaceDomainHTTPGuard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(http.StatusNoContent) }))
	invoke := func(host string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "https://"+host+"/", nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("status=%d want=%d", w.Code, want)
		}
	}
	fault.managed = true
	invoke("unknown.example.org", 503)
	fault.managed = false
	fault.login = true
	invoke("unknown.example.org", 503)
	fault.login = false
	if calls != 0 {
		t.Fatal("outage reached next handler")
	}
	invoke("unknown.example.org", 204)
	d, e := db.EnsureInstallationWorkspaceDomain(context.Background(), "workspace.example.org")
	if e != nil {
		t.Fatal(e)
	}
	invoke("unknown.example.org", 421)
	invoke(d.Hostname, 204)
	fault.policy = true
	if allowed, e := srv.workspaceHostAllows(context.Background(), d.Hostname, store.DefaultOrganizationID); allowed || e == nil {
		t.Fatalf("unavailable policy authorized: %v %v", allowed, e)
	}
	fault.policy = false
	if allowed, e := srv.workspaceHostAllows(context.Background(), d.Hostname, store.DefaultOrganizationID); !allowed || e != nil {
		t.Fatalf("recovery: %v %v", allowed, e)
	}
}
