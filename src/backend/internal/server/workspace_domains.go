package server

import (
	"context"
	"fmt"
	"nelvi/internal/authz"
	"net"
	"net/http"
	"net/url"
	"strings"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

func (s *Server) workspaceHostDomain(ctx context.Context, host string) (store.WorkspaceDomain, bool, bool, error) {
	if isAdminWorkspace(ctx) {
		_, err := canonicalBasicWorkspaceHost(host)
		return store.WorkspaceDomain{}, false, err == nil, nil
	}
	managed, found, err := s.store.ManagedDomainByHost(ctx, host)
	if err != nil {
		return store.WorkspaceDomain{}, false, false, err
	}
	if found {
		if (managed.Purpose == "" || managed.Purpose == "workspace") && managed.Status == "verified" {
			return managed, true, true, nil
		}
		return store.WorkspaceDomain{}, false, false, nil
	}
	// Enterprise consumer ingress is never bootstrapped by an unknown host.
	if s.isConsumerWorkspace(ctx) {
		return store.WorkspaceDomain{}, false, false, nil
	}
	// Basic does not require a registered login domain. Keep known Compose-only
	// and unverified domain reservations disjoint from Workspace routes.
	edition, err := s.store.Edition(ctx)
	if err != nil {
		return store.WorkspaceDomain{}, false, false, err
	}
	if edition == store.EditionBasic {
		_, err := canonicalBasicWorkspaceHost(host)
		return store.WorkspaceDomain{}, false, err == nil, nil
	}
	// An unknown Host is only accepted after verifying that no active login policy exists.
	domains, err := s.store.ListWorkspaceLoginDomains(ctx)
	if err != nil {
		return store.WorkspaceDomain{}, false, false, err
	}
	for _, item := range domains {
		if item.Status == "verified" {
			return store.WorkspaceDomain{}, false, false, nil
		}
	}
	return store.WorkspaceDomain{}, false, true, nil
}

func (s *Server) workspaceHostAllows(ctx context.Context, host, orgID string) (bool, error) {
	domain, bound, recognized, err := s.workspaceHostDomain(ctx, host)
	if err != nil || !recognized {
		return false, err
	}
	if !bound {
		return true, nil
	}
	return s.store.WorkspaceDomainAllowsOrganization(ctx, domain, orgID)
}

func (s *Server) workspaceHostOrganizations(ctx context.Context, host, userID string) ([]store.Organization, error) {
	all, err := s.store.ListUserOrganizations(ctx, userID)
	if err != nil {
		return nil, err
	}
	allowed := make([]store.Organization, 0, len(all))
	// Verify host even with no organization memberships, rather than hiding a domain outage.
	domain, bound, recognized, err := s.workspaceHostDomain(ctx, host)
	if err != nil {
		return nil, err
	}
	if !recognized {
		return allowed, nil
	}
	for _, org := range all {
		if !bound {
			allowed = append(allowed, org)
			continue
		}
		permits, err := s.store.WorkspaceDomainAllowsOrganization(ctx, domain, org.ID)
		if err != nil {
			return nil, err
		}
		if permits {
			allowed = append(allowed, org)
		}
	}
	return allowed, nil
}

func (s *Server) workspaceHostLoginOrganization(ctx context.Context, host, userID string) (string, error) {
	available, err := s.workspaceHostOrganizations(ctx, host, userID)
	if err != nil || len(available) == 0 {
		return "", err
	}
	// Keep the installed primary tenant selection for platform-root users.
	assignment, ok, err := s.store.OrganizationAssignment(ctx, userID)
	if err != nil {
		return "", err
	}
	if !isAdminWorkspace(ctx) && ok && assignment.OrganizationID == store.DefaultOrganizationID {
		domain, found, err := s.store.WorkspaceDomainByHost(ctx, host)
		if err != nil {
			return "", err
		}
		if found && domain.BrandingOrganizationID != "" {
			for _, org := range available {
				if org.ID == domain.BrandingOrganizationID {
					return org.ID, nil
				}
			}
		}
	}
	if ok {
		for _, org := range available {
			if org.ID == assignment.OrganizationID {
				return org.ID, nil
			}
		}
	}
	return available[0].ID, nil
}

func (s *Server) workspaceHostSummary(ctx context.Context, host string, user store.PublicUser) (WorkspaceHostView, error) {
	memberships, err := s.workspaceHostOrganizations(ctx, host, user.ID)
	if err != nil {
		return WorkspaceHostView{}, err
	}
	var current *store.Organization
	for i, org := range memberships {
		if org.ID == user.OrganizationID {
			current = &memberships[i]
			break
		}
	}
	return WorkspaceHostView{Current: current, Organizations: memberships, SelectionRequired: current == nil && len(memberships) != 0}, nil
}

func domainCanManageIn(authority store.AuthorizationSnapshot, owner string) bool {
	if !authority.Found {
		return false
	}
	user := authority.User
	if platformRootAdmin(user) {
		return true
	}
	return user.OrganizationRole == "admin" && authz.DecideSnapshot(authority, "nelvi.organizations.manage").Allowed && authority.OrganizationSubtree[owner] && authority.DomainDelegation.Manage
}

func domainCanShareExternalIn(authority store.AuthorizationSnapshot) bool {
	return authority.Found && (platformRootAdmin(authority.User) || authority.DomainDelegation.AllowExternalOrganizations)
}

func domainAllowedToConfigureIn(authority store.AuthorizationSnapshot, d store.WorkspaceDomain) bool {
	if !domainCanManageIn(authority, d.OwnerOrganizationID) {
		return false
	}
	if !domainCanShareExternalIn(authority) {
		if d.AccessMode == "all" {
			return false
		}
		for _, id := range d.AllowedOrganizationIDs {
			if !authority.OrganizationSubtree[id] {
				return false
			}
		}
		if d.BrandingOrganizationID != "" && !authority.OrganizationSubtree[d.BrandingOrganizationID] {
			return false
		}
	}
	return true
}

func domainIDs(text string) []string {
	out, seen := []string{}, map[string]bool{}
	for _, raw := range strings.Split(text, ",") {
		id := strings.TrimSpace(raw)
		if id != "" && !seen[id] {
			out = append(out, id)
			seen[id] = true
		}
	}
	return out
}

func mergeDomainIDs(values []string, text string) []string {
	values = append(append([]string(nil), values...), domainIDs(text)...)
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, raw := range values {
		id := strings.TrimSpace(raw)
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func (s *Server) dispatchWorkspaceDomains(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	r := rc.request
	if !strings.HasPrefix(r.Method, "organizations.domains.") {
		return dispatchResult{}, false
	}
	authority, err := s.actorAuthority(rc.Context, user)
	if err != nil {
		return immediate(stateFailure(r.ID, err)), true
	}
	if !authority.Found {
		return immediate(permissionDenied(r.ID, "nelvi.organizations.domains.manage")), true
	}
	user = authority.User
	switch r.Method {
	case "organizations.domains.list":
		values := []WorkspaceDomainView{}
		domains, readErr := s.store.ListWorkspaceDomains(rc.Context)
		if readErr != nil {
			return immediate(stateFailure(r.ID, readErr)), true
		}
		for _, d := range domains {
			canManage := domainCanManageIn(authority, d.OwnerOrganizationID)
			shared := false
			if user.OrganizationID != "" {
				var shareErr error
				shared, shareErr = s.store.ManagedDomainAvailableToOrganization(rc.Context, d.ID, user.OrganizationID)
				if shareErr != nil {
					return immediate(stateFailure(r.ID, shareErr)), true
				}
			}
			if canManage || shared {
				item := WorkspaceDomainView{
					ID: d.ID, Hostname: d.Hostname, OwnerOrganizationID: d.OwnerOrganizationID,
					Purpose: d.Purpose, AccessMode: d.AccessMode, AllowedOrganizationIDs: d.AllowedOrganizationIDs,
					IncludeDescendants: d.IncludeDescendants, ComposeAudienceMode: d.ComposeAudienceMode,
					AllowedUserIDs: d.AllowedUserIDs, AllowedGroupIDs: d.AllowedGroupIDs,
					BrandingOrganizationID: d.BrandingOrganizationID, ShowOrganizationSelector: d.ShowOrganizationSelector,
					Status: d.Status, VerificationToken: d.VerificationToken, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
					CanManage: canManage,
				}
				if !canManage {
					// Shared organizations can see the domain's existence and status,
					// but not its DNS proof or the owner's user/group grant list.
					item.AllowedOrganizationIDs = []string{}
					item.AllowedUserIDs = []string{}
					item.AllowedGroupIDs = []string{}
					item.ComposeAudienceMode = ""
					item.VerificationToken = ""
				}
				values = append(values, item)
			}
		}
		delegation := authority.DomainDelegation
		canManage := domainCanManageIn(authority, user.OrganizationID)
		canShare := domainCanShareExternalIn(authority)
		return immediate(protocol.OK(r.ID, WorkspaceDomainListView{Items: values, Delegation: delegation, CanManage: canManage, CanShareExternal: canShare})), true
	case "organizations.domains.audience.options":
		canManage := domainCanManageIn(authority, user.HomeOrganizationID)
		if !canManage {
			return immediate(permissionDenied(r.ID, "nelvi.organizations.domains.manage")), true
		}
		organizations, readErr := s.hierarchyOrganizations(rc.Context, user)
		if readErr != nil {
			return immediate(stateFailure(r.ID, readErr)), true
		}
		canShare := domainCanShareExternalIn(authority)
		if canShare {
			organizations, readErr = s.store.ListOrganizations(rc.Context)
			if readErr != nil {
				return immediate(stateFailure(r.ID, readErr)), true
			}
		}
		users := []DomainAudienceUserView{}
		groups := []store.Group{}
		for _, org := range organizations {
			assignments, readErr := s.store.ListOrganizationAssignments(rc.Context, org.ID)
			if readErr != nil {
				return immediate(stateFailure(r.ID, readErr)), true
			}
			for _, assignment := range assignments {
				member, ok, identityErr := s.store.UserByID(rc.Context, assignment.UserID)
				if identityErr != nil {
					return immediate(stateFailure(r.ID, identityErr)), true
				}
				if !ok {
					continue
				}
				users = append(users, DomainAudienceUserView{ID: member.ID, Username: member.Username, DisplayName: member.DisplayName, OrganizationID: org.ID, OrganizationName: org.Name})
			}
			orgGroups, readErr := s.store.ListOrganizationGroups(rc.Context, org.ID)
			if readErr != nil {
				return immediate(stateFailure(r.ID, readErr)), true
			}
			groups = append(groups, orgGroups...)
		}
		return immediate(protocol.OK(r.ID, DomainAudienceOptionsView{Organizations: organizations, Users: users, Groups: groups})), true
	case "organizations.domains.available-for-compose":
		orgID := strings.TrimSpace(user.OrganizationID)
		var orgCondition1 bool
		var orgReadErr1 error
		orgCondition1 = orgID == ""
		if !orgCondition1 {
			orgCondition1, orgReadErr1 = s.organizationScopeAllowed(rc.Context, user, orgID)
			if orgReadErr1 != nil {
				return immediate(stateFailure(r.ID, orgReadErr1)), true
			}
			orgCondition1 = !orgCondition1
		}
		if orgCondition1 {
			return immediate(permissionDenied(r.ID, "nelvi.organizations.read")), true
		}
		items := []map[string]any{}
		domains, readErr := s.store.ListComposeAvailableDomains(rc.Context, user.ID, orgID)
		if readErr != nil {
			return immediate(stateFailure(r.ID, readErr)), true
		}
		for _, d := range domains {
			items = append(items, map[string]any{"id": d.ID, "hostname": d.Hostname, "status": d.Status, "ownerOrganizationId": d.OwnerOrganizationID})
		}
		return immediate(protocol.OK(r.ID, map[string]any{"items": items})), true
	case "organizations.domains.save":
		var input struct {
			ID                         string   `json:"id"`
			Hostname                   string   `json:"hostname"`
			OwnerOrganizationID        string   `json:"ownerOrganizationId"`
			Purpose                    string   `json:"purpose"`
			AccessMode                 string   `json:"accessMode"`
			AllowedOrganizationIDs     []string `json:"allowedOrganizationIds"`
			AllowedOrganizationIdsText string   `json:"allowedOrganizationIdsText"`
			IncludeDescendants         bool     `json:"includeDescendants"`
			ComposeAudienceMode        string   `json:"composeAudienceMode"`
			AllowedUserIDs             []string `json:"allowedUserIds"`
			AllowedUserIDsText         string   `json:"allowedUserIdsText"`
			AllowedGroupIDs            []string `json:"allowedGroupIds"`
			AllowedGroupIDsText        string   `json:"allowedGroupIdsText"`
			BrandingOrganizationID     string   `json:"brandingOrganizationId"`
			ShowOrganizationSelector   bool     `json:"showOrganizationSelector"`
		}
		if err := decode(r.Params, &input); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		owner := strings.TrimSpace(input.OwnerOrganizationID)
		if owner == "" {
			owner = user.OrganizationID
		}
		d := store.WorkspaceDomain{ID: strings.TrimSpace(input.ID), Hostname: input.Hostname, OwnerOrganizationID: owner, Purpose: strings.ToLower(strings.TrimSpace(input.Purpose)), AccessMode: strings.ToLower(strings.TrimSpace(input.AccessMode)), AllowedOrganizationIDs: mergeDomainIDs(input.AllowedOrganizationIDs, input.AllowedOrganizationIdsText), IncludeDescendants: input.IncludeDescendants, ComposeAudienceMode: strings.ToLower(strings.TrimSpace(input.ComposeAudienceMode)), AllowedUserIDs: mergeDomainIDs(input.AllowedUserIDs, input.AllowedUserIDsText), AllowedGroupIDs: mergeDomainIDs(input.AllowedGroupIDs, input.AllowedGroupIDsText), BrandingOrganizationID: strings.TrimSpace(input.BrandingOrganizationID), ShowOrganizationSelector: input.ShowOrganizationSelector}
		canConfigure := domainAllowedToConfigureIn(authority, d)
		if !canConfigure {
			return immediate(permissionDenied(r.ID, "nelvi.organizations.domains.manage")), true
		}
		if d.ID != "" {
			original, ok, readErr := s.store.WorkspaceDomainByID(rc.Context, d.ID)
			if readErr != nil {
				return immediate(stateFailure(r.ID, readErr)), true
			}
			if !ok {
				return immediate(notFound(r.ID, "DOMAIN_NOT_FOUND", "Domain wurde nicht gefunden")), true
			}
			canManage := domainCanManageIn(authority, original.OwnerOrganizationID)
			if !canManage {
				return immediate(permissionDenied(r.ID, "nelvi.organizations.domains.manage")), true
			}
		}
		if d.ID != "" {
			allowed, readErr := s.store.CanDisableLastRootDomain(rc.Context, d.ID, &d)
			if readErr != nil {
				return immediate(stateFailure(r.ID, readErr)), true
			}
			if !allowed {
				return immediate(applicationError(r.ID, "LAST_ADMIN_DOMAIN", store.ErrWorkspaceDomainInvalid)), true
			}
		}
		saved, err := s.store.SaveWorkspaceDomain(rc.Context, d)
		if err != nil {
			return immediate(applicationError(r.ID, "DOMAIN_SAVE_FAILED", err)), true
		}
		return immediate(protocol.OK(r.ID, saved)), true
	case "organizations.domains.access.update":
		var input struct {
			ID                       string   `json:"id"`
			AccessMode               string   `json:"accessMode"`
			AllowedOrganizationIDs   []string `json:"allowedOrganizationIds"`
			AllowedOrganizationText  string   `json:"allowedOrganizationIdsText"`
			IncludeDescendants       bool     `json:"includeDescendants"`
			ComposeAudienceMode      string   `json:"composeAudienceMode"`
			AllowedUserIDs           []string `json:"allowedUserIds"`
			AllowedUserIDsText       string   `json:"allowedUserIdsText"`
			AllowedGroupIDs          []string `json:"allowedGroupIds"`
			AllowedGroupIDsText      string   `json:"allowedGroupIdsText"`
			BrandingOrganizationID   string   `json:"brandingOrganizationId"`
			ShowOrganizationSelector bool     `json:"showOrganizationSelector"`
		}
		if err := decode(r.Params, &input); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		d, ok, readErr := s.store.WorkspaceDomainByID(rc.Context, strings.TrimSpace(input.ID))
		if readErr != nil {
			return immediate(stateFailure(r.ID, readErr)), true
		}
		if !ok {
			return immediate(notFound(r.ID, "DOMAIN_NOT_FOUND", "Domain wurde nicht gefunden")), true
		}
		d.AccessMode = strings.ToLower(strings.TrimSpace(input.AccessMode))
		d.AllowedOrganizationIDs = mergeDomainIDs(input.AllowedOrganizationIDs, input.AllowedOrganizationText)
		d.IncludeDescendants = input.IncludeDescendants
		d.ComposeAudienceMode = strings.ToLower(strings.TrimSpace(input.ComposeAudienceMode))
		d.AllowedUserIDs = mergeDomainIDs(input.AllowedUserIDs, input.AllowedUserIDsText)
		d.AllowedGroupIDs = mergeDomainIDs(input.AllowedGroupIDs, input.AllowedGroupIDsText)
		d.BrandingOrganizationID = strings.TrimSpace(input.BrandingOrganizationID)
		d.ShowOrganizationSelector = input.ShowOrganizationSelector
		canConfigure := domainAllowedToConfigureIn(authority, d)
		if !canConfigure {
			return immediate(permissionDenied(r.ID, "nelvi.organizations.domains.manage")), true
		}
		saved, err := s.store.SaveWorkspaceDomain(rc.Context, d)
		if err != nil {
			return immediate(applicationError(r.ID, "DOMAIN_ACCESS_UPDATE_FAILED", err)), true
		}
		return immediate(protocol.OK(r.ID, saved)), true
	case "organizations.domains.verify", "organizations.domains.delete":
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(r.Params, &input); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		d, ok, readErr := s.store.WorkspaceDomainByID(rc.Context, strings.TrimSpace(input.ID))
		if readErr != nil {
			return immediate(stateFailure(r.ID, readErr)), true
		}
		if !ok {
			return immediate(notFound(r.ID, "DOMAIN_NOT_FOUND", "Domain wurde nicht gefunden")), true
		}
		canManage := domainCanManageIn(authority, d.OwnerOrganizationID)
		if !canManage {
			return immediate(permissionDenied(r.ID, "nelvi.organizations.domains.manage")), true
		}
		if r.Method == "organizations.domains.delete" {
			allowed, readErr := s.store.CanDisableLastRootDomain(rc.Context, d.ID, nil)
			if readErr != nil {
				return immediate(stateFailure(r.ID, readErr)), true
			}
			if !allowed {
				return immediate(applicationError(r.ID, "LAST_ADMIN_DOMAIN", store.ErrWorkspaceDomainInvalid)), true
			}
			if err := s.store.DeleteWorkspaceDomain(rc.Context, d.ID); err != nil {
				return immediate(applicationError(r.ID, "DOMAIN_DELETE_FAILED", err)), true
			}
			return immediate(protocol.OK(r.ID, map[string]any{"deleted": true})), true
		}
		verified, err := s.store.VerifyWorkspaceDomain(rc.Context, d.ID, net.DefaultResolver.LookupTXT)
		if err != nil {
			if response, ok := persistenceResponse(r.ID, err); ok {
				return immediate(response), true
			}
			return immediate(applicationError(r.ID, "DOMAIN_VERIFY_FAILED", err)), true
		}
		return immediate(protocol.OK(r.ID, verified)), true
	case "organizations.domains.delegations.list":
		canManage := domainCanManageIn(authority, user.HomeOrganizationID)
		if !canManage {
			return immediate(permissionDenied(r.ID, "nelvi.organizations.domains.manage")), true
		}
		result := []store.WorkspaceDomainDelegation{}
		grants, readErr := s.store.ListWorkspaceDomainDelegations(rc.Context)
		if readErr != nil {
			return immediate(stateFailure(r.ID, readErr)), true
		}
		for _, grant := range grants {
			inTree := authority.OrganizationSubtree[grant.OrganizationID]
			if platformRootAdmin(user) || inTree {
				result = append(result, grant)
			}
		}
		return immediate(protocol.OK(r.ID, map[string]any{"items": result})), true
	case "organizations.domains.delegations.set":
		var input store.WorkspaceDomainDelegation
		if err := decode(r.Params, &input); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		target := strings.TrimSpace(input.OrganizationID)
		if !platformRootAdmin(user) {
			canManage := domainCanManageIn(authority, user.HomeOrganizationID)
			canShare := domainCanShareExternalIn(authority)
			inTree := authority.OrganizationSubtree[target]
			if !canManage || target == user.HomeOrganizationID || !inTree || (input.AllowExternalOrganizations && !canShare) {
				return immediate(permissionDenied(r.ID, "nelvi.organizations.domains.delegate")), true
			}
		}
		grant, err := s.store.SetWorkspaceDomainDelegation(rc.Context, input)
		if err != nil {
			return immediate(applicationError(r.ID, "DOMAIN_DELEGATION_FAILED", err)), true
		}
		return immediate(protocol.OK(r.ID, grant)), true
	}
	return dispatchResult{}, false
}

// The public metadata method is intentionally read-only and does not reveal
// login credentials. Host is a captured WebSocket HTTP authority, not RPC input.
func (s *Server) workspaceDomainPublic(ctx context.Context, host string) (map[string]any, error) {
	d, found, recognized, err := s.workspaceHostDomain(ctx, host)
	if err != nil {
		return nil, err
	}
	if !found {
		return map[string]any{"configured": false, "recognized": recognized, "accessKind": s.workspaceAccessKind(ctx)}, nil
	}
	branding := map[string]any{}
	if d.BrandingOrganizationID != "" {
		org, ok, err := s.store.OrganizationByID(ctx, d.BrandingOrganizationID)
		if err != nil {
			return nil, err
		}
		if ok {
			overlay, err := s.organizationBranding(ctx, org.ID)
			if err != nil {
				return nil, err
			}
			logoURL, err := s.organizationLogoDataURL(ctx, overlay.LogoFileID)
			if err != nil {
				return nil, err
			}
			branding = map[string]any{"organizationName": org.Name, "accentColor": overlay.AccentColor, "defaultBackgroundColor": overlay.BackgroundColor, "organizationLogoUrl": logoURL}
		}
	}
	return map[string]any{"branding": branding, "configured": true, "recognized": true, "accessKind": s.workspaceAccessKind(ctx), "hostname": d.Hostname, "accessMode": d.AccessMode, "allowedOrganizationIds": d.AllowedOrganizationIDs, "includeDescendants": d.IncludeDescendants, "brandingOrganizationId": d.BrandingOrganizationID, "showOrganizationSelector": d.ShowOrganizationSelector}, nil
}

// Let unit tests provide deterministic DNS lookup without a separate network
// service or changing existing Compose DNS verification contracts.
func (s *Server) workspaceDomainHTTPGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, systemSurfaceGatewayPrefix) {
			// The dedicated origin is checked by the authenticated gateway,
			// not by Workspace login-domain policies.
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/health/live" || r.URL.Path == "/health/ready" || r.URL.Path == "/healthz" || r.URL.Path == "/readyz" || r.URL.Path == "/metrics" || strings.HasPrefix(r.URL.Path, "/_nelvi/internal/") {
			next.ServeHTTP(w, r)
			return
		}
		// Public consumer requests reach the primary listener through the same
		// authenticated gateway as Admin. Internal service routes above
		// retain their own service authentication contract.
		if s.isConsumerWorkspace(r.Context()) && !s.trustedWorkspaceProxy(r) {
			http.NotFound(w, r)
			return
		}
		_, _, recognized, err := s.workspaceHostDomain(r.Context(), r.Host)
		if err != nil {
			http.Error(w, "state unavailable", http.StatusServiceUnavailable)
			return
		}
		if !recognized {
			http.Error(w, "unbekannte Workspace-Domain", http.StatusMisdirectedRequest)
			return
		}
		// The Consumer upstream is intended for a TLS-terminating edge.
		// In particular, the generic WebSocket same-host policy must not
		// permit a plain HTTP browser to submit credentials here. Preserve
		// the existing exact origin allowlist for official desktop clients.
		if s.isConsumerWorkspace(r.Context()) {
			if origin, err := url.Parse(r.Header.Get("Origin")); err == nil && strings.EqualFold(origin.Scheme, "http") {
				http.Error(w, "HTTPS required for Consumer Workspace", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// installWorkspaceHost validates the operator-supplied origin, never using an
// untrusted X-Forwarded-Host or request-supplied organization identifier.
// Basic accepts ordinary single-label LAN hostnames as well as canonical IP
// and DNS authorities. Managed domains retain their stricter existing grammar.
func canonicalBasicWorkspaceHost(authority string) (string, error) {
	if len(authority) == 0 || len(authority) > 253 || strings.ContainsAny(authority, "/\\@?#% \t\r\n") || strings.HasSuffix(authority, ":") {
		return "", store.ErrComposeInvalid
	}
	if host, err := store.CanonicalComposeHost(authority); err == nil {
		return host, nil
	}
	u, err := url.Parse("http://" + authority)
	if err != nil || u.Host != authority || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", store.ErrComposeInvalid
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" || strings.Contains(host, ":") || net.ParseIP(host) != nil {
		return "", store.ErrComposeInvalid
	}
	// The managed-domain validator excludes single-label and .local names.
	// Validate their DNS labels and port under a synthetic reserved suffix;
	// never store that suffix or treat the hostname as a verified domain.
	check := host + ".invalid"
	if u.Port() != "" {
		check += ":" + u.Port()
	}
	if _, err := store.CanonicalComposeHost(check); err != nil {
		return "", err
	}
	return strings.ToLower(authority), nil
}

func installWorkspaceHost(origin string, basic ...bool) (string, bool, error) {
	if strings.TrimSpace(origin) == "" {
		return "", false, nil
	}
	u, err := url.Parse(origin)
	if err != nil || u.User != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", false, fmt.Errorf("invalid NELVI_WORKSPACE_PUBLIC_ORIGIN")
	}
	allowBasic := len(basic) == 1 && basic[0]
	host, err := store.CanonicalComposeHost(u.Host)
	if allowBasic {
		host, err = canonicalBasicWorkspaceHost(u.Host)
	}
	if err != nil {
		return "", false, fmt.Errorf("invalid NELVI_WORKSPACE_PUBLIC_ORIGIN: %w", err)
	}
	hostname := u.Hostname()
	loopback := strings.EqualFold(hostname, "localhost") || (net.ParseIP(hostname) != nil && net.ParseIP(hostname).IsLoopback())
	if u.Scheme != "https" && !loopback && !allowBasic {
		return "", false, fmt.Errorf("NELVI_WORKSPACE_PUBLIC_ORIGIN must use HTTPS for public domains")
	}
	return host, !loopback, nil
}
