package server

import (
	"context"
	"errors"
	"strings"

	"nelvi/internal/narstore"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

func organizationAdmin(user store.PublicUser) bool {
	return technicalAdmin(user) || user.OrganizationRole == "admin"
}

func (s *Server) organizationTarget(ctx context.Context, user store.PublicUser, requested string, manage bool) (string, *protocol.Response) {
	id := strings.TrimSpace(requested)
	if id == "" {
		id = strings.TrimSpace(user.OrganizationID)
	}
	if id == "" {
		r := protocol.FailWith("", protocol.Error{Code: "ORGANIZATION_REQUIRED", Message: "Bitte zuerst eine Organisation auswählen.", Category: "authentication", Retryable: false})
		return "", &r
	}
	_, ok, readErr := s.store.OrganizationByID(ctx, id)
	if readErr != nil {
		r := stateFailure("", readErr)
		return "", &r
	}
	if !ok {
		r := protocol.FailWith("", protocol.Error{Code: "ORGANIZATION_NOT_FOUND", Message: "Organisation wurde nicht gefunden.", Category: "not_found", Retryable: false})
		return "", &r
	}
	authority, readErr := s.store.AuthorizationSnapshot(ctx, user.ID, id, "")
	if readErr != nil {
		r := stateFailure("", readErr)
		return "", &r
	}
	if !authority.Found {
		r := permissionDenied("", "nelvi.organizations.read")
		return "", &r
	}
	if manage && !organizationAdmin(authority.User) {
		r := permissionDenied("", "nelvi.organizations.manage")
		return "", &r
	}
	return id, nil
}

func (s *Server) organizationScopeAllowed(ctx context.Context, user store.PublicUser, organizationID string) (bool, error) {
	organizationID = strings.TrimSpace(organizationID)
	if organizationID == "" {
		return false, nil
	}
	_, ok, err := s.store.CanAccessOrganization(ctx, user.ID, organizationID)
	return ok, err
}

func (s *Server) principalScopeAllowed(ctx context.Context, user store.PublicUser, principalID string) (bool, error) {
	principalID = strings.TrimSpace(principalID)
	if principalID == "" {
		return false, nil
	}
	return s.store.PrincipalScopeAllowed(ctx, user.ID, principalID)
}

func withRequestID(response *protocol.Response, id string) *protocol.Response {
	if response == nil {
		return nil
	}
	response.ID = id
	return response
}

func (s *Server) hierarchyOrganizations(ctx context.Context, user store.PublicUser) ([]store.Organization, error) {
	return s.store.HierarchyOrganizations(ctx, user.ID)
}

func (s *Server) organizationPathForUser(ctx context.Context, user store.PublicUser, organizationID string) ([]store.Organization, error) {
	path, err := s.store.OrganizationPath(ctx, organizationID)
	if err != nil {
		return nil, err
	}
	home := strings.TrimSpace(user.HomeOrganizationID)
	for i, org := range path {
		if org.ID == home {
			return append([]store.Organization(nil), path[i:]...), nil
		}
	}
	return nil, nil
}

func (s *Server) organizationHierarchyPayload(ctx context.Context, user store.PublicUser) (OrganizationHierarchyView, error) {
	organizations, err := s.hierarchyOrganizations(ctx, user)
	if err != nil {
		return OrganizationHierarchyView{}, err
	}
	byID := make(map[string]store.Organization, len(organizations))
	childCount := map[string]int{}
	for _, org := range organizations {
		byID[org.ID] = org
		if org.ParentOrganizationID != "" {
			childCount[org.ParentOrganizationID]++
		}
	}
	items := make([]OrganizationHierarchyItemView, 0, len(organizations))
	for _, org := range organizations {
		path, err := s.organizationPathForUser(ctx, user, org.ID)
		if err != nil {
			return OrganizationHierarchyView{}, err
		}
		pathNames := make([]string, 0, len(path))
		for _, part := range path {
			pathNames = append(pathNames, part.Name)
		}
		parentName := ""
		if parent, ok := byID[org.ParentOrganizationID]; ok {
			parentName = parent.Name
		}
		assignments, err := s.store.ListOrganizationAssignments(ctx, org.ID)
		if err != nil {
			return OrganizationHierarchyView{}, err
		}
		directUsers := len(assignments)
		descendants, err := s.store.OrganizationDescendantCount(ctx, org.ID)
		if err != nil {
			return OrganizationHierarchyView{}, err
		}
		inTree, err := s.store.OrganizationInSubtree(ctx, org.ID, user.HomeOrganizationID)
		if err != nil {
			return OrganizationHierarchyView{}, err
		}
		parentInTree, err := s.store.OrganizationInSubtree(ctx, org.ParentOrganizationID, user.HomeOrganizationID)
		if err != nil {
			return OrganizationHierarchyView{}, err
		}
		canManage := technicalAdmin(user) || (org.Enabled && user.OrganizationRole == "admin" && inTree)
		canMove := canManage && org.ID != store.DefaultOrganizationID && !org.System && org.Enabled && (technicalAdmin(user) || org.ID != user.HomeOrganizationID)
		canArchive := canManage && org.ID != store.DefaultOrganizationID && !org.System && org.Enabled && childCount[org.ID] == 0 && directUsers == 0 && (technicalAdmin(user) || org.ID != user.HomeOrganizationID)
		canRestore := !org.Enabled && org.ID != store.DefaultOrganizationID && !org.System && (technicalAdmin(user) || (org.ParentOrganizationID != "" && parentInTree && user.OrganizationRole == "admin"))
		item := OrganizationHierarchyItemView{
			ID: org.ID, ParentOrganizationID: org.ParentOrganizationID, Slug: org.Slug, Name: org.Name,
			Enabled: org.Enabled, System: org.System, ArchivedAt: org.ArchivedAt, CreatedAt: org.CreatedAt, UpdatedAt: org.UpdatedAt,
			Depth: max(0, len(path)-1), Path: path, PathLabel: strings.Join(pathNames, " / "), ParentName: parentName,
			ChildCount: childCount[org.ID], DescendantCount: descendants, DirectUserCount: directUsers,
			CanManage: canManage, CanMove: canMove, CanArchive: canArchive, CanRestore: canRestore, CanDelete: canRestore,
		}
		items = append(items, item)
	}
	edition, err := s.store.Edition(ctx)
	if err != nil {
		return OrganizationHierarchyView{}, err
	}
	return OrganizationHierarchyView{Items: items, Edition: edition}, nil
}

func (s *Server) dispatchOrganizations(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	request := rc.request
	if strings.HasPrefix(request.Method, "organizations.") && !strings.HasPrefix(request.Method, "organizations.domains.") {
		if denied := s.refreshActor(rc.Context, &user, request.ID); denied != nil {
			return immediate(*denied), true
		}
	}
	requireActive := func() *protocol.Response {
		if strings.TrimSpace(user.OrganizationID) != "" {
			return nil
		}
		r := protocol.FailWith(request.ID, protocol.Error{Code: "ORGANIZATION_REQUIRED", Message: "Bitte zuerst eine Organisation auswählen.", Category: "authentication", Retryable: false})
		return &r
	}
	requireAdmin := func() *protocol.Response {
		if denied := requireActive(); denied != nil {
			return denied
		}
		if organizationAdmin(user) {
			return nil
		}
		r := permissionDenied(request.ID, "nelvi.organizations.manage")
		return &r
	}
	switch request.Method {
	case "organizations.me":
		summary, err := s.workspaceHostSummary(rc.Context, rc.client.workspaceHost, user)
		if err != nil {
			return immediate(stateFailure(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, summary)), true
	case "organizations.select":
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		_, token, current, ok := rc.client.authSnapshot()
		if !ok {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "AUTH_REQUIRED", Message: "Anmeldung erforderlich.", Category: "authentication"})), true
		}
		allowed, hostErr := s.workspaceHostAllows(rc.Context, rc.client.workspaceHost, strings.TrimSpace(input.ID))
		if hostErr != nil {
			return immediate(stateFailure(request.ID, hostErr)), true
		}
		if !allowed {
			return immediate(permissionDenied(request.ID, "nelvi.organizations.read")), true
		}
		item, err := s.store.SetSessionOrganization(rc.Context, current.ID, user.ID, strings.TrimSpace(input.ID))
		if err != nil {
			return immediate(failureResponse(request.ID, protocol.Error{Code: "ORGANIZATION_ACCESS_DENIED", Message: err.Error(), Category: "permission", Retryable: false}, err)), true
		}
		contextual, ok, readErr := s.store.ContextualUser(rc.Context, user.ID, item.OrganizationID)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		if !ok {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "ORGANIZATION_ACCESS_DENIED", Message: "Organisation ist nicht verfügbar.", Category: "permission", Retryable: false})), true
		}
		s.revokeSystemSurfacesForSession(current.ID)
		rc.client.setAuth(contextual, token, item)
		// A workspace is organization-bound. Switching organizations suspends the
		// previous workspace instead of carrying its lease into another tenant.
		s.releaseClientWorkspace(rc.Context, rc.client)
		permissions, err := s.authz.Effective(rc.Context, contextual)
		if err != nil {
			return immediate(stateFailure(request.ID, err)), true
		}
		org, _, readErr := s.store.OrganizationByID(rc.Context, item.OrganizationID)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"organization": org, "user": contextual, "session": item, "permissions": permissions})), true
	case "organizations.list":
		items, err := s.workspaceHostOrganizations(rc.Context, rc.client.workspaceHost, user.ID)
		if err != nil {
			return immediate(stateFailure(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"items": items})), true
	case "organizations.hierarchy":
		payload, err := s.organizationHierarchyPayload(rc.Context, user)
		if err != nil {
			return immediate(stateFailure(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, payload)), true
	case "organizations.path":
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		org, ok, orgReadErr := s.store.OrganizationByID(rc.Context, strings.TrimSpace(input.ID))
		if orgReadErr != nil {
			return immediate(stateFailure(request.ID, orgReadErr)), true
		}
		if !ok {
			return immediate(notFound(request.ID, "ORGANIZATION_NOT_FOUND", "Organisation wurde nicht gefunden.")), true
		}
		inTree, readErr := s.store.OrganizationInSubtree(rc.Context, org.ID, user.HomeOrganizationID)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		if strings.TrimSpace(user.HomeOrganizationID) == "" || !inTree {
			return immediate(permissionDenied(request.ID, "nelvi.organizations.read")), true
		}
		path, readErr := s.organizationPathForUser(rc.Context, user, org.ID)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"organization": org, "items": path})), true
	case "organizations.create":
		var input struct {
			Name                 string `json:"name"`
			Slug                 string `json:"slug"`
			ParentOrganizationID string `json:"parentOrganizationId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		parentID := strings.TrimSpace(input.ParentOrganizationID)
		if parentID == "" {
			parentID = strings.TrimSpace(user.OrganizationID)
		}
		if parentID == "" {
			parentID = store.DefaultOrganizationID
		}
		if _, denied := s.organizationTarget(rc.Context, user, parentID, true); denied != nil {
			return immediate(*withRequestID(denied, request.ID)), true
		}
		org, err := s.store.CreateOrganizationUnder(rc.Context, input.Name, input.Slug, parentID)
		if err != nil {
			if errors.Is(err, store.ErrBasicOrganizationLimit) {
				return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "BASIC_ORGANIZATION_LIMIT", Message: err.Error(), Category: "conflict", Retryable: false})), true
			}
			return immediate(applicationError(request.ID, "ORGANIZATION_CREATE_FAILED", err)), true
		}
		s.wakeRuntimeScopes()
		s.wakeRuntimeScopes()
		s.broadcast("nelvi.identity.updated", map[string]any{"kind": "organization", "id": org.ID})
		return immediate(protocol.OK(request.ID, org)), true
	case "organizations.branding.get":
		if denied := requireActive(); denied != nil {
			return immediate(*denied), true
		}
		payload, err := s.organizationBrandingPayload(rc.Context, user.OrganizationID)
		if err != nil {
			return immediate(stateFailure(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, payload)), true
	case "organizations.branding.update":
		if denied := requireAdmin(); denied != nil {
			return immediate(*denied), true
		}
		var input struct {
			AccentColor     string `json:"accentColor"`
			BackgroundColor string `json:"backgroundColor"`
			LogoFileID      string `json:"logoFileId"`
			ClearLogo       bool   `json:"clearLogo"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		result, err := s.updateOrganizationBranding(rc.Context, request, user, input.AccentColor, input.BackgroundColor, input.LogoFileID, input.ClearLogo)
		if err != nil {
			return immediate(failureResponse(request.ID, protocol.Error{Code: "ORGANIZATION_BRANDING_INVALID", Message: err.Error(), Category: "validation", Retryable: false}, err)), true
		}
		return immediate(protocol.OK(request.ID, result)), true
	case "organizations.update":
		var input struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Enabled *bool  `json:"enabled"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		id, denied := s.organizationTarget(rc.Context, user, input.ID, true)
		if denied != nil {
			return immediate(*withRequestID(denied, request.ID)), true
		}
		currentOrg, ok, orgReadErr := s.store.OrganizationByID(rc.Context, id)
		if orgReadErr != nil {
			return immediate(stateFailure(request.ID, orgReadErr)), true
		}
		if !ok {
			return immediate(notFound(request.ID, "ORGANIZATION_NOT_FOUND", "Organisation wurde nicht gefunden.")), true
		}
		if input.Enabled != nil && *input.Enabled != currentOrg.Enabled {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "ORGANIZATION_LIFECYCLE_REQUIRED", Message: "Verwende zum Archivieren oder Wiederherstellen die Organisations-Lifecycle-Aktionen.", Category: "validation", Retryable: false})), true
		}
		org, err := s.store.UpdateOrganization(rc.Context, id, input.Name, currentOrg.Enabled)
		if err != nil {
			return immediate(applicationError(request.ID, "ORGANIZATION_UPDATE_FAILED", err)), true
		}
		s.broadcast("nelvi.identity.updated", map[string]any{"kind": "organization", "id": org.ID})
		return immediate(protocol.OK(request.ID, org)), true
	case "organizations.move":
		var input struct {
			ID                   string `json:"id"`
			ParentOrganizationID string `json:"parentOrganizationId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		id := strings.TrimSpace(input.ID)
		parentID := strings.TrimSpace(input.ParentOrganizationID)
		if !technicalAdmin(user) && id == user.HomeOrganizationID {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "ORGANIZATION_HOME_MOVE_DENIED", Message: "Die eigene Home-Organisation kann durch einen delegierten Administrator nicht verschoben werden.", Category: "permission", Retryable: false})), true
		}
		if _, denied := s.organizationTarget(rc.Context, user, id, true); denied != nil {
			return immediate(*withRequestID(denied, request.ID)), true
		}
		if _, denied := s.organizationTarget(rc.Context, user, parentID, true); denied != nil {
			return immediate(*withRequestID(denied, request.ID)), true
		}
		org, err := s.store.MoveOrganization(rc.Context, id, parentID)
		if err != nil {
			return immediate(applicationError(request.ID, "ORGANIZATION_MOVE_FAILED", err)), true
		}
		s.wakeRuntimeScopes()
		s.broadcast("nelvi.identity.updated", map[string]any{"kind": "organization-move", "id": org.ID, "parentOrganizationId": org.ParentOrganizationID})
		return immediate(protocol.OK(request.ID, org)), true
	case "organizations.archive":
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		id := strings.TrimSpace(input.ID)
		if !technicalAdmin(user) && id == user.HomeOrganizationID {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "ORGANIZATION_HOME_ARCHIVE_DENIED", Message: "Die eigene Home-Organisation kann nicht archiviert werden.", Category: "permission", Retryable: false})), true
		}
		if _, denied := s.organizationTarget(rc.Context, user, id, true); denied != nil {
			return immediate(*withRequestID(denied, request.ID)), true
		}
		org, err := s.store.ArchiveOrganization(rc.Context, id)
		if err != nil {
			return immediate(applicationError(request.ID, "ORGANIZATION_ARCHIVE_FAILED", err)), true
		}
		s.wakeRuntimeScopes()
		s.broadcast("nelvi.identity.updated", map[string]any{"kind": "organization-archive", "id": org.ID})
		return immediate(protocol.OK(request.ID, org)), true
	case "organizations.restore":
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		id := strings.TrimSpace(input.ID)
		orgBefore, ok, orgReadErr := s.store.OrganizationByID(rc.Context, id)
		if orgReadErr != nil {
			return immediate(stateFailure(request.ID, orgReadErr)), true
		}
		if !ok {
			return immediate(notFound(request.ID, "ORGANIZATION_NOT_FOUND", "Organisation wurde nicht gefunden.")), true
		}
		if _, denied := s.organizationTarget(rc.Context, user, orgBefore.ParentOrganizationID, true); denied != nil {
			return immediate(*withRequestID(denied, request.ID)), true
		}
		org, err := s.store.RestoreOrganization(rc.Context, id)
		if err != nil {
			return immediate(applicationError(request.ID, "ORGANIZATION_RESTORE_FAILED", err)), true
		}
		s.wakeRuntimeScopes()
		s.broadcast("nelvi.identity.updated", map[string]any{"kind": "organization-restore", "id": org.ID})
		return immediate(protocol.OK(request.ID, org)), true
	case "organizations.delete":
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		id := strings.TrimSpace(input.ID)
		orgBefore, ok, orgReadErr := s.store.OrganizationByID(rc.Context, id)
		if orgReadErr != nil {
			return immediate(stateFailure(request.ID, orgReadErr)), true
		}
		if !ok {
			return immediate(notFound(request.ID, "ORGANIZATION_NOT_FOUND", "Organisation wurde nicht gefunden.")), true
		}
		if _, denied := s.organizationTarget(rc.Context, user, orgBefore.ParentOrganizationID, true); denied != nil {
			return immediate(*withRequestID(denied, request.ID)), true
		}
		if err := s.store.DeleteOrganization(rc.Context, id); err != nil {
			return immediate(applicationError(request.ID, "ORGANIZATION_DELETE_FAILED", err)), true
		}
		s.wakeRuntimeScopes()
		s.broadcast("nelvi.identity.updated", map[string]any{"kind": "organization-delete", "id": id})
		return immediate(protocol.OK(request.ID, map[string]any{"deleted": true, "id": id})), true
	case "organizations.assignments.list":
		var input struct {
			OrganizationID string `json:"organizationId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		orgID, denied := s.organizationTarget(rc.Context, user, input.OrganizationID, true)
		if denied != nil {
			return immediate(*withRequestID(denied, request.ID)), true
		}
		assignments, readErr := s.store.ListOrganizationAssignments(rc.Context, orgID)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		items := make([]OrganizationAssignmentView, 0, len(assignments))
		for _, assignment := range assignments {
			principal, _, identityErr := s.store.UserByID(rc.Context, assignment.UserID)
			if identityErr != nil {
				return immediate(stateFailure(request.ID, identityErr)), true
			}
			items = append(items, OrganizationAssignmentView{Assignment: assignment, User: principal})
		}
		return immediate(protocol.OK(request.ID, OrganizationAssignmentListView{Items: items})), true
	case "organizations.migration.report":
		if !technicalAdmin(user) || strings.TrimSpace(user.HomeOrganizationID) != store.DefaultOrganizationID {
			return immediate(permissionDenied(request.ID, "nelvi.organizations.manage")), true
		}
		report, readErr := s.store.OrganizationMigrationReport(rc.Context)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		return immediate(protocol.OK(request.ID, report)), true
	case "organizations.groups.list":
		var input struct {
			OrganizationID string `json:"organizationId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		orgID, denied := s.organizationTarget(rc.Context, user, input.OrganizationID, false)
		if denied != nil {
			return immediate(*withRequestID(denied, request.ID)), true
		}
		groups, readErr := s.store.ListOrganizationGroups(rc.Context, orgID)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"items": groups})), true
	case "organizations.permissions.list":
		var input struct {
			OrganizationID string `json:"organizationId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		orgID, denied := s.organizationTarget(rc.Context, user, input.OrganizationID, false)
		if denied != nil {
			return immediate(*withRequestID(denied, request.ID)), true
		}
		reg := s.currentRegistry()
		snapshot := reg.Snapshot()
		items := make([]PermissionOptionView, 0, len(snapshot.Permissions))
		for _, permission := range snapshot.Permissions {
			id := permission.Definition.ID
			valid, unknown := s.authz.ValidateOrganizationAssignments([]string{id}, reg)
			if len(unknown) > 0 || len(valid) == 0 {
				continue
			}
			unavailable, readErr := s.organizationUnavailablePermissions(rc.Context, orgID, valid)
			if readErr != nil {
				return immediate(stateFailure(request.ID, readErr)), true
			}
			if len(unavailable) > 0 {
				continue
			}
			items = append(items, PermissionOptionView{ID: id, Label: permission.Definition.Label, Description: permission.Definition.Description, Dangerous: permission.Definition.Dangerous, Source: permission.Source.Kind})
		}
		return immediate(protocol.OK(request.ID, PermissionOptionListView{Items: items})), true
	case "organizations.groups.create":
		var input struct {
			OrganizationID  string   `json:"organizationId"`
			Name            string   `json:"name"`
			Description     string   `json:"description"`
			Permissions     []string `json:"permissions"`
			PermissionsText string   `json:"permissionsText"`
			MemberGroupIDs  []string `json:"memberGroupIds"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}

		orgID, denied := s.organizationTarget(rc.Context, user, input.OrganizationID, true)
		if denied != nil {
			return immediate(*withRequestID(denied, request.ID)), true
		}
		if orgID == store.DefaultOrganizationID && len(input.MemberGroupIDs) > 0 && !platformRootAdmin(user) {
			return immediate(privilegeDenied(request.ID)), true
		}
		permissions := append([]string(nil), input.Permissions...)
		permissions = append(permissions, splitOrganizationList(input.PermissionsText)...)
		valid, unknown := s.authz.ValidateOrganizationAssignments(permissions, s.currentRegistry())
		if len(unknown) > 0 {
			return immediate(unknownPermissions(request.ID, unknown)), true
		}
		unavailable, readErr := s.organizationUnavailablePermissions(rc.Context, orgID, valid)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		if len(unavailable) > 0 {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "ORGANIZATION_PERMISSION_SOURCE_UNAVAILABLE", Message: "Mindestens eine Bundle-Berechtigung gehört zu keinem aktiven Bundle der Organisation.", Category: "validation", Retryable: false, Details: map[string]any{"permissions": unavailable}})), true
		}
		g, err := s.store.CreateOrganizationGroup(rc.Context, orgID, input.Name, input.Description, valid, input.MemberGroupIDs)
		if err != nil {
			return immediate(applicationError(request.ID, "ORGANIZATION_GROUP_CREATE_FAILED", err)), true
		}
		s.wakeRuntimeScopes()
		s.broadcast("nelvi.identity.updated", map[string]any{"kind": "organization-group", "organizationId": orgID, "id": g.ID})
		return immediate(protocol.OK(request.ID, g)), true
	case "organizations.groups.update":
		var input struct {
			OrganizationID  string   `json:"organizationId"`
			ID              string   `json:"id"`
			Name            string   `json:"name"`
			Description     string   `json:"description"`
			Permissions     []string `json:"permissions"`
			PermissionsText string   `json:"permissionsText"`
			MemberGroupIDs  []string `json:"memberGroupIds"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}

		orgID, denied := s.organizationTarget(rc.Context, user, input.OrganizationID, true)
		if denied != nil {
			return immediate(*withRequestID(denied, request.ID)), true
		}
		permissions := append([]string(nil), input.Permissions...)
		permissions = append(permissions, splitOrganizationList(input.PermissionsText)...)
		valid, unknown := s.authz.ValidateOrganizationAssignments(permissions, s.currentRegistry())
		if len(unknown) > 0 {
			return immediate(unknownPermissions(request.ID, unknown)), true
		}
		unavailable, readErr := s.organizationUnavailablePermissions(rc.Context, orgID, valid)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		if len(unavailable) > 0 {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "ORGANIZATION_PERMISSION_SOURCE_UNAVAILABLE", Message: "Mindestens eine Bundle-Berechtigung gehört zu keinem aktiven Bundle der Organisation.", Category: "validation", Retryable: false, Details: map[string]any{"permissions": unavailable}})), true
		}
		if orgID == store.DefaultOrganizationID && !platformRootAdmin(user) {
			authority, err := s.actorAuthority(rc.Context, user)
			if err != nil {
				return immediate(stateFailure(request.ID, err)), true
			}
			existing, found := groupByIDIn(authority.Groups, input.ID)
			if !authority.Found || !found || s.groupIDsPrivilegedIn(s.currentRegistry(), authority.Groups, []string{input.ID}) || (input.MemberGroupIDs != nil && !sameGroupMembers(existing.MemberGroupIDs, input.MemberGroupIDs)) {
				return immediate(privilegeDenied(request.ID)), true
			}
		}
		g, err := s.store.UpdateOrganizationGroup(rc.Context, orgID, input.ID, input.Name, input.Description, valid, input.MemberGroupIDs)
		if err != nil {
			return immediate(applicationError(request.ID, "ORGANIZATION_GROUP_UPDATE_FAILED", err)), true
		}
		s.wakeRuntimeScopes()
		s.broadcast("nelvi.identity.updated", map[string]any{"kind": "organization-group", "organizationId": orgID, "id": g.ID})
		return immediate(protocol.OK(request.ID, g)), true
	case "organizations.groups.delete":
		var input struct {
			OrganizationID string `json:"organizationId"`
			ID             string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}

		orgID, denied := s.organizationTarget(rc.Context, user, input.OrganizationID, true)
		if denied != nil {
			return immediate(*withRequestID(denied, request.ID)), true
		}
		if orgID == store.DefaultOrganizationID && !platformRootAdmin(user) {
			authority, err := s.actorAuthority(rc.Context, user)
			if err != nil {
				return immediate(stateFailure(request.ID, err)), true
			}
			if !authority.Found || s.groupIDsPrivilegedIn(s.currentRegistry(), authority.Groups, []string{input.ID}) {
				return immediate(privilegeDenied(request.ID)), true
			}
		}
		if err := s.store.DeleteOrganizationGroup(rc.Context, orgID, input.ID); err != nil {
			return immediate(applicationError(request.ID, "ORGANIZATION_GROUP_DELETE_FAILED", err)), true
		}
		s.wakeRuntimeScopes()
		s.broadcast("nelvi.identity.updated", map[string]any{"kind": "organization-group", "organizationId": orgID, "id": input.ID})
		return immediate(protocol.OK(request.ID, map[string]any{"deleted": true})), true
	case "organizations.bundles.list":
		if denied := requireActive(); denied != nil {
			return immediate(*denied), true
		}
		var input struct {
			OrganizationID string `json:"organizationId"`
		}
		if len(request.Params) > 0 {
			if err := decode(request.Params, &input); err != nil {
				return immediate(invalidParams(request.ID, err)), true
			}
		}
		orgID, denied := s.organizationTarget(rc.Context, user, input.OrganizationID, false)
		if denied != nil {
			return immediate(*withRequestID(denied, request.ID)), true
		}
		assignments, readErr := s.store.ListOrganizationBundles(rc.Context, orgID)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		installations, _ := s.narStore.List()
		byID := map[string]*narstore.Installation{}
		for index := range installations {
			byID[installations[index].ID] = &installations[index]
		}
		items := make([]OrganizationBundleView, 0, len(assignments))
		assigned := map[string]bool{}
		for _, a := range assignments {
			assigned[a.InstallationID] = true
			items = append(items, OrganizationBundleView{Assignment: a, Installation: byID[a.InstallationID]})
		}
		available := make([]narstore.Installation, 0)
		if organizationAdmin(user) {
			for _, installation := range installations {
				if !installation.Managed && !assigned[installation.ID] {
					available = append(available, installation)
				}
			}
		}
		return immediate(protocol.OK(request.ID, OrganizationBundleListView{Items: items, Available: available})), true
	case "organizations.bundles.assign":
		if denied := requireAdmin(); denied != nil {
			return immediate(*denied), true
		}
		var input struct {
			OrganizationID string `json:"organizationId"`
			InstallationID string `json:"installationId"`
			Enabled        *bool  `json:"enabled"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		orgID, denied := s.organizationTarget(rc.Context, user, input.OrganizationID, true)
		if denied != nil {
			return immediate(*withRequestID(denied, request.ID)), true
		}
		installations, err := s.narStore.List()
		if err != nil {
			return immediate(applicationError(request.ID, "NAR_BUNDLE_LIST_FAILED", err)), true
		}
		bundleID := ""
		for _, i := range installations {
			if i.ID == input.InstallationID && !i.Managed {
				bundleID = i.BundleID
				break
			}
		}
		if bundleID == "" {
			return immediate(notFound(request.ID, "BUNDLE_INSTALLATION_NOT_FOUND", "Bundle-Installation wurde nicht gefunden.")), true
		}
		enabled := true
		if input.Enabled != nil {
			enabled = *input.Enabled
		}
		if !enabled {
			refs, readErr := s.organizationBundlePermissionReferences(rc.Context, orgID, bundleID)
			if readErr != nil {
				return immediate(stateFailure(request.ID, readErr)), true
			}
			if len(refs) > 0 {
				return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "ORGANIZATION_BUNDLE_IN_USE", Message: "Bundle kann in dieser Organisation nicht deaktiviert werden, solange Organisationsgruppen dessen Berechtigungen verwenden.", Category: "conflict", Retryable: false, Details: map[string]any{"permissions": refs}})), true
			}
		}
		a, err := s.store.AssignOrganizationBundle(rc.Context, orgID, input.InstallationID, bundleID, enabled)
		if err != nil {
			return immediate(applicationError(request.ID, "ORGANIZATION_BUNDLE_ASSIGN_FAILED", err)), true
		}
		s.wakeRuntimeScopes()
		s.broadcast("nelvi.identity.updated", map[string]any{"kind": "organization-bundle", "organizationId": orgID, "installationId": a.InstallationID})
		return immediate(protocol.OK(request.ID, a)), true
	case "organizations.bundles.audience.set":
		if denied := requireAdmin(); denied != nil {
			return immediate(*denied), true
		}
		var input struct {
			OrganizationID      string   `json:"organizationId"`
			InstallationID      string   `json:"installationId"`
			AudienceMode        string   `json:"audienceMode"`
			AllowedUserIDs      []string `json:"allowedUserIds"`
			AllowedGroupIDs     []string `json:"allowedGroupIds"`
			AllowedUserIDsText  string   `json:"allowedUserIdsText"`
			AllowedGroupIDsText string   `json:"allowedGroupIdsText"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		orgID, denied := s.organizationTarget(rc.Context, user, input.OrganizationID, true)
		if denied != nil {
			return immediate(*withRequestID(denied, request.ID)), true
		}
		if strings.TrimSpace(input.AllowedUserIDsText) != "" {
			input.AllowedUserIDs = append(input.AllowedUserIDs, splitOrganizationList(input.AllowedUserIDsText)...)
		}
		if strings.TrimSpace(input.AllowedGroupIDsText) != "" {
			input.AllowedGroupIDs = append(input.AllowedGroupIDs, splitOrganizationList(input.AllowedGroupIDsText)...)
		}
		assignment, err := s.store.SetOrganizationBundleAudience(rc.Context, orgID, strings.TrimSpace(input.InstallationID), input.AudienceMode, input.AllowedUserIDs, input.AllowedGroupIDs)
		if err != nil {
			return immediate(failureResponse(request.ID, protocol.Error{Code: "ORGANIZATION_APP_AUDIENCE_INVALID", Message: err.Error(), Category: "validation", Retryable: false}, err)), true
		}
		s.broadcast("nelvi.identity.updated", map[string]any{"kind": "organization-app-audience", "organizationId": orgID, "installationId": assignment.InstallationID})
		return immediate(protocol.OK(request.ID, assignment)), true
	case "organizations.bundles.unassign":
		if denied := requireAdmin(); denied != nil {
			return immediate(*denied), true
		}
		var input struct {
			OrganizationID string `json:"organizationId"`
			InstallationID string `json:"installationId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		orgID, denied := s.organizationTarget(rc.Context, user, input.OrganizationID, true)
		if denied != nil {
			return immediate(*withRequestID(denied, request.ID)), true
		}
		bundleID := ""
		assignments, readErr := s.store.ListOrganizationBundles(rc.Context, orgID)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		for _, assignment := range assignments {
			if assignment.InstallationID == strings.TrimSpace(input.InstallationID) {
				bundleID = assignment.BundleID
				break
			}
		}
		if bundleID != "" {
			refs, readErr := s.organizationBundlePermissionReferences(rc.Context, orgID, bundleID)
			if readErr != nil {
				return immediate(stateFailure(request.ID, readErr)), true
			}
			if len(refs) > 0 {
				return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "ORGANIZATION_BUNDLE_IN_USE", Message: "Bundle-Zuordnung kann nicht entfernt werden, solange Organisationsgruppen dessen Berechtigungen verwenden.", Category: "conflict", Retryable: false, Details: map[string]any{"permissions": refs}})), true
			}
		}
		if err := s.store.UnassignOrganizationBundle(rc.Context, orgID, input.InstallationID); err != nil {
			return immediate(applicationError(request.ID, "ORGANIZATION_BUNDLE_UNASSIGN_FAILED", err)), true
		}
		s.wakeRuntimeScopes()
		s.broadcast("nelvi.identity.updated", map[string]any{"kind": "organization-bundle", "organizationId": orgID, "installationId": input.InstallationID})
		return immediate(protocol.OK(request.ID, map[string]any{"removed": true})), true
	}
	return dispatchResult{}, false
}

func splitOrganizationList(value string) []string {
	value = strings.NewReplacer("\r", "\n", ";", ",", "\n", ",").Replace(value)
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" && !seen[part] {
			seen[part] = true
			out = append(out, part)
		}
	}
	return out
}

func (s *Server) organizationUnavailablePermissions(ctx context.Context, organizationID string, permissions []string) ([]string, error) {
	reg := s.currentRegistry()
	unavailable := make([]string, 0)
	for _, permission := range permissions {
		registered, ok := reg.Permission(permission)
		if !ok || registered.Source.Kind != "bundle" {
			continue
		}
		var orgCondition1 bool
		var orgReadErr1 error
		orgCondition1, orgReadErr1 = s.store.OrganizationBundleAllowed(ctx, organizationID, registered.Source.ID)
		if orgReadErr1 != nil {
			return nil, orgReadErr1
		}
		orgCondition1 = !orgCondition1
		if orgCondition1 {
			unavailable = append(unavailable, permission)
		}
	}
	return unavailable, nil
}

func (s *Server) organizationBundlePermissionReferences(ctx context.Context, organizationID, bundleID string) ([]string, error) {
	reg := s.currentRegistry()
	seen := map[string]bool{}
	out := make([]string, 0)
	groups, err := s.store.ListOrganizationGroups(ctx, organizationID)
	if err != nil {
		return nil, err
	}
	for _, group := range groups {
		for _, permission := range group.Permissions {
			registered, ok := reg.Permission(permission)
			if !ok || registered.Source.Kind != "bundle" || registered.Source.ID != bundleID || seen[permission] {
				continue
			}
			seen[permission] = true
			out = append(out, permission)
		}
	}
	return out, nil
}
