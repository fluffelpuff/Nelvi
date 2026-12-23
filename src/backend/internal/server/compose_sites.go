package server

import (
	"nelvi/internal/authz"

	"encoding/json"
	"errors"
	"strings"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

// These endpoints are Workspace/Core control-plane methods only. The separate
// Compose web server deliberately exposes no administrative HTTP API.
func (s *Server) dispatchComposeSites(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	request := rc.request
	if !strings.HasPrefix(request.Method, "compose.templates.") && !strings.HasPrefix(request.Method, "compose.sites.") && !strings.HasPrefix(request.Method, "compose.pages.") && !strings.HasPrefix(request.Method, "compose.domains.") && !strings.HasPrefix(request.Method, "compose.publications.") && request.Method != "compose.submissions.list" && request.Method != "compose.submissions.delete" && request.Method != "compose.apps.resolve" && request.Method != "compose.apps.open" && request.Method != "compose.apps.renew" && request.Method != "compose.apps.close" {
		return dispatchResult{}, false
	}
	if request.Method == "compose.apps.open" || request.Method == "compose.apps.renew" || request.Method == "compose.apps.close" {
		return s.dispatchComposeAppGrant(rc, user), true
	}
	if request.Method == "compose.apps.resolve" {
		var input struct {
			Host string `json:"host"`
			Path string `json:"path"`
			Slot string `json:"slot"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		appID, allowed, err := s.allowedPublishedComposeApp(rc.Context, user, input.Host, input.Path, input.Slot)
		if err != nil {
			return immediate(stateFailure(request.ID, err)), true
		}
		if !allowed {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "COMPOSE_APP_UNAVAILABLE", Message: "App nicht verfügbar.", Category: "not_found"})), true
		}
		// This is NOT a bearer credential. The existing Core WS session and
		// app-context permission checks remain mandatory for every app action.
		return immediate(protocol.OK(request.ID, map[string]any{"appId": appID})), true
	}
	if strings.TrimSpace(user.OrganizationID) == "" {
		return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "ORGANIZATION_REQUIRED", Message: "Bitte im Workspace eine Organisation auswählen.", Category: "authentication"})), true
	}
	permissionAuthority1, permissionAuthorityErr1 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
	if permissionAuthorityErr1 != nil {
		return immediate(stateFailure(rc.request.ID, permissionAuthorityErr1)), true
	}
	if !permissionAuthority1.Found {
		return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
	}
	user = permissionAuthority1.User
	readAllowed := authz.DecideSnapshot(permissionAuthority1, "nelvi.organizations.read").Allowed
	manageAllowed := authz.DecideSnapshot(permissionAuthority1, "nelvi.organizations.manage").Allowed
	manage := request.Method == "compose.templates.revisions.restore" || request.Method == "compose.sites.project.assign" || request.Method == "compose.templates.projects.create" || request.Method == "compose.templates.libraries.update" || request.Method == "compose.submissions.list" || request.Method == "compose.submissions.delete" || strings.HasPrefix(request.Method, "compose.publications.") || strings.HasPrefix(request.Method, "compose.domains.") || request.Method == "compose.sites.create" || request.Method == "compose.sites.update" || request.Method == "compose.sites.theme.update" || request.Method == "compose.sites.templates.update" || request.Method == "compose.sites.chrome.update" || request.Method == "compose.sites.media.update" || request.Method == "compose.pages.seo.update" || request.Method == "compose.sites.archive" || request.Method == "compose.pages.create" || request.Method == "compose.pages.update" || request.Method == "compose.pages.archive"
	if (manage && !manageAllowed) || (!manage && !readAllowed) {
		permission := "nelvi.organizations.read"
		if manage {
			permission = "nelvi.organizations.manage"
		}
		return immediate(permissionDenied(request.ID, permission)), true
	}
	fail := func(err error) (dispatchResult, bool) {
		if response, ok := persistenceResponse(request.ID, err); ok {
			return immediate(response), true
		}
		code, category := "COMPOSE_OPERATION_FAILED", "configuration"
		switch {
		case errors.Is(err, store.ErrComposeNotFound):
			code, category = "COMPOSE_NOT_FOUND", "not_found"
		case errors.Is(err, store.ErrComposeConflict):
			code, category = "COMPOSE_REVISION_CONFLICT", "conflict"
		case errors.Is(err, store.ErrComposeInvalid):
			code, category = "COMPOSE_VALIDATION_FAILED", "validation"
		}
		return immediate(failureResponse(request.ID, protocol.Error{Code: code, Category: category, Message: err.Error(), Retryable: false}, err)), true
	}
	target := func(id string, write bool) (string, *protocol.Response) {
		// Compose has no independent organization selector. Reject an explicit
		// different target even when this user administers both organizations.
		// Administrative cross-organization work belongs to dedicated Core APIs.
		active := strings.TrimSpace(user.OrganizationID)
		requested := strings.TrimSpace(id)
		if active == "" {
			r := protocol.FailWith(request.ID, protocol.Error{Code: "ORGANIZATION_REQUIRED", Message: "Bitte im Workspace eine Organisation auswählen.", Category: "authentication"})
			return "", &r
		}
		if requested != "" && requested != active {
			r := permissionDenied(request.ID, "nelvi.organizations.read")
			return "", &r
		}
		org, denied := s.organizationTarget(rc.Context, user, active, write)
		if denied != nil {
			return "", withRequestID(denied, request.ID)
		}
		return org, nil
	}
	visibleSite := func(id string, write bool) (store.ComposeSite, bool, *protocol.Response) {
		site, ok, err := s.store.ComposeSiteByID(rc, strings.TrimSpace(id))
		if err != nil {
			r := stateFailure(request.ID, err)
			return store.ComposeSite{}, false, &r
		}
		if !ok {
			return store.ComposeSite{}, false, nil
		}
		org, denied := target(site.OrganizationID, write)
		if denied != nil && denied.Error != nil && denied.Error.Code == "SERVICE_UNAVAILABLE" {
			return store.ComposeSite{}, false, denied
		}
		if denied != nil || org != site.OrganizationID {
			return store.ComposeSite{}, false, nil
		}
		return site, true, nil
	}
	switch request.Method {
	case "compose.templates.revisions.list", "compose.templates.revisions.restore":
		var input struct {
			SiteID           string `json:"siteId"`
			OrganizationID   string `json:"organizationId"`
			ProjectID        string `json:"projectId"`
			Revision         uint64 `json:"revision"`
			ExpectedRevision uint64 `json:"expectedRevision"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		if input.SiteID != "" && (input.OrganizationID != "" || input.ProjectID != "") {
			return fail(store.ErrComposeInvalid)
		}
		var org string
		if input.SiteID != "" {
			site, ok, readFailure := visibleSite(input.SiteID, request.Method == "compose.templates.revisions.restore")
			if readFailure != nil {
				return immediate(*readFailure), true
			}
			if !ok {
				return fail(store.ErrComposeNotFound)
			}
			org = site.OrganizationID
		} else {
			authorized, denied := target(input.OrganizationID, request.Method == "compose.templates.revisions.restore")
			if denied != nil {
				return immediate(*denied), true
			}
			org = authorized
		}
		if request.Method == "compose.templates.revisions.list" {
			versions, err := s.store.ListComposeTemplateRevisions(rc.Context, org, input.ProjectID, input.SiteID)
			if err != nil {
				return fail(err)
			}
			return immediate(protocol.OK(request.ID, map[string]any{"items": versions})), true
		}
		restored, err := s.store.RestoreComposeTemplateRevision(rc.Context, org, input.ProjectID, input.SiteID, input.Revision, input.ExpectedRevision)
		if err != nil {
			return fail(err)
		}
		return immediate(protocol.OK(request.ID, restored)), true
	case "compose.templates.libraries.list":
		var input struct {
			OrganizationID string `json:"organizationId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		org, denied := target(input.OrganizationID, false)
		if denied != nil {
			return immediate(*denied), true
		}
		items, err := s.store.ListComposeTemplateLibraries(rc, org)
		if err != nil {
			return fail(err)
		}
		return immediate(protocol.OK(request.ID, map[string]any{"items": items})), true
	case "compose.templates.projects.create":
		var input struct {
			OrganizationID string `json:"organizationId"`
			Name           string `json:"name"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		org, denied := target(input.OrganizationID, true)
		if denied != nil {
			return immediate(*denied), true
		}
		lib, err := s.store.CreateComposeTemplateProject(rc.Context, org, input.Name)
		if err != nil {
			return fail(err)
		}
		return immediate(protocol.OK(request.ID, lib)), true
	case "compose.templates.libraries.update":
		var input struct {
			OrganizationID   string                 `json:"organizationId"`
			ProjectID        string                 `json:"projectId"`
			Templates        store.ComposeTemplates `json:"templates"`
			ExpectedRevision uint64                 `json:"expectedRevision"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		org, denied := target(input.OrganizationID, true)
		if denied != nil {
			return immediate(*denied), true
		}
		lib, err := s.store.UpdateComposeTemplateLibrary(rc.Context, org, input.ProjectID, input.Templates, input.ExpectedRevision)
		if err != nil {
			return fail(err)
		}
		return immediate(protocol.OK(request.ID, lib)), true
	case "compose.sites.project.assign":
		var input struct {
			SiteID           string `json:"siteId"`
			ProjectID        string `json:"projectId"`
			ExpectedRevision uint64 `json:"expectedRevision"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		site, ok, readFailure := visibleSite(input.SiteID, true)
		if readFailure != nil {
			return immediate(*readFailure), true
		}
		if !ok {
			return fail(store.ErrComposeNotFound)
		}
		updated, err := s.store.AssignComposeSiteProject(rc.Context, site.OrganizationID, site.ID, input.ProjectID, input.ExpectedRevision)
		if err != nil {
			return fail(err)
		}
		return immediate(protocol.OK(request.ID, updated)), true
	case "compose.sites.templates.resolve":
		var input struct {
			SiteID string `json:"siteId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		site, ok, readFailure := visibleSite(input.SiteID, false)
		if readFailure != nil {
			return immediate(*readFailure), true
		}
		if !ok {
			return fail(store.ErrComposeNotFound)
		}
		templates, err := s.store.ResolveComposeSiteTemplates(rc.Context, site.OrganizationID, site.ID)
		if err != nil {
			return fail(err)
		}
		return immediate(protocol.OK(request.ID, templates)), true
	case "compose.submissions.delete":
		var input struct {
			SiteID       string `json:"siteId"`
			SubmissionID string `json:"submissionId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		site, ok, readFailure := visibleSite(input.SiteID, true)
		if readFailure != nil {
			return immediate(*readFailure), true
		}
		if !ok || site.Status == "archived" {
			return fail(store.ErrComposeNotFound)
		}
		if err := s.store.DeleteComposeSubmission(rc.Context, site.OrganizationID, site.ID, strings.TrimSpace(input.SubmissionID)); err != nil {
			return fail(err)
		}
		return immediate(protocol.OK(request.ID, map[string]any{"deleted": true})), true
	case "compose.submissions.list":
		var input struct {
			SiteID string `json:"siteId"`
			Limit  int    `json:"limit"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		site, ok, readFailure := visibleSite(input.SiteID, true)
		if readFailure != nil {
			return immediate(*readFailure), true
		}
		if !ok || site.Status == "archived" {
			return fail(store.ErrComposeNotFound)
		}
		if input.Limit == 0 {
			input.Limit = 50
		}
		submissions, err := s.store.ListComposeSubmissions(rc.Context, site.OrganizationID, site.ID, input.Limit)
		if err != nil {
			return fail(err)
		}
		return immediate(protocol.OK(request.ID, map[string]any{"items": submissions})), true
	case "compose.publications.list", "compose.publications.publish", "compose.publications.unpublish", "compose.publications.restore":
		var input struct {
			SiteID                 string `json:"siteId"`
			ExpectedRevision       uint64 `json:"expectedRevision"`
			ExpectedActiveRevision uint64 `json:"expectedActiveRevision"`
			Revision               uint64 `json:"revision"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		site, ok, readFailure := visibleSite(input.SiteID, request.Method != "compose.publications.list")
		if readFailure != nil {
			return immediate(*readFailure), true
		}
		if !ok || site.Status == "archived" {
			return fail(store.ErrComposeNotFound)
		}
		switch request.Method {
		case "compose.publications.list":
			pubs, err := s.store.ListComposePublications(rc.Context, site.OrganizationID, site.ID)
			if err != nil {
				return fail(err)
			}
			return immediate(protocol.OK(request.ID, map[string]any{"items": pubs})), true
		case "compose.publications.publish":
			pub, err := s.store.BuildComposePublication(rc.Context, site.OrganizationID, site.ID, input.ExpectedRevision, input.ExpectedActiveRevision)
			if err != nil {
				return fail(err)
			}
			return immediate(protocol.OK(request.ID, store.ComposePublicationSummary{Revision: pub.Revision, Active: pub.Active, PageCount: len(pub.Pages), PublishedAt: pub.PublishedAt})), true
		case "compose.publications.unpublish":
			if err := s.store.UnpublishComposeSite(rc.Context, site.OrganizationID, site.ID, input.ExpectedActiveRevision); err != nil {
				return fail(err)
			}
			return immediate(protocol.OK(request.ID, map[string]any{"unpublished": true})), true
		case "compose.publications.restore":
			pub, err := s.store.RestoreComposePublication(rc.Context, site.OrganizationID, site.ID, input.Revision, input.ExpectedActiveRevision)
			if err != nil {
				return fail(err)
			}
			return immediate(protocol.OK(request.ID, pub)), true
		}
	case "compose.domains.list", "compose.domains.bind", "compose.domains.remove":
		var input struct {
			SiteID   string `json:"siteId"`
			DomainID string `json:"domainId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		site, ok, readFailure := visibleSite(input.SiteID, true)
		if readFailure != nil {
			return immediate(*readFailure), true
		}
		if !ok || site.Status == "archived" {
			return fail(store.ErrComposeNotFound)
		}
		switch request.Method {
		case "compose.domains.list":
			items, err := s.store.ListComposeDomains(rc, site.OrganizationID, site.ID)
			if err != nil {
				return fail(err)
			}
			return immediate(protocol.OK(request.ID, map[string]any{"items": items})), true
		case "compose.domains.bind":
			d, err := s.store.BindRegisteredComposeDomain(rc.Context, user.ID, site.OrganizationID, site.ID, input.DomainID)
			if err != nil {
				return fail(err)
			}
			return immediate(protocol.OK(request.ID, d)), true
		case "compose.domains.remove":
			if err := s.store.RemoveComposeDomain(rc.Context, site.OrganizationID, site.ID, input.DomainID); err != nil {
				return fail(err)
			}
			return immediate(protocol.OK(request.ID, map[string]any{"removed": true})), true
		}
	case "compose.sites.list":
		var input struct {
			OrganizationID string `json:"organizationId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		organizationID, denied := target(input.OrganizationID, false)
		if denied != nil {
			return immediate(*denied), true
		}
		items, err := s.store.ListComposeSites(rc, organizationID)
		if err != nil {
			return fail(err)
		}
		return immediate(protocol.OK(request.ID, map[string]any{"items": items})), true
	case "compose.sites.get":
		var input struct {
			SiteID string `json:"siteId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		site, ok, readFailure := visibleSite(input.SiteID, false)
		if readFailure != nil {
			return immediate(*readFailure), true
		}
		if !ok {
			return fail(store.ErrComposeNotFound)
		}
		return immediate(protocol.OK(request.ID, site)), true
	case "compose.sites.create":
		var input struct {
			OrganizationID string `json:"organizationId"`
			Name           string `json:"name"`
			Slug           string `json:"slug"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		org, denied := target(input.OrganizationID, true)
		if denied != nil {
			return immediate(*denied), true
		}
		site, err := s.store.CreateComposeSite(rc.Context, org, input.Name, input.Slug)
		if err != nil {
			return fail(err)
		}
		return immediate(protocol.OK(request.ID, site)), true
	case "compose.sites.chrome.update":
		var input struct {
			SiteID           string                  `json:"siteId"`
			Chrome           store.ComposeSiteChrome `json:"chrome"`
			ExpectedRevision uint64                  `json:"expectedRevision"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		site, ok, readFailure := visibleSite(input.SiteID, true)
		if readFailure != nil {
			return immediate(*readFailure), true
		}
		if !ok {
			return fail(store.ErrComposeNotFound)
		}
		updated, err := s.store.UpdateComposeSiteChrome(rc.Context, site.OrganizationID, site.ID, input.Chrome, input.ExpectedRevision)
		if err != nil {
			return fail(err)
		}
		return immediate(protocol.OK(request.ID, updated)), true
	case "compose.sites.templates.update":
		var input struct {
			SiteID           string                 `json:"siteId"`
			Templates        store.ComposeTemplates `json:"templates"`
			ExpectedRevision uint64                 `json:"expectedRevision"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		site, ok, readFailure := visibleSite(input.SiteID, true)
		if readFailure != nil {
			return immediate(*readFailure), true
		}
		if !ok {
			return fail(store.ErrComposeNotFound)
		}
		updated, err := s.store.UpdateComposeSiteTemplates(rc.Context, site.OrganizationID, site.ID, input.Templates, input.ExpectedRevision)
		if err != nil {
			return fail(err)
		}
		return immediate(protocol.OK(request.ID, updated)), true
	case "compose.sites.theme.update":
		var input struct {
			SiteID           string             `json:"siteId"`
			Theme            store.ComposeTheme `json:"theme"`
			ExpectedRevision uint64             `json:"expectedRevision"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		site, ok, readFailure := visibleSite(input.SiteID, true)
		if readFailure != nil {
			return immediate(*readFailure), true
		}
		if !ok {
			return fail(store.ErrComposeNotFound)
		}
		updated, err := s.store.UpdateComposeSiteTheme(rc.Context, site.OrganizationID, site.ID, input.Theme, input.ExpectedRevision)
		if err != nil {
			return fail(err)
		}
		return immediate(protocol.OK(request.ID, updated)), true
	case "compose.sites.update", "compose.sites.archive":
		var input struct {
			SiteID           string `json:"siteId"`
			Name             string `json:"name"`
			ExpectedRevision uint64 `json:"expectedRevision"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		site, ok, readFailure := visibleSite(input.SiteID, true)
		if readFailure != nil {
			return immediate(*readFailure), true
		}
		if !ok {
			return fail(store.ErrComposeNotFound)
		}
		updated, err := s.store.UpdateComposeSite(rc.Context, site.OrganizationID, site.ID, input.Name, input.ExpectedRevision, request.Method == "compose.sites.archive")
		if err != nil {
			return fail(err)
		}
		return immediate(protocol.OK(request.ID, updated)), true
	case "compose.pages.list":
		var input struct {
			SiteID string `json:"siteId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		site, ok, readFailure := visibleSite(input.SiteID, false)
		if readFailure != nil {
			return immediate(*readFailure), true
		}
		if !ok {
			return fail(store.ErrComposeNotFound)
		}
		if err := s.store.ValidateComposeSite(rc.Context, site.OrganizationID, site.ID); err != nil {
			return fail(err)
		}
		items, err := s.store.ListComposePages(rc, site.OrganizationID, site.ID)
		if err != nil {
			return fail(err)
		}
		return immediate(protocol.OK(request.ID, map[string]any{"items": items})), true
	case "compose.pages.get":
		var input struct {
			SiteID string `json:"siteId"`
			PageID string `json:"pageId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		site, ok, readFailure := visibleSite(input.SiteID, false)
		if readFailure != nil {
			return immediate(*readFailure), true
		}
		if !ok {
			return fail(store.ErrComposeNotFound)
		}
		page, ok, readErr := s.store.ComposePageByID(rc, site.OrganizationID, site.ID, strings.TrimSpace(input.PageID))
		if readErr != nil {
			return fail(readErr)
		}
		if !ok {
			return fail(store.ErrComposeNotFound)
		}
		return immediate(protocol.OK(request.ID, page)), true
	case "compose.pages.seo.update":
		var input struct {
			SiteID           string           `json:"siteId"`
			PageID           string           `json:"pageId"`
			SEO              store.ComposeSEO `json:"seo"`
			ExpectedRevision uint64           `json:"expectedRevision"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		site, ok, readFailure := visibleSite(input.SiteID, true)
		if readFailure != nil {
			return immediate(*readFailure), true
		}
		if !ok {
			return fail(store.ErrComposeNotFound)
		}
		updated, err := s.store.UpdateComposePageSEO(rc.Context, site.OrganizationID, site.ID, input.PageID, input.SEO, input.ExpectedRevision)
		if err != nil {
			return fail(err)
		}
		return immediate(protocol.OK(request.ID, updated)), true
	case "compose.sites.media.update":
		var input struct {
			SiteID           string                    `json:"siteId"`
			Media            []store.ComposeMediaAsset `json:"media"`
			ExpectedRevision uint64                    `json:"expectedRevision"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		site, ok, readFailure := visibleSite(input.SiteID, true)
		if readFailure != nil {
			return immediate(*readFailure), true
		}
		if !ok {
			return fail(store.ErrComposeNotFound)
		}
		updated, err := s.store.UpdateComposeMediaCatalog(rc.Context, site.OrganizationID, site.ID, input.Media, input.ExpectedRevision)
		if err != nil {
			return fail(err)
		}
		return immediate(protocol.OK(request.ID, updated)), true
	case "compose.pages.create":
		var input struct {
			SiteID   string          `json:"siteId"`
			Path     string          `json:"path"`
			Title    string          `json:"title"`
			Document json.RawMessage `json:"document"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		site, ok, readFailure := visibleSite(input.SiteID, true)
		if readFailure != nil {
			return immediate(*readFailure), true
		}
		if !ok {
			return fail(store.ErrComposeNotFound)
		}
		page, err := s.store.CreateComposePage(rc.Context, site.OrganizationID, site.ID, input.Path, input.Title, input.Document)
		if err != nil {
			return fail(err)
		}
		return immediate(protocol.OK(request.ID, page)), true
	case "compose.pages.update":
		var input struct {
			SiteID           string          `json:"siteId"`
			PageID           string          `json:"pageId"`
			Title            string          `json:"title"`
			Document         json.RawMessage `json:"document"`
			ExpectedRevision uint64          `json:"expectedRevision"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		site, ok, readFailure := visibleSite(input.SiteID, true)
		if readFailure != nil {
			return immediate(*readFailure), true
		}
		if !ok {
			return fail(store.ErrComposeNotFound)
		}
		page, err := s.store.UpdateComposePage(rc.Context, site.OrganizationID, site.ID, input.PageID, input.Title, input.Document, input.ExpectedRevision)
		if err != nil {
			return fail(err)
		}
		return immediate(protocol.OK(request.ID, page)), true
	case "compose.pages.archive":
		var input struct {
			SiteID           string `json:"siteId"`
			PageID           string `json:"pageId"`
			ExpectedRevision uint64 `json:"expectedRevision"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		site, ok, readFailure := visibleSite(input.SiteID, true)
		if readFailure != nil {
			return immediate(*readFailure), true
		}
		if !ok {
			return fail(store.ErrComposeNotFound)
		}
		archived, err := s.store.ArchiveComposePage(rc.Context, site.OrganizationID, site.ID, input.PageID, input.ExpectedRevision)
		if err != nil {
			return fail(err)
		}
		return immediate(protocol.OK(request.ID, archived)), true
	case "compose.pages.revisions":
		var input struct {
			SiteID string `json:"siteId"`
			PageID string `json:"pageId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		site, ok, readFailure := visibleSite(input.SiteID, false)
		if readFailure != nil {
			return immediate(*readFailure), true
		}
		if !ok {
			return fail(store.ErrComposeNotFound)
		}
		_, ok, readErr := s.store.ComposePageByID(rc, site.OrganizationID, site.ID, input.PageID)
		if readErr != nil {
			return fail(readErr)
		}
		if !ok {
			return fail(store.ErrComposeNotFound)
		}
		items, err := s.store.ListComposePageRevisions(rc, site.OrganizationID, site.ID, input.PageID)
		if err != nil {
			return fail(err)
		}
		return immediate(protocol.OK(request.ID, map[string]any{"items": items})), true
	}
	return dispatchResult{}, false
}
