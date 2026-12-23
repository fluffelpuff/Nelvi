package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

func dispatchComposeTest(t *testing.T, s *Server, user store.PublicUser, method string, params any) protocol.Response {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	rc := &requestContext{Context: context.Background(), server: s, client: &client{}, request: protocol.Request{ID: "compose-test", Method: method, Params: raw}, startedAt: time.Now()}
	response, handled := s.dispatchComposeSites(rc, user)
	if !handled {
		t.Fatalf("%s not handled", method)
	}
	return response.response
}
func TestComposeOrganizationPermissionsAndOwnership(t *testing.T) {
	srv, repo, admin := fileTestServer(t)
	parent, _ := repo.CreateOrganization(context.Background(), "Parent", "parent")
	child, _ := repo.CreateOrganizationUnder(context.Background(), "Child", "child", parent.ID)
	sibling, _ := repo.CreateOrganization(context.Background(), "Sibling", "sibling")
	manager, _ := repo.CreateUser(context.Background(), "compose-admin", "Compose Manager", "user", "SomePass12345!")
	viewer, _ := repo.CreateUser(context.Background(), "compose-viewer", "Compose Viewer", "user", "SomePass12345!")
	outsider, _ := repo.CreateUser(context.Background(), "compose-other", "Outsider", "user", "SomePass12345!")
	if _, err := repo.SetOrganizationAssignment(context.Background(), parent.ID, manager.ID, "admin", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SetOrganizationAssignment(context.Background(), parent.ID, viewer.ID, "member", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SetOrganizationAssignment(context.Background(), sibling.ID, outsider.ID, "admin", nil); err != nil {
		t.Fatal(err)
	}
	managerCtx, _ := mustContextualUserRead(t, repo, manager.ID, child.ID)
	viewerCtx, _ := mustContextualUserRead(t, repo, viewer.ID, child.ID)
	outsiderCtx, _ := mustContextualUserRead(t, repo, outsider.ID, sibling.ID)
	// Root admin can bootstrap, descendants inherit the read/manage scope of parent admins.
	admin, _ = mustContextualUserRead(t, repo, admin.ID, child.ID)
	initial := dispatchComposeTest(t, srv, admin, "compose.sites.create", map[string]any{"organizationId": child.ID, "name": "Acme", "slug": "acme"})
	if !initial.OK {
		t.Fatalf("root create: %+v", initial.Error)
	}
	site := initial.Result.(store.ComposeSite)
	read := dispatchComposeTest(t, srv, managerCtx, "compose.sites.get", map[string]any{"siteId": site.ID})
	if !read.OK {
		t.Fatalf("ancestor cannot read: %+v", read.Error)
	}
	denied := dispatchComposeTest(t, srv, outsiderCtx, "compose.sites.get", map[string]any{"siteId": site.ID})
	if denied.OK || denied.Error == nil || denied.Error.Code != "COMPOSE_NOT_FOUND" {
		t.Fatalf("foreign site id revealed: %+v", denied)
	}
	denied = dispatchComposeTest(t, srv, outsiderCtx, "compose.sites.update", map[string]any{"siteId": site.ID, "name": "Hacked", "expectedRevision": site.Revision})
	if denied.OK || denied.Error == nil {
		t.Fatal("cross organization update allowed")
	}
	denied = dispatchComposeTest(t, srv, viewerCtx, "compose.sites.create", map[string]any{"organizationId": child.ID, "name": "Unauthorized", "slug": "bad"})
	if denied.OK || denied.Error == nil {
		t.Fatal("member can create site")
	}
	page := dispatchComposeTest(t, srv, managerCtx, "compose.pages.create", map[string]any{"siteId": site.ID, "path": "/", "title": "Home", "document": map[string]any{"version": 3, "nodes": []any{}}})
	if !page.OK {
		t.Fatalf("ancestor create page: %+v", page.Error)
	}
	p := page.Result.(store.ComposePage)
	denied = dispatchComposeTest(t, srv, outsiderCtx, "compose.pages.get", map[string]any{"siteId": site.ID, "pageId": p.ID})
	if denied.OK || denied.Error == nil || denied.Error.Code != "COMPOSE_NOT_FOUND" {
		t.Fatalf("foreign page read allowed: %+v", denied)
	}
	denied = dispatchComposeTest(t, srv, outsiderCtx, "compose.pages.revisions", map[string]any{"siteId": site.ID, "pageId": p.ID})
	if denied.OK || denied.Error == nil || denied.Error.Code != "COMPOSE_NOT_FOUND" {
		t.Fatalf("foreign revisions read allowed: %+v", denied)
	}
	// An ordinary member does not receive organization.read implicitly.
	denied = dispatchComposeTest(t, srv, viewerCtx, "compose.pages.get", map[string]any{"siteId": site.ID, "pageId": p.ID})
	if denied.OK {
		t.Fatal("unprivileged member received page")
	}
	readerGroup, err := repo.CreateOrganizationGroup(context.Background(), parent.ID, "Compose Readers", "", []string{"nelvi.organizations.read"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = repo.SetOrganizationAssignment(context.Background(), parent.ID, viewer.ID, "member", []string{readerGroup.ID}); err != nil {
		t.Fatal(err)
	}
	viewerCtx, _ = mustContextualUserRead(t, repo, viewer.ID, child.ID)
	read = dispatchComposeTest(t, srv, viewerCtx, "compose.pages.get", map[string]any{"siteId": site.ID, "pageId": p.ID})
	if !read.OK {
		t.Fatalf("explicit scoped read failed: %+v", read.Error)
	}
	// Malformed revision cannot silently overwrite another editor's draft.
	denied = dispatchComposeTest(t, srv, managerCtx, "compose.pages.update", map[string]any{"siteId": site.ID, "pageId": p.ID, "title": "changed", "document": map[string]any{}, "expectedRevision": 0})
	if denied.OK || denied.Error == nil || denied.Error.Code != "COMPOSE_VALIDATION_FAILED" {
		t.Fatalf("missing revision accepted: %+v", denied)
	}
}

func TestComposeDomainControlPlanePermissions(t *testing.T) {
	srv, repo, root := fileTestServer(t)
	org, _ := repo.CreateOrganization(context.Background(), "Domains", "domains")
	other, _ := repo.CreateOrganization(context.Background(), "Unrelated", "unrelated")
	owner, _ := repo.CreateUser(context.Background(), "domain-owner", "Domain Owner", "user", "SomePass12345!")
	outsider, _ := repo.CreateUser(context.Background(), "domain-outsider", "Domain Outsider", "user", "SomePass12345!")
	member, _ := repo.CreateUser(context.Background(), "domain-reader", "Domain Reader", "user", "SomePass12345!")
	if _, err := repo.SetOrganizationAssignment(context.Background(), org.ID, owner.ID, "admin", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SetOrganizationAssignment(context.Background(), org.ID, member.ID, "member", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SetOrganizationAssignment(context.Background(), other.ID, outsider.ID, "admin", nil); err != nil {
		t.Fatal(err)
	}
	ownerCtx, _ := mustContextualUserRead(t, repo, owner.ID, org.ID)
	outsiderCtx, _ := mustContextualUserRead(t, repo, outsider.ID, other.ID)
	memberCtx, _ := mustContextualUserRead(t, repo, member.ID, org.ID)
	root, _ = mustContextualUserRead(t, repo, root.ID, org.ID)
	resp := dispatchComposeTest(t, srv, root, "compose.sites.create", map[string]any{"organizationId": org.ID, "name": "Main", "slug": "main"})
	if !resp.OK {
		t.Fatal(resp.Error)
	}
	site := resp.Result.(store.ComposeSite)
	forbidden := dispatchComposeTest(t, srv, outsiderCtx, "compose.domains.bind", map[string]any{"siteId": site.ID, "hostname": "secret.example.com"})
	if forbidden.OK {
		t.Fatal("outsider bound site domain")
	}
	forbidden = dispatchComposeTest(t, srv, memberCtx, "compose.domains.list", map[string]any{"siteId": site.ID})
	if forbidden.OK {
		t.Fatal("member read verification challenge")
	}
	registered, err := repo.SaveWorkspaceDomain(context.Background(), store.WorkspaceDomain{
		Hostname: "localhost:4300", OwnerOrganizationID: org.ID, Purpose: "compose", AccessMode: "selected",
		AllowedOrganizationIDs: []string{org.ID}, ComposeAudienceMode: "all",
	})
	if err != nil {
		t.Fatal(err)
	}
	good := dispatchComposeTest(t, srv, ownerCtx, "compose.domains.bind", map[string]any{"siteId": site.ID, "domainId": registered.ID})
	if !good.OK {
		t.Fatalf("owner cannot bind local: %+v", good.Error)
	}
	domain := good.Result.(store.ComposeDomain)
	if domain.Status != "verified" || domain.RegisteredDomainID != registered.ID {
		t.Fatalf("registered local domain must be enabled: %+v", domain)
	}
	duplicate := dispatchComposeTest(t, srv, root, "compose.domains.bind", map[string]any{"siteId": site.ID, "domainId": registered.ID})
	if duplicate.OK {
		t.Fatal("duplicate authority allowed")
	}
	listed := dispatchComposeTest(t, srv, ownerCtx, "compose.domains.list", map[string]any{"siteId": site.ID})
	if !listed.OK {
		t.Fatalf("domain list: %+v", listed.Error)
	}
	removed := dispatchComposeTest(t, srv, ownerCtx, "compose.domains.remove", map[string]any{"siteId": site.ID, "domainId": domain.ID})
	if !removed.OK {
		t.Fatalf("remove failed: %+v", removed.Error)
	}
	if _, found := mustS1fResolveComposeHost(t, repo, "localhost:4300"); found {
		t.Fatal("removed domain still routes")
	}
}

func TestComposePublishingWorkspaceOnlyAndScopedPermissions(t *testing.T) {
	srv, repo, root := fileTestServer(t)
	org, _ := repo.CreateOrganization(context.Background(), "Publisher", "publisher")
	foreign, _ := repo.CreateOrganization(context.Background(), "Foreign", "foreign")
	owner, _ := repo.CreateUser(context.Background(), "compose-publisher", "Publisher", "user", "SomePass12345!")
	outsider, _ := repo.CreateUser(context.Background(), "compose-foreign", "Foreign", "user", "SomePass12345!")
	reader, _ := repo.CreateUser(context.Background(), "compose-reader", "Reader", "user", "SomePass12345!")
	if _, err := repo.SetOrganizationAssignment(context.Background(), org.ID, owner.ID, "admin", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SetOrganizationAssignment(context.Background(), foreign.ID, outsider.ID, "admin", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SetOrganizationAssignment(context.Background(), org.ID, reader.ID, "member", nil); err != nil {
		t.Fatal(err)
	}
	ownerCtx, _ := mustContextualUserRead(t, repo, owner.ID, org.ID)
	otherCtx, _ := mustContextualUserRead(t, repo, outsider.ID, foreign.ID)
	viewerCtx, _ := mustContextualUserRead(t, repo, reader.ID, org.ID)
	site, err := repo.CreateComposeSite(context.Background(), org.ID, "Publisher website", "publisher-website")
	if err != nil {
		t.Fatal(err)
	}
	_, err = repo.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Home", json.RawMessage(`{"version":3,"nodes":[{"type":"heading","template":"heading.hero","level":1,"text":"Safe"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	params := map[string]any{"siteId": site.ID, "expectedRevision": site.Revision, "expectedActiveRevision": 0}
	for _, user := range []store.PublicUser{otherCtx, viewerCtx} {
		for _, method := range []string{"compose.publications.list", "compose.publications.publish", "compose.publications.unpublish", "compose.publications.restore"} {
			denied := dispatchComposeTest(t, srv, user, method, params)
			if denied.OK {
				t.Fatalf("unauthorized %s succeeded for %s", method, user.Username)
			}
		}
	}
	for _, method := range []string{"compose.publications.list", "compose.publications.publish", "compose.publications.unpublish", "compose.publications.restore"} {
		def, ok := coreMethods[method]
		if !ok || !def.AppCallable || len(def.Permissions) != 1 || def.Permissions[0] != "nelvi.organizations.manage" {
			t.Fatalf("missing protected app registry %s: %+v", method, def)
		}
	}
	_ = root
	result := dispatchComposeTest(t, srv, ownerCtx, "compose.publications.publish", params)
	if !result.OK {
		t.Fatalf("publish: %+v", result.Error)
	}
	pub := result.Result.(store.ComposePublicationSummary)
	if pub.Revision != 1 || !pub.Active {
		t.Fatalf("pub %+v", pub)
	}
	stale := dispatchComposeTest(t, srv, ownerCtx, "compose.publications.publish", params)
	if stale.OK || stale.Error.Code != "COMPOSE_REVISION_CONFLICT" {
		t.Fatalf("concurrency not guarded: %+v", stale)
	}
	history := dispatchComposeTest(t, srv, ownerCtx, "compose.publications.list", map[string]any{"siteId": site.ID})
	if !history.OK {
		t.Fatalf("history: %+v", history.Error)
	}
	if items := history.Result.(map[string]any)["items"].([]store.ComposePublicationSummary); len(items) != 1 || !items[0].Active {
		t.Fatalf("history %+v", items)
	}
	removed := dispatchComposeTest(t, srv, ownerCtx, "compose.publications.unpublish", map[string]any{"siteId": site.ID, "expectedActiveRevision": pub.Revision})
	if !removed.OK {
		t.Fatalf("unpublish %+v", removed.Error)
	}
	restored := dispatchComposeTest(t, srv, ownerCtx, "compose.publications.restore", map[string]any{"siteId": site.ID, "revision": pub.Revision, "expectedActiveRevision": 0})
	if !restored.OK || restored.Result.(store.ComposePublicationSummary).Revision != 2 {
		t.Fatalf("restore %+v", restored)
	}
}

// Regression for RC12.29: a method handled by dispatchComposeSites but missing
// from system.api.describe is rejected by the frontend before reaching Core.
// Keep all Compose routes registered and consistent with the server-side checks.
func TestComposeAPIContractCoversDispatcherAndDomainPermissions(t *testing.T) {
	expected := map[string]struct {
		readOnly   bool
		permission string
	}{
		"compose.sites.list":                  {true, "nelvi.organizations.read"},
		"compose.sites.get":                   {true, "nelvi.organizations.read"},
		"compose.sites.create":                {false, "nelvi.organizations.manage"},
		"compose.sites.update":                {false, "nelvi.organizations.manage"},
		"compose.sites.theme.update":          {false, "nelvi.organizations.manage"},
		"compose.sites.templates.update":      {false, "nelvi.organizations.manage"},
		"compose.sites.templates.resolve":     {true, "nelvi.organizations.read"},
		"compose.sites.project.assign":        {false, "nelvi.organizations.manage"},
		"compose.templates.libraries.list":    {true, "nelvi.organizations.read"},
		"compose.templates.libraries.update":  {false, "nelvi.organizations.manage"},
		"compose.templates.projects.create":   {false, "nelvi.organizations.manage"},
		"compose.templates.revisions.list":    {true, "nelvi.organizations.read"},
		"compose.templates.revisions.restore": {false, "nelvi.organizations.manage"},
		"compose.sites.chrome.update":         {false, "nelvi.organizations.manage"},
		"compose.sites.media.update":          {false, "nelvi.organizations.manage"},
		"compose.sites.archive":               {false, "nelvi.organizations.manage"},
		"compose.domains.list":                {true, "nelvi.organizations.manage"},
		"compose.domains.bind":                {false, "nelvi.organizations.manage"},
		"compose.domains.remove":              {false, "nelvi.organizations.manage"},
		"compose.pages.list":                  {true, "nelvi.organizations.read"},
		"compose.pages.get":                   {true, "nelvi.organizations.read"},
		"compose.pages.create":                {false, "nelvi.organizations.manage"},
		"compose.pages.update":                {false, "nelvi.organizations.manage"},
		"compose.pages.seo.update":            {false, "nelvi.organizations.manage"},
		"compose.pages.archive":               {false, "nelvi.organizations.manage"},
		"compose.pages.revisions":             {true, "nelvi.organizations.read"},
		"compose.submissions.list":            {true, "nelvi.organizations.manage"},
		"compose.submissions.delete":          {false, "nelvi.organizations.manage"},
		"compose.publications.list":           {true, "nelvi.organizations.manage"},
		"compose.publications.publish":        {false, "nelvi.organizations.manage"},
		"compose.publications.unpublish":      {false, "nelvi.organizations.manage"},
		"compose.publications.restore":        {false, "nelvi.organizations.manage"},
	}
	described := map[string]coreMethodDefinition{}
	for _, method := range describeCoreMethods(true) {
		described[method.Name] = method
	}
	for method, want := range expected {
		actual, ok := described[method]
		if !ok || !actual.AppCallable || actual.ReadOnly != want.readOnly || len(actual.Permissions) != 1 || actual.Permissions[0] != want.permission {
			t.Errorf("Core contract for %s missing/incorrect (got %+v, exists %v)", method, actual, ok)
		}
	}
	for method := range described {
		if len(method) >= len("compose.") && method[:len("compose.")] == "compose." {
			if _, ok := expected[method]; !ok {
				t.Errorf("Compose Core contract has unreviewed method %s", method)
			}
		}
	}
}

// Workspace publish errors must tell the user how to fix missing input, while
// retaining a structured validation code (never a generic 500).
func TestComposePublishingMissingHomepageActionableError(t *testing.T) {
	srv, repo, root := fileTestServer(t)
	org, err := repo.CreateOrganization(context.Background(), "Publish validation", "pub-validation")
	if err != nil {
		t.Fatal(err)
	}
	site, err := repo.CreateComposeSite(context.Background(), org.ID, "Empty site", "empty-site")
	if err != nil {
		t.Fatal(err)
	}
	root, _ = mustContextualUserRead(t, repo, root.ID, org.ID)
	response := dispatchComposeTest(t, srv, root, "compose.publications.publish", map[string]any{
		"siteId": site.ID, "expectedRevision": site.Revision, "expectedActiveRevision": 0,
	})
	if response.OK || response.Error == nil || response.Error.Code != "COMPOSE_VALIDATION_FAILED" || !strings.Contains(response.Error.Message, "Startseite /") {
		t.Fatalf("unexpected publish error: %+v", response)
	}
}

// Compose must follow the current Workspace session, never an independently
// selected tenant. Even a system admin managing both tenants cannot bypass it.
func TestComposeBoundToActiveWorkspaceOrganization(t *testing.T) {
	srv, repo, root := fileTestServer(t)
	first, err := repo.CreateOrganization(context.Background(), "Session One", "session-one")
	if err != nil {
		t.Fatal(err)
	}
	second, err := repo.CreateOrganization(context.Background(), "Session Two", "session-two")
	if err != nil {
		t.Fatal(err)
	}
	active, ok := mustContextualUserRead(t, repo, root.ID, first.ID)
	if !ok {
		t.Fatal("missing active context")
	}
	create := dispatchComposeTest(t, srv, active, "compose.sites.create", map[string]any{"name": "My session site", "slug": "session-site"})
	if !create.OK {
		t.Fatalf("session create denied: %+v", create.Error)
	}
	site := create.Result.(store.ComposeSite)
	if site.OrganizationID != first.ID {
		t.Fatalf("created in wrong organization %q", site.OrganizationID)
	}
	otherSite, err := repo.CreateComposeSite(context.Background(), second.ID, "Other tenant", "other-tenant")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method string
		params map[string]any
	}{
		{"compose.sites.create", map[string]any{"organizationId": second.ID, "name": "Bad", "slug": "bad"}},
		{"compose.sites.list", map[string]any{"organizationId": second.ID}},
		{"compose.templates.libraries.list", map[string]any{"organizationId": second.ID}},
		{"compose.templates.projects.create", map[string]any{"organizationId": second.ID, "name": "Bad"}},
		{"compose.templates.revisions.list", map[string]any{"organizationId": second.ID}},
		{"compose.sites.get", map[string]any{"siteId": otherSite.ID}},
		{"compose.pages.list", map[string]any{"siteId": otherSite.ID}},
		{"compose.publications.list", map[string]any{"siteId": otherSite.ID}},
		{"compose.sites.update", map[string]any{"siteId": otherSite.ID, "name": "Bad", "expectedRevision": otherSite.Revision}},
	} {
		result := dispatchComposeTest(t, srv, active, tc.method, tc.params)
		if result.OK {
			t.Fatalf("%s crossed session tenant boundary", tc.method)
		}
	}
	listing := dispatchComposeTest(t, srv, active, "compose.sites.list", map[string]any{})
	if !listing.OK {
		t.Fatalf("current tenant listing failed: %+v", listing.Error)
	}
	otherContext, ok := mustContextualUserRead(t, repo, root.ID, second.ID)
	if !ok {
		t.Fatal("cannot switch test session")
	}
	otherResult := dispatchComposeTest(t, srv, otherContext, "compose.sites.get", map[string]any{"siteId": otherSite.ID})
	if !otherResult.OK {
		t.Fatalf("new session cannot reach its own site: %+v", otherResult.Error)
	}
	otherResult = dispatchComposeTest(t, srv, otherContext, "compose.sites.get", map[string]any{"siteId": site.ID})
	if otherResult.OK {
		t.Fatal("old organization remains reachable after session switch")
	}
	noOrg := active
	noOrg.OrganizationID = ""
	if result := dispatchComposeTest(t, srv, noOrg, "compose.sites.list", map[string]any{}); result.OK || result.Error == nil || result.Error.Code != "ORGANIZATION_REQUIRED" {
		t.Fatalf("missing session organization was not rejected: %+v", result)
	}
}
