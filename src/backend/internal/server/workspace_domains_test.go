package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

func domainDispatchTest(t *testing.T, s *Server, u store.PublicUser, method string, params any) protocol.Response {
	t.Helper()
	raw, _ := json.Marshal(params)
	rc := &requestContext{Context: context.Background(), server: s, client: &client{}, request: protocol.Request{ID: "domain-test", Method: method, Params: raw}}
	response, handled := s.dispatchWorkspaceDomains(rc, u)
	if !handled {
		t.Fatalf("method %s not handled", method)
	}
	return response.response
}

func TestRC12114DomainDelegationAndCrossBranchIsolation(t *testing.T) {
	srv, db, root := fileTestServer(t)
	a, _ := db.CreateOrganization(context.Background(), "Gneizieg", "domain-gneizieg")
	child, _ := db.CreateOrganizationUnder(context.Background(), "Gneizieg IT", "domain-it", a.ID)
	b, _ := db.CreateOrganization(context.Background(), "Other", "domain-other")
	u, _ := db.CreateUser(context.Background(), "domain-admin", "Domain Admin", "user", "LongSecurePassword123!")
	db.SetOrganizationAssignment(context.Background(), a.ID, u.ID, "admin", nil)
	manager, ok := mustContextualUserRead(t, db, u.ID, a.ID)
	if !ok {
		t.Fatal("context failed")
	}
	params := map[string]any{"hostname": "office.gneizieg.de", "ownerOrganizationId": a.ID, "accessMode": "selected", "allowedOrganizationIdsText": a.ID}
	if resp := domainDispatchTest(t, srv, manager, "organizations.domains.save", params); resp.OK {
		t.Fatal("undel egated manager created domain")
	}
	if resp := domainDispatchTest(t, srv, root, "organizations.domains.delegations.set", map[string]any{"organizationId": a.ID, "manage": true}); !resp.OK {
		t.Fatalf("root delegation: %+v", resp.Error)
	}
	if resp := domainDispatchTest(t, srv, manager, "organizations.domains.save", params); !resp.OK {
		t.Fatalf("delegated create: %+v", resp.Error)
	}
	params["allowedOrganizationIdsText"] = b.ID
	if resp := domainDispatchTest(t, srv, manager, "organizations.domains.save", params); resp.OK {
		t.Fatal("external organization accepted without grant")
	}
	params["accessMode"] = "all"
	if resp := domainDispatchTest(t, srv, manager, "organizations.domains.save", params); resp.OK {
		t.Fatal("all mode bypassed limited grant")
	}
	params["accessMode"] = "selected"
	params["allowedOrganizationIdsText"] = child.ID
	params["ownerOrganizationId"] = b.ID
	if resp := domainDispatchTest(t, srv, manager, "organizations.domains.save", params); resp.OK {
		t.Fatal("foreign owner accepted")
	}
	if resp := domainDispatchTest(t, srv, manager, "organizations.domains.delegations.set", map[string]any{"organizationId": b.ID, "manage": true}); resp.OK {
		t.Fatal("delegation to sibling accepted")
	}
	if resp := domainDispatchTest(t, srv, manager, "organizations.domains.delegations.set", map[string]any{"organizationId": child.ID, "manage": true, "allowExternalOrganizations": true}); resp.OK {
		t.Fatal("delegated external rights escalated")
	}
	if resp := domainDispatchTest(t, srv, manager, "organizations.domains.delegations.set", map[string]any{"organizationId": child.ID, "manage": true}); !resp.OK {
		t.Fatalf("child delegation: %+v", resp.Error)
	}
	domains, err := db.ListWorkspaceDomains(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	domain := domains[0]
	if resp := domainDispatchTest(t, srv, manager, "organizations.domains.delete", map[string]any{"id": domain.ID}); !resp.OK {
		t.Fatalf("own delete failed %+v", resp.Error)
	}
}

func TestRC12114DomainLoginAndResumeGuard(t *testing.T) {
	srv, db, _ := fileTestServer(t)
	a, _ := db.CreateOrganization(context.Background(), "Tenant A", "domain-login-a")
	b, _ := db.CreateOrganization(context.Background(), "Tenant B", "domain-login-b")
	ua, _ := db.CreateUser(context.Background(), "domain-member-a", "Tenant A User", "user", "LongSecurePassword123!")
	ub, _ := db.CreateUser(context.Background(), "domain-member-b", "Tenant B User", "user", "LongSecurePassword123!")
	db.SetOrganizationAssignment(context.Background(), a.ID, ua.ID, "member", nil)
	db.SetOrganizationAssignment(context.Background(), b.ID, ub.ID, "member", nil)
	d, err := db.SaveWorkspaceDomain(context.Background(), store.WorkspaceDomain{Hostname: "localhost:9443", OwnerOrganizationID: a.ID, AccessMode: "selected", AllowedOrganizationIDs: []string{a.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if d.Status != "verified" {
		t.Fatal("loopback was not activated")
	}
	bAllowed, bErr := srv.workspaceHostAllows(context.Background(), "localhost:9443", b.ID)
	aAllowed, aErr := srv.workspaceHostAllows(context.Background(), "localhost:9443", a.ID)
	if aErr != nil || bErr != nil || bAllowed || !aAllowed {
		t.Fatal("hostname org allow mismatch")
	}
	if allowed, err := srv.workspaceHostAllows(context.Background(), "invalid.example.org", a.ID); err != nil || allowed {
		t.Fatal("unknown Host bypassed configured domain")
	}
	login := func(host, username string) (protocol.Response, *client) {
		raw, _ := json.Marshal(map[string]string{"username": username, "password": "LongSecurePassword123!"})
		c := &client{workspaceHost: host, clientInfo: protocol.ClientInfo{Name: "web", Kind: "web"}}
		rc := &requestContext{Context: context.Background(), server: srv, client: c, request: protocol.Request{ID: "login", Method: "auth.login", Params: raw}, startedAt: time.Now()}
		return srv.dispatch(rc).response, c
	}
	if response, _ := login("localhost:9443", "domain-member-b"); response.OK || response.Error.Code != "DOMAIN_ACCESS_DENIED" {
		t.Fatalf("foreign domain login accepted %+v", response)
	}
	accepted, c := login("localhost:9443", "domain-member-a")
	if !accepted.OK {
		t.Fatalf("allowed user denied %+v", accepted.Error)
	}
	if response, _ := login("other.example.org", "domain-member-a"); response.OK || response.Error.Code != "DOMAIN_ACCESS_DENIED" {
		t.Fatalf("unknown host accepted %+v", response)
	}
	_, token, authSession, _ := c.authSnapshot()
	raw, _ := json.Marshal(map[string]string{"token": token})
	rc := &requestContext{Context: context.Background(), server: srv, client: &client{workspaceHost: "other.example.org"}, request: protocol.Request{ID: "resume", Method: "auth.session", Params: raw}}
	response := srv.dispatch(rc).response
	if response.OK || response.Error.Code != "DOMAIN_ACCESS_DENIED" {
		t.Fatalf("cross-host resume accepted %+v", response)
	}
	if authSession.OrganizationID != a.ID {
		t.Fatalf("login session has org %s", authSession.OrganizationID)
	}
	httpRecorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://other.example.org/", nil)
	srv.workspaceDomainHTTPGuard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })).ServeHTTP(httpRecorder, req)
	if httpRecorder.Code != http.StatusMisdirectedRequest {
		t.Fatalf("unknown host HTTP status %d", httpRecorder.Code)
	}
}
