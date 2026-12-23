package server

import (
	"errors"
	"fmt"
	"nelvi/internal/authz"
	"strings"
	"time"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

type sessionView struct {
	store.PublicSession
	Principal store.PublicUser `json:"principal"`
	Current   bool             `json:"current"`
}

type tokenView struct {
	store.PublicAPIToken
	Principal store.PublicUser `json:"principal"`
}

func (s *Server) dispatchIAM(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	request := rc.request
	c := rc.client
	var decisionAuthority store.AuthorizationSnapshot
	require := func(permission string) (dispatchResult, bool) {
		authority, err := s.actorAuthority(rc.Context, user)
		if err != nil {
			return immediate(stateFailure(request.ID, err)), true
		}
		if !authority.Found {
			return immediate(permissionDenied(request.ID, permission)), true
		}
		decisionAuthority = authority
		user = authority.User
		decision := authz.DecideSnapshot(authority, permission)
		if !decision.Allowed {
			return immediate(permissionDenied(request.ID, permission)), true
		}
		return dispatchResult{}, false
	}

	switch request.Method {
	case "auth.refresh":
		_, _, current, _ := c.authSnapshot()
		token, next, err := s.createSession(rc.Context, user.ID, c.clientInfo)
		if err != nil {
			if response, ok := persistenceResponse(request.ID, err); ok {
				return immediate(response), true
			}
			return immediate(applicationError(request.ID, "SESSION_CREATE_FAILED", err)), true
		}
		if current.OrganizationID != "" && next.OrganizationID != current.OrganizationID {
			originalID := next.ID
			next, err = s.store.SetSessionOrganization(rc.Context, next.ID, user.ID, current.OrganizationID)
			if err != nil {
				if _, cleanupErr := s.discardUnpublishedSession(originalID); cleanupErr != nil {
					s.observeDependency("persistence", cleanupErr)
				}
				return immediate(applicationError(request.ID, "SESSION_ORGANIZATION_RESTORE_FAILED", err)), true
			}
		}
		contextual, ok, readErr := s.store.ContextualUser(rc.Context, user.ID, next.OrganizationID)
		if readErr != nil || !ok {
			if _, cleanupErr := s.discardUnpublishedSession(next.ID); cleanupErr != nil {
				s.observeDependency("persistence", cleanupErr)
			}
			if readErr != nil {
				return immediate(stateFailure(request.ID, readErr)), true
			}
			return immediate(permissionDenied(request.ID, "nelvi.organizations.read")), true
		}
		user = contextual
		organization, readErr := s.workspaceHostSummary(rc.Context, c.workspaceHost, user)
		if readErr != nil {
			if _, cleanupErr := s.discardUnpublishedSession(next.ID); cleanupErr != nil {
				s.observeDependency("persistence", cleanupErr)
			}
			return immediate(stateFailure(request.ID, readErr)), true
		}
		if current.ID != "" {
			if _, err := s.store.RevokeSession(rc.Context, current.ID); err != nil {
				_, cleanupErr := s.discardUnpublishedSession(next.ID)
				return immediate(applicationError(request.ID, "SESSION_REVOKE_FAILED", errors.Join(err, cleanupErr))), true
			}
		}
		c.setAuth(user, token, next)
		payload := map[string]any{"session": next, "user": user, "organization": organization}
		if err := s.addSessionCredential(c, token, payload); err != nil {
			if _, cleanupErr := s.discardUnpublishedSession(next.ID); cleanupErr != nil {
				s.observeDependency("persistence", cleanupErr)
			}
			c.clearAuth()
			return immediate(applicationError(request.ID, "SESSION_BIND_FAILED", err)), true
		}
		return immediate(protocol.OK(request.ID, payload)), true

	case "permissions.check":
		var input struct {
			Permissions []string `json:"permissions"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		if len(input.Permissions) == 0 || len(input.Permissions) > 100 {
			return immediate(invalidParams(request.ID, fmt.Errorf("permissions muss 1 bis 100 Einträge enthalten"))), true
		}
		authority, err := s.actorAuthority(rc.Context, user)
		if err != nil {
			return immediate(stateFailure(request.ID, err)), true
		}
		if !authority.Found {
			return immediate(permissionDenied(request.ID, "authenticated identity")), true
		}
		reg := s.currentRegistry()
		seen := map[string]bool{}
		decisions := make([]map[string]any, 0, len(input.Permissions))
		for _, permission := range input.Permissions {
			permission = strings.TrimSpace(permission)
			if permission == "" || seen[permission] {
				continue
			}
			seen[permission] = true
			decision := authz.DecideSnapshot(authority, permission)
			decisions = append(decisions, map[string]any{
				"permission": permission,
				"registered": reg.HasPermission(permission),
				"allowed":    decision.Allowed,
				"sources":    decision.Sources,
			})
		}
		return immediate(protocol.OK(request.ID, map[string]any{"decisions": decisions})), true

	case "sessions.list":
		var input struct {
			UserID string `json:"userId"`
			All    bool   `json:"all"`
			Limit  int    `json:"limit"`
			Cursor string `json:"cursor"`
			Query  string `json:"query"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		targetUserID := strings.TrimSpace(input.UserID)
		if targetUserID == "" && !input.All {
			targetUserID = user.ID
		}
		if input.All || targetUserID != user.ID {
			if result, denied := require("nelvi.sessions.manage"); denied {
				return result, true
			}
		}
		var orgCondition1 bool
		var orgReadErr1 error
		orgCondition1 = targetUserID != "" && targetUserID != user.ID
		if orgCondition1 {
			orgCondition1, orgReadErr1 = s.principalScopeAllowed(rc.Context, user, targetUserID)
			if orgReadErr1 != nil {
				return immediate(stateFailure(request.ID, orgReadErr1)), true
			}
			orgCondition1 = !orgCondition1
		}
		if orgCondition1 {
			return immediate(permissionDenied(request.ID, "nelvi.sessions.manage")), true
		}
		_, _, current, _ := c.authSnapshot()
		sessions, readErr := s.store.ListSessions(rc.Context, targetUserID)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		views := make([]sessionView, 0, len(sessions))
		for _, item := range sessions {
			principal, ok, identityErr := s.userByIDAny(rc.Context, item.UserID)
			if identityErr != nil {
				return immediate(stateFailure(request.ID, identityErr)), true
			}
			var orgCondition2 bool
			var orgReadErr2 error
			orgCondition2 = !ok
			if !orgCondition2 {
				orgCondition2, orgReadErr2 = s.principalScopeAllowed(rc.Context, user, item.UserID)
				if orgReadErr2 != nil {
					return immediate(stateFailure(request.ID, orgReadErr2)), true
				}
				orgCondition2 = !orgCondition2
			}
			if !orgCondition2 {
				orgCondition2, orgReadErr2 = s.organizationScopeAllowed(rc.Context, user, item.OrganizationID)
				if orgReadErr2 != nil {
					return immediate(stateFailure(request.ID, orgReadErr2)), true
				}
				orgCondition2 = !orgCondition2
			}
			if orgCondition2 {
				continue
			}
			if !matchesListQuery(input.Query, item.ID, principal.Username, principal.DisplayName, item.ClientName, item.ClientKind, item.ClientPlatform) {
				continue
			}
			views = append(views, sessionView{PublicSession: item, Principal: principal, Current: item.ID == current.ID})
		}
		page, err := paginate(views, input.Limit, input.Cursor)
		if err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, page)), true

	case "sessions.revoke":
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		item, ok, readErr := s.store.SessionByID(rc.Context, strings.TrimSpace(input.ID))
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		if !ok {
			return immediate(notFound(request.ID, "SESSION_NOT_FOUND", "Sitzung wurde nicht gefunden.")), true
		}
		if item.UserID != user.ID {
			if result, denied := require("nelvi.sessions.manage"); denied {
				return result, true
			}
			var orgCondition3 bool
			var orgReadErr3 error
			orgCondition3, orgReadErr3 = s.principalScopeAllowed(rc.Context, user, item.UserID)
			if orgReadErr3 != nil {
				return immediate(stateFailure(request.ID, orgReadErr3)), true
			}
			orgCondition3 = !orgCondition3
			if !orgCondition3 {
				orgCondition3, orgReadErr3 = s.organizationScopeAllowed(rc.Context, user, item.OrganizationID)
				if orgReadErr3 != nil {
					return immediate(stateFailure(request.ID, orgReadErr3)), true
				}
				orgCondition3 = !orgCondition3
			}
			if orgCondition3 {
				return immediate(permissionDenied(request.ID, "nelvi.sessions.manage")), true
			}
		}
		if revoked, err := s.store.RevokeSession(rc.Context, item.ID); err != nil {
			return immediate(applicationError(request.ID, "SESSION_REVOKE_FAILED", err)), true
		} else if !revoked {
			return immediate(applicationError(request.ID, "SESSION_REVOKE_FAILED", fmt.Errorf("Sitzung konnte nicht widerrufen werden"))), true
		}
		_, _, current, _ := c.authSnapshot()
		response := protocol.OK(request.ID, map[string]any{"revoked": true, "id": item.ID})
		if item.ID == current.ID {
			return dispatchResult{response: response, afterSend: c.clearAuth}, true
		}
		return immediate(response), true

	case "sessions.revoke-all":
		var input struct {
			UserID         string `json:"userId"`
			IncludeCurrent bool   `json:"includeCurrent"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		targetUserID := strings.TrimSpace(input.UserID)
		if targetUserID == "" {
			targetUserID = user.ID
		}
		if targetUserID != user.ID {
			if result, denied := require("nelvi.sessions.manage"); denied {
				return result, true
			}
			var orgCondition4 bool
			var orgReadErr4 error
			orgCondition4, orgReadErr4 = s.principalScopeAllowed(rc.Context, user, targetUserID)
			if orgReadErr4 != nil {
				return immediate(stateFailure(request.ID, orgReadErr4)), true
			}
			orgCondition4 = !orgCondition4
			if orgCondition4 {
				return immediate(permissionDenied(request.ID, "nelvi.sessions.manage")), true
			}
		}
		_, _, current, _ := c.authSnapshot()
		except := current.ID
		if targetUserID != user.ID || input.IncludeCurrent {
			except = ""
		}
		count, err := s.store.RevokeUserSessions(rc.Context, targetUserID, except)
		if err != nil {
			return immediate(applicationError(request.ID, "SESSION_REVOKE_FAILED", err)), true
		}
		response := protocol.OK(request.ID, map[string]any{"revoked": count, "userId": targetUserID})
		if targetUserID == user.ID && input.IncludeCurrent {
			return dispatchResult{response: response, afterSend: c.clearAuth}, true
		}
		return immediate(response), true

	case "service-accounts.list":
		if result, denied := require("nelvi.serviceAccounts.manage"); denied {
			return result, true
		}
		var input listQuery
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		accounts, readErr := s.store.ListServiceAccounts(rc.Context)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		scoped := accounts[:0]
		for _, item := range accounts {
			var orgCondition5 bool
			var orgReadErr5 error
			orgCondition5, orgReadErr5 = s.principalScopeAllowed(rc.Context, user, item.ID)
			if orgReadErr5 != nil {
				return immediate(stateFailure(request.ID, orgReadErr5)), true
			}
			if orgCondition5 {
				scoped = append(scoped, item)
			}
		}
		accounts = scoped
		if strings.TrimSpace(input.Query) != "" {
			filtered := accounts[:0]
			for _, item := range accounts {
				if matchesListQuery(input.Query, item.ID, item.Username, item.DisplayName, item.Role) {
					filtered = append(filtered, item)
				}
			}
			accounts = filtered
		}
		page, err := paginate(accounts, input.Limit, input.Cursor)
		if err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, page)), true

	case "service-accounts.create":
		if result, denied := require("nelvi.serviceAccounts.manage"); denied {
			return result, true
		}
		var input struct {
			Username             string   `json:"username"`
			DisplayName          string   `json:"displayName"`
			GroupIDs             []string `json:"groupIds"`
			OrganizationID       string   `json:"organizationId"`
			OrganizationRole     string   `json:"organizationRole"`
			OrganizationGroupIDs []string `json:"organizationGroupIds"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		unknown := validateGroupIDsIn(decisionAuthority.Groups, input.GroupIDs)
		if len(unknown) > 0 {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "UNKNOWN_GROUP", Message: "Mindestens eine Rechtegruppe existiert nicht.", Category: "validation", Retryable: false, Details: map[string]any{"groupIds": unknown}})), true
		}
		reg := s.currentRegistry()
		privileged1 := s.groupIDsPrivilegedIn(reg, decisionAuthority.Groups, input.GroupIDs)
		if !technicalAdmin(user) && privileged1 {
			return immediate(privilegeDenied(request.ID)), true
		}
		targetOrganizationID := strings.TrimSpace(input.OrganizationID)
		if targetOrganizationID == "" {
			targetOrganizationID = strings.TrimSpace(user.OrganizationID)
		}
		if targetOrganizationID == "" {
			targetOrganizationID = strings.TrimSpace(user.HomeOrganizationID)
		}
		if targetOrganizationID == "" {
			targetOrganizationID = store.DefaultOrganizationID
		}
		if _, denied := s.organizationTarget(rc.Context, user, targetOrganizationID, true); denied != nil {
			return immediate(*withRequestID(denied, request.ID)), true
		}
		organizationRole := strings.TrimSpace(input.OrganizationRole)
		if organizationRole == "" {
			organizationRole = "member"
		}
		created, err := s.store.CreateServiceAccountInOrganization(rc.Context, input.Username, input.DisplayName, input.GroupIDs, targetOrganizationID, organizationRole, input.OrganizationGroupIDs)
		if err != nil {
			return immediate(applicationError(request.ID, "SERVICE_ACCOUNT_CREATE_FAILED", err)), true
		}
		s.broadcast("nelvi.identity.updated", map[string]any{"kind": "service-account", "id": created.ID, "organizationId": targetOrganizationID})
		return immediate(protocol.OK(request.ID, created)), true

	case "service-accounts.update":
		if result, denied := require("nelvi.serviceAccounts.manage"); denied {
			return result, true
		}
		var input struct {
			ID          string   `json:"id"`
			DisplayName string   `json:"displayName"`
			Enabled     bool     `json:"enabled"`
			GroupIDs    []string `json:"groupIds"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		unknown := validateGroupIDsIn(decisionAuthority.Groups, input.GroupIDs)
		if len(unknown) > 0 {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "UNKNOWN_GROUP", Message: "Mindestens eine Rechtegruppe existiert nicht.", Category: "validation", Retryable: false, Details: map[string]any{"groupIds": unknown}})), true
		}
		reg := s.currentRegistry()
		target, found, identityErr := s.userByIDAny(rc.Context, input.ID)
		if identityErr != nil {
			return immediate(stateFailure(request.ID, identityErr)), true
		}
		if !found || target.Kind != store.PrincipalService {
			return immediate(notFound(request.ID, "SERVICE_ACCOUNT_NOT_FOUND", "Servicekonto wurde nicht gefunden.")), true
		}
		var orgCondition6 bool
		var orgReadErr6 error
		orgCondition6, orgReadErr6 = s.principalScopeAllowed(rc.Context, user, target.ID)
		if orgReadErr6 != nil {
			return immediate(stateFailure(request.ID, orgReadErr6)), true
		}
		orgCondition6 = !orgCondition6
		if orgCondition6 {
			return immediate(permissionDenied(request.ID, "nelvi.serviceAccounts.manage")), true
		}
		privileged1 := s.userPrivilegedIn(reg, decisionAuthority.Groups, target)
		privileged2 := s.groupIDsPrivilegedIn(reg, decisionAuthority.Groups, input.GroupIDs)
		if !technicalAdmin(user) && (privileged1 || privileged2) {
			return immediate(privilegeDenied(request.ID)), true
		}
		updated, err := s.store.UpdateServiceAccount(rc.Context, input.ID, input.DisplayName, input.Enabled, input.GroupIDs)
		if err != nil {
			return immediate(applicationError(request.ID, "SERVICE_ACCOUNT_UPDATE_FAILED", err)), true
		}
		if !updated.Enabled {
			s.revokeUserSessions(updated.ID)
		}
		s.broadcast("nelvi.identity.updated", map[string]any{"kind": "service-account", "id": updated.ID})
		return immediate(protocol.OK(request.ID, updated)), true

	case "service-accounts.delete":
		if result, denied := require("nelvi.serviceAccounts.manage"); denied {
			return result, true
		}
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		target, found, identityErr := s.userByIDAny(rc.Context, input.ID)
		if identityErr != nil {
			return immediate(stateFailure(request.ID, identityErr)), true
		}
		if !found || target.Kind != store.PrincipalService {
			return immediate(notFound(request.ID, "SERVICE_ACCOUNT_NOT_FOUND", "Servicekonto wurde nicht gefunden.")), true
		}
		var orgCondition7 bool
		var orgReadErr7 error
		orgCondition7, orgReadErr7 = s.principalScopeAllowed(rc.Context, user, target.ID)
		if orgReadErr7 != nil {
			return immediate(stateFailure(request.ID, orgReadErr7)), true
		}
		orgCondition7 = !orgCondition7
		if orgCondition7 {
			return immediate(permissionDenied(request.ID, "nelvi.serviceAccounts.manage")), true
		}
		privileged1 := s.userPrivilegedIn(s.currentRegistry(), decisionAuthority.Groups, target)
		if !technicalAdmin(user) && privileged1 {
			return immediate(privilegeDenied(request.ID)), true
		}
		if err := s.store.DeleteServiceAccount(rc.Context, input.ID); err != nil {
			return immediate(applicationError(request.ID, "SERVICE_ACCOUNT_DELETE_FAILED", err)), true
		}
		s.broadcast("nelvi.identity.updated", map[string]any{"kind": "service-account", "id": input.ID})
		return immediate(protocol.OK(request.ID, map[string]any{"deleted": true, "id": input.ID})), true

	case "tokens.list":
		var input struct {
			UserID string `json:"userId"`
			Limit  int    `json:"limit"`
			Cursor string `json:"cursor"`
			Query  string `json:"query"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		targetUserID := strings.TrimSpace(input.UserID)
		if targetUserID == "" {
			targetUserID = user.ID
		}
		if targetUserID != user.ID {
			if result, denied := require("nelvi.tokens.manage"); denied {
				return result, true
			}
			var orgCondition8 bool
			var orgReadErr8 error
			orgCondition8, orgReadErr8 = s.principalScopeAllowed(rc.Context, user, targetUserID)
			if orgReadErr8 != nil {
				return immediate(stateFailure(request.ID, orgReadErr8)), true
			}
			orgCondition8 = !orgCondition8
			if orgCondition8 {
				return immediate(permissionDenied(request.ID, "nelvi.tokens.manage")), true
			}
		}
		tokens, readErr := s.store.ListAPITokens(rc.Context, targetUserID)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		views := make([]tokenView, 0, len(tokens))
		for _, item := range tokens {
			principal, ok, identityErr := s.userByIDAny(rc.Context, item.UserID)
			if identityErr != nil {
				return immediate(stateFailure(request.ID, identityErr)), true
			}
			if !ok {
				continue
			}
			if !matchesListQuery(input.Query, item.ID, item.Name, item.Prefix, principal.Username, principal.DisplayName) {
				continue
			}
			views = append(views, tokenView{PublicAPIToken: item, Principal: principal})
		}
		page, err := paginate(views, input.Limit, input.Cursor)
		if err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, page)), true

	case "tokens.create":
		var input struct {
			UserID           string `json:"userId"`
			Name             string `json:"name"`
			ExpiresInSeconds int64  `json:"expiresInSeconds"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		targetUserID := strings.TrimSpace(input.UserID)
		if targetUserID == "" {
			targetUserID = user.ID
		}
		if targetUserID != user.ID {
			if result, denied := require("nelvi.tokens.manage"); denied {
				return result, true
			}
			var orgCondition9 bool
			var orgReadErr9 error
			orgCondition9, orgReadErr9 = s.principalScopeAllowed(rc.Context, user, targetUserID)
			if orgReadErr9 != nil {
				return immediate(stateFailure(request.ID, orgReadErr9)), true
			}
			orgCondition9 = !orgCondition9
			if orgCondition9 {
				return immediate(permissionDenied(request.ID, "nelvi.tokens.manage")), true
			}
		}
		principal, found, identityErr := s.userByIDAny(rc.Context, targetUserID)
		if identityErr != nil {
			return immediate(stateFailure(request.ID, identityErr)), true
		}
		if !found || !principal.Enabled {
			return immediate(notFound(request.ID, "PRINCIPAL_NOT_FOUND", "Identität wurde nicht gefunden oder ist deaktiviert.")), true
		}
		if principal.Kind == store.PrincipalService && targetUserID == user.ID {
			// A service identity may rotate its own token after authenticating with one.
		} else if principal.Kind == store.PrincipalService && targetUserID != user.ID {
			if result, denied := require("nelvi.tokens.manage"); denied {
				return result, true
			}
		}
		ttl := 30 * 24 * time.Hour
		if input.ExpiresInSeconds > 0 {
			ttl = time.Duration(input.ExpiresInSeconds) * time.Second
		}
		if ttl < time.Minute || ttl > s.cfg.APITokenMaxTTL {
			return immediate(invalidParams(request.ID, fmt.Errorf("expiresInSeconds muss zwischen 60 und %d liegen", int64(s.cfg.APITokenMaxTTL/time.Second)))), true
		}
		raw, item, err := s.store.CreateAPIToken(rc.Context, targetUserID, input.Name, time.Now().UTC().Add(ttl))
		if err != nil {
			return immediate(applicationError(request.ID, "API_TOKEN_CREATE_FAILED", err)), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"token": raw, "metadata": item, "displayOnce": true})), true

	case "tokens.revoke":
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		item, ok, readErr := s.store.APITokenByID(rc.Context, strings.TrimSpace(input.ID))
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		if !ok {
			return immediate(notFound(request.ID, "API_TOKEN_NOT_FOUND", "API-Token wurde nicht gefunden.")), true
		}
		if item.UserID != user.ID {
			if result, denied := require("nelvi.tokens.manage"); denied {
				return result, true
			}
			var orgCondition10 bool
			var orgReadErr10 error
			orgCondition10, orgReadErr10 = s.principalScopeAllowed(rc.Context, user, item.UserID)
			if orgReadErr10 != nil {
				return immediate(stateFailure(request.ID, orgReadErr10)), true
			}
			orgCondition10 = !orgCondition10
			if orgCondition10 {
				return immediate(permissionDenied(request.ID, "nelvi.tokens.manage")), true
			}
		}
		if revoked, err := s.store.RevokeAPIToken(rc.Context, item.ID); err != nil {
			return immediate(applicationError(request.ID, "API_TOKEN_REVOKE_FAILED", err)), true
		} else if !revoked {
			return immediate(applicationError(request.ID, "API_TOKEN_REVOKE_FAILED", fmt.Errorf("API-Token konnte nicht widerrufen werden"))), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"revoked": true, "id": item.ID})), true
	}

	return dispatchResult{}, false
}
