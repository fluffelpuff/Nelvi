package server

import (
	"nelvi/internal/authz"

	"context"
	"errors"
	"fmt"
	"nelvi/internal/statebackend"
	"strings"

	"nelvi/internal/protocol"
	secretservice "nelvi/internal/secrets"
	"nelvi/internal/store"
)

func (s *Server) dispatchSecrets(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	request := rc.request
	require := func(permission string) (dispatchResult, bool) {
		permissionAuthority1, permissionAuthorityErr1 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr1 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr1)), true
		}
		if !permissionAuthority1.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority1.User
		if !authz.DecideSnapshot(permissionAuthority1, permission).Allowed {
			return immediate(permissionDenied(request.ID, permission)), true
		}
		return dispatchResult{}, false
	}

	switch request.Method {
	case "secrets.status":
		if result, denied := require("nelvi.secrets.read"); denied {
			return result, true
		}
		status, readErr := s.secrets.Status(rc.Context)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		if user.OrganizationID != "" {
			visible, readErr := s.secrets.ListForOrganization(rc.Context, user.OrganizationID)
			if readErr != nil {
				return immediate(stateFailure(request.ID, readErr)), true
			}
			if platformRootAdmin(user) {
				all, readErr := s.secrets.List(rc.Context)
				if readErr != nil {
					return immediate(stateFailure(request.ID, readErr)), true
				}
				for _, item := range all {
					if item.Scope == store.SecretScopeSystem {
						visible = append(visible, item)
					}
				}
			}
			status.Secrets = len(visible)
			count, readErr := s.store.SecretAuditCountForOrganization(rc.Context, user.OrganizationID)
			if readErr != nil {
				return immediate(stateFailure(request.ID, readErr)), true
			}
			status.AuditRecords = count
		}
		return immediate(protocol.OK(request.ID, status)), true

	case "secrets.list":
		if result, denied := require("nelvi.secrets.read"); denied {
			return result, true
		}
		var input listQuery
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		organizationID := strings.TrimSpace(input.OrganizationID)
		if organizationID == "" {
			organizationID = user.OrganizationID
		} else if organizationID != user.OrganizationID {
			if !platformRootAdmin(user) {
				return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
			}
			_, ok, readErr := s.store.OrganizationByID(rc.Context, organizationID)
			if readErr != nil {
				return immediate(stateFailure(request.ID, readErr)), true
			}
			if !ok {
				return immediate(notFound(request.ID, "ORGANIZATION_NOT_FOUND", "Organisation wurde nicht gefunden.")), true
			}
		}
		items, readErr := s.secrets.ListForOrganization(rc.Context, organizationID)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		// System-scoped secrets remain visible only in the root administrator's
		// own Secrets view. They are not candidates for organization service bindings.
		if organizationID == user.OrganizationID && platformRootAdmin(user) {
			all, readErr := s.secrets.List(rc.Context)
			if readErr != nil {
				return immediate(stateFailure(request.ID, readErr)), true
			}
			for _, item := range all {
				if item.Scope == store.SecretScopeSystem {
					items = append(items, item)
				}
			}
		}
		if strings.TrimSpace(input.Query) != "" {
			filtered := items[:0]
			for _, item := range items {
				if matchesListQuery(input.Query, item.ID, item.Name, item.Description, item.Reference, item.Scope, item.ScopeID) {
					filtered = append(filtered, item)
				}
			}
			items = filtered
		}
		page, err := paginate(items, input.Limit, input.Cursor)
		if err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, page)), true

	case "secrets.create":
		if result, denied := require("nelvi.secrets.manage"); denied {
			return result, true
		}
		var input struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Scope       string `json:"scope"`
			ScopeID     string `json:"scopeId"`
			Value       string `json:"value"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		if err := s.validateSecretScope(rc.Context, user, input.Scope, input.ScopeID); err != nil {
			if response, ok := persistenceResponse(request.ID, err); ok {
				return immediate(response), true
			}
			return immediate(invalidParams(request.ID, err)), true
		}
		audit := s.secretAuditContext(rc, user)
		if strings.EqualFold(strings.TrimSpace(input.Scope), store.SecretScopeSystem) {
			audit.OrganizationID = ""
		}
		item, err := s.secrets.Create(rc.Context, secretservice.CreateInput{Name: input.Name, Description: input.Description, Scope: input.Scope, ScopeID: input.ScopeID, Value: input.Value}, audit)
		if err != nil {
			return immediate(secretError(request.ID, "SECRET_CREATE_FAILED", err)), true
		}
		return immediate(protocol.OK(request.ID, item)), true

	case "secrets.update":
		if result, denied := require("nelvi.secrets.manage"); denied {
			return result, true
		}
		var input struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			Description string `json:"description"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		audit, readErr := s.secretAuditContextForTarget(rc, user, input.ID)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		item, err := s.secrets.UpdateMetadata(rc.Context, input.ID, input.Name, input.Description, audit)
		if err != nil {
			return immediate(secretError(request.ID, "SECRET_UPDATE_FAILED", err)), true
		}
		return immediate(protocol.OK(request.ID, item)), true

	case "secrets.rotate":
		if result, denied := require("nelvi.secrets.manage"); denied {
			return result, true
		}
		var input struct {
			ID    string `json:"id"`
			Value string `json:"value"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		audit, readErr := s.secretAuditContextForTarget(rc, user, input.ID)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		item, err := s.secrets.Rotate(rc.Context, input.ID, input.Value, audit)
		if err != nil {
			return immediate(secretError(request.ID, "SECRET_ROTATE_FAILED", err)), true
		}
		return immediate(protocol.OK(request.ID, item)), true

	case "secrets.delete":
		if result, denied := require("nelvi.secrets.manage"); denied {
			return result, true
		}
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		audit, readErr := s.secretAuditContextForTarget(rc, user, input.ID)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		if err := s.secrets.Delete(rc.Context, input.ID, audit); err != nil {
			return immediate(secretError(request.ID, "SECRET_DELETE_FAILED", err)), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"deleted": true, "id": strings.TrimSpace(input.ID)})), true

	case "secrets.audit.list":
		if result, denied := require("nelvi.secrets.read"); denied {
			return result, true
		}
		if result, denied := require("nelvi.audit.read"); denied {
			return result, true
		}
		var input struct {
			Limit int `json:"limit"`
		}
		if len(request.Params) > 0 {
			if err := decode(request.Params, &input); err != nil {
				return immediate(invalidParams(request.ID, err)), true
			}
		}
		if input.Limit < 0 || input.Limit > 1000 {
			return immediate(invalidParams(request.ID, fmt.Errorf("limit muss zwischen 0 und 1000 liegen"))), true
		}
		items, readErr := s.secrets.AuditForOrganization(rc.Context, user.OrganizationID, input.Limit)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		count, readErr := s.store.SecretAuditCountForOrganization(rc.Context, user.OrganizationID)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"items": items, "total": count})), true
	}
	return dispatchResult{}, false
}

func (s *Server) secretAuditContext(rc *requestContext, user store.PublicUser) store.SecretAuditContext {
	return store.SecretAuditContext{OrganizationID: user.OrganizationID, UserID: user.ID, Username: user.Username, RequestID: rc.request.ID, ClientKind: rc.client.clientInfo.Kind, ClientName: rc.client.clientName, Retention: s.cfg.SecretsAuditRetention}
}

func (s *Server) secretAuditContextForTarget(rc *requestContext, user store.PublicUser, secretID string) (store.SecretAuditContext, error) {
	audit := s.secretAuditContext(rc, user)
	if platformRootAdmin(user) {
		item, ok, err := s.store.SecretByID(rc.Context, strings.TrimSpace(secretID))
		if err != nil {
			return store.SecretAuditContext{}, err
		}
		if ok && item.Scope == store.SecretScopeSystem {
			audit.OrganizationID = ""
		}
	}
	return audit, nil
}

func (s *Server) validateSecretScope(ctx context.Context, user store.PublicUser, scope, scopeID string) error {
	scope = strings.ToLower(strings.TrimSpace(scope))
	scopeID = strings.TrimSpace(scopeID)
	switch scope {
	case store.SecretScopeSystem:
		if !platformRootAdmin(user) {
			return errors.New("system secrets require a platform root administrator")
		}
		if scopeID != "" {
			return errors.New("system secret darf keine scopeId haben")
		}
		return nil
	case store.SecretScopeOrganization:
		if user.OrganizationID == "" {
			return errors.New("aktive Organisation ist für organization secrets erforderlich")
		}
		if scopeID != "" {
			return errors.New("organization secret darf keine scopeId haben")
		}
		return nil
	case store.SecretScopeBundle:
		if user.OrganizationID == "" {
			return errors.New("aktive Organisation ist für bundle secrets erforderlich")
		}
		if scopeID == "" {
			return errors.New("bundle secret benötigt eine scopeId (Bundle-Installation-ID)")
		}
		assignments, err := s.store.ListOrganizationBundles(ctx, user.OrganizationID)
		if err != nil {
			return fmt.Errorf("%w: %w", statebackend.ErrUnavailable, err)
		}
		for _, assignment := range assignments {
			if assignment.InstallationID == scopeID && assignment.Enabled {
				return nil
			}
		}
		return fmt.Errorf("Bundle-Installation %q ist der aktiven Organisation nicht zugeordnet", scopeID)
	case store.SecretScopeAddon:
		if user.OrganizationID == "" {
			return errors.New("aktive Organisation ist für addon secrets erforderlich")
		}
		if scopeID == "" {
			return errors.New("addon secret benötigt eine scopeId")
		}
		registered, ok := s.currentRegistry().Addon(scopeID)
		if !ok {
			return fmt.Errorf("Addon %q existiert nicht", scopeID)
		}
		if registered.Source.Kind == "bundle" {
			allowed, err := s.store.OrganizationBundleAllowed(ctx, user.OrganizationID, registered.Source.ID)
			if err != nil {
				return err
			}
			if !allowed {
				return fmt.Errorf("Addon %q gehört zu keinem aktiven Bundle der Organisation", scopeID)
			}
		}
		return nil
	default:
		return errors.New("scope muss system, organization, bundle oder addon sein")
	}
}

func secretError(id, code string, err error) protocol.Response {
	if response, ok := persistenceResponse(id, err); ok {
		return response
	}
	if errors.Is(err, secretservice.ErrLocked) {
		return protocol.FailWith(id, protocol.Error{Code: "SECRETS_LOCKED", Message: "Nelvi Secrets Service ist gesperrt. Master-Key konfigurieren und Core neu starten.", Category: "configuration", Retryable: false})
	}
	if strings.Contains(strings.ToLower(err.Error()), "not found") {
		return notFound(id, "SECRET_NOT_FOUND", "Secret wurde nicht gefunden.")
	}
	return failureResponse(id, protocol.Error{Code: code, Message: err.Error(), Category: "validation", Retryable: false}, err)
}
