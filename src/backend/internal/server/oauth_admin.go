package server

import (
	"encoding/json"
	"errors"
	"nelvi/internal/lockservice"
	"sort"
	"strings"
	"time"

	"nelvi/internal/oauthclient"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

// OAuth provider settings are instance-wide. The platform administrator is
// required even for direct RPC callers; no organizational role bypasses it.
func (s *Server) dispatchOAuthAdministration(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	id := rc.request.ID
	if strings.HasPrefix(rc.request.Method, "auth.oauth2.providers.manage.") {
		if denied := s.refreshActor(rc.Context, &user, id); denied != nil {
			return immediate(*denied), true
		}
	}
	switch rc.request.Method {
	case "auth.oauth2.providers.manage.list":
		if !platformRootAdmin(user) {
			return immediate(protocol.FailWith(id, protocol.Error{Code: "PERMISSION_DENIED", Message: "Nur Nelvi-Hauptadministratoren können Login-Provider verwalten", Category: "permission"})), true
		}
		if s.oauth == nil {
			return immediate(protocol.OK(id, OAuthProvidersView{Providers: []OAuthProviderView{}, LoginProviders: []OAuthProviderView{}, Bindings: []OAuthBindingView{}, Integrations: []OAuthIntegrationView{}})), true
		}
		providers, err := s.oauth.providerSummary(rc.Context)
		if err != nil {
			if errors.Is(err, errOAuthStateUnavailable) {
				return immediate(stateFailure(id, err)), true
			}
			return immediate(applicationError(id, "OAUTH_STORAGE_ERROR", err)), true
		}
		// This list is visible to Nelvi platform administrators only. It never
		// contains OAuth secrets or tokens, just explicit immutable subject links.
		bindings := []OAuthBindingView{}
		all, err := s.oauth.allProviders(rc.Context)
		if err != nil {
			if errors.Is(err, errOAuthStateUnavailable) {
				return immediate(stateFailure(id, err)), true
			}
			return immediate(applicationError(id, "OAUTH_STORAGE_ERROR", err)), true
		}
		for _, provider := range all {
			for subject, userID := range provider.SubjectUserIDs {
				username := userID
				linked, ok, identityErr := s.store.UserByID(rc.Context, userID)
				if identityErr != nil {
					return immediate(stateFailure(id, identityErr)), true
				}
				if ok {
					username = linked.Username
				}
				bindings = append(bindings, OAuthBindingView{ProviderID: provider.ID, ProviderName: provider.Name, Subject: subject, Username: username})
			}
		}
		sort.Slice(bindings, func(i, j int) bool {
			return bindings[i].ProviderID+"|"+bindings[i].Subject < bindings[j].ProviderID+"|"+bindings[j].Subject
		})
		loginProviders := make([]OAuthProviderView, 0, len(providers))
		for _, provider := range providers {
			if provider.Kind == "login" {
				loginProviders = append(loginProviders, provider)
			}
		}
		host := ""
		if rc.client != nil {
			host = rc.client.workspaceHost
		}
		locale, localeErr := s.resolveLocale(rc.Context, user, requestLocale(rc.request))
		if localeErr != nil {
			return immediate(stateFailure(id, localeErr)), true
		}
		integrations, err := s.oauthIntegrationOverview(rc.Context, host, locale)
		if err != nil {
			if errors.Is(err, errOAuthStateUnavailable) {
				return immediate(stateFailure(id, err)), true
			}
			return immediate(applicationError(id, "OAUTH_INTEGRATION_READ_FAILED", err)), true
		}
		return immediate(protocol.OK(id, OAuthProvidersView{Ready: s.oauth.protector != nil, Providers: providers, LoginProviders: loginProviders, Bindings: bindings, Integrations: integrations})), true
	case "auth.oauth2.providers.manage.save":
		if !platformRootAdmin(user) {
			return immediate(protocol.FailWith(id, protocol.Error{Code: "PERMISSION_DENIED", Message: "Nur Hauptadministratoren", Category: "permission"})), true
		}
		if s.oauth == nil || s.oauth.protector == nil {
			return immediate(protocol.FailWith(id, protocol.Error{Code: "OAUTH_LOCKED", Message: "Zuerst Nelvi Secrets-Master-Key konfigurieren", Category: "validation"})), true
		}
		var input struct {
			ID                    string `json:"id"`
			Name                  string `json:"name"`
			Kind                  string `json:"kind"`
			Issuer                string `json:"issuer"`
			AuthorizationEndpoint string `json:"authorizationEndpoint"`
			TokenEndpoint         string `json:"tokenEndpoint"`
			JWKSURI               string `json:"jwksUri"`
			ClientID              string `json:"clientId"`
			RegistrationEndpoint  string `json:"registrationEndpoint"`
			ClientSecret          string `json:"clientSecret"`
			RedirectURI           string `json:"redirectUri"`
			Scopes                string `json:"scopes"`
			AllowedOrigins        string `json:"allowedOrigins"`
			SubjectUserIDs        string `json:"subjectUserIds"`
		}
		if err := decode(rc.request.Params, &input); err != nil {
			return immediate(invalidParams(id, err)), true
		}
		p := oauthclient.Provider{
			ID: strings.TrimSpace(input.ID), Name: strings.TrimSpace(input.Name), Kind: strings.TrimSpace(input.Kind),
			Issuer: strings.TrimSpace(input.Issuer), AuthorizationEndpoint: strings.TrimSpace(input.AuthorizationEndpoint),
			TokenEndpoint: strings.TrimSpace(input.TokenEndpoint), JWKSURI: strings.TrimSpace(input.JWKSURI),
			ClientID: strings.TrimSpace(input.ClientID), RegistrationEndpoint: strings.TrimSpace(input.RegistrationEndpoint), ClientSecret: input.ClientSecret, RedirectURI: strings.TrimSpace(input.RedirectURI),
			Scopes: splitOAuthEntries(input.Scopes), AllowedOrigins: splitOAuthEntries(input.AllowedOrigins),
		}
		guard, lockErr := s.locks.Acquire(rc.Context, "oauth.provider:"+p.ID)
		if lockErr != nil {
			return immediate(lockFailure(id, lockErr)), true
		}
		unlock := guard.Release
		defer unlock()
		old, ok, providerErr := s.oauth.provider(guard.Context(), p.ID)
		if providerErr != nil {
			return immediate(stateFailure(id, providerErr)), true
		}
		if ok {
			if p.ClientID == "" && (p.RegistrationEndpoint == "" || p.RegistrationEndpoint == old.RegistrationEndpoint) {
				p.ClientID = old.ClientID
			}
			if p.RegistrationEndpoint == "" {
				p.RegistrationEndpoint = old.RegistrationEndpoint
			}
			if p.ClientSecret == "" && p.ClientID == old.ClientID {
				p.ClientSecret = old.ClientSecret
			}
			if strings.TrimSpace(input.SubjectUserIDs) == "" {
				p.SubjectUserIDs = old.SubjectUserIDs
			}
		}
		if strings.TrimSpace(input.SubjectUserIDs) != "" {
			if err := json.Unmarshal([]byte(input.SubjectUserIDs), &p.SubjectUserIDs); err != nil {
				return immediate(invalidParams(id, errors.New("subjectUserIds must be a JSON object mapping immutable OIDC subjects to Nelvi user IDs"))), true
			}
		}
		if err := lockservice.ContextError(guard.Context()); err != nil {
			return immediate(guardFailure(id, err)), true
		}
		if err := s.oauth.saveProvider(guard.Context(), p); err != nil {
			if errors.Is(err, errOAuthStateUnavailable) {
				return immediate(stateFailure(id, err)), true
			}
			return immediate(invalidParams(id, err)), true
		}
		return immediate(protocol.OK(id, map[string]any{"saved": p.ID})), true
	case "auth.oauth2.providers.manage.subject.bind", "auth.oauth2.providers.manage.subject.unbind":
		if !platformRootAdmin(user) {
			return immediate(permissionDenied(id, "nelvi.settings.write")), true
		}
		if s.oauth == nil || s.oauth.protector == nil {
			return immediate(invalidParams(id, errors.New("OAuth provider storage is locked"))), true
		}
		var input struct {
			ProviderID string `json:"providerId"`
			Subject    string `json:"subject"`
			UserID     string `json:"userId"`
		}
		if err := decode(rc.request.Params, &input); err != nil {
			return immediate(invalidParams(id, err)), true
		}
		providerID := strings.TrimSpace(input.ProviderID)
		subject := strings.TrimSpace(input.Subject)
		if providerID == "" || subject == "" || len(subject) > 512 || strings.ContainsAny(subject, "\r\n\x00") {
			return immediate(invalidParams(id, errors.New("a valid provider and immutable OIDC subject are required"))), true
		}
		guard, lockErr := s.locks.Acquire(rc.Context, "oauth.provider:"+providerID)
		if lockErr != nil {
			return immediate(lockFailure(id, lockErr)), true
		}
		defer guard.Release()
		provider, exists, providerErr := s.oauth.provider(guard.Context(), providerID)
		if providerErr != nil {
			return immediate(stateFailure(id, providerErr)), true
		}
		if !exists || provider.Kind != "login" {
			return immediate(invalidParams(id, errors.New("select an existing OIDC login provider"))), true
		}
		if provider.SubjectUserIDs == nil {
			provider.SubjectUserIDs = map[string]string{}
		}
		if rc.request.Method == "auth.oauth2.providers.manage.subject.bind" {
			linked, ok, identityErr := s.store.UserByID(guard.Context(), strings.TrimSpace(input.UserID))
			if identityErr != nil {
				return immediate(stateFailure(id, identityErr)), true
			}
			if !ok || linked.Kind != store.PrincipalHuman {
				return immediate(invalidParams(id, errors.New("select an existing human Nelvi user"))), true
			}
			provider.SubjectUserIDs[subject] = linked.ID
		} else {
			if _, exists := provider.SubjectUserIDs[subject]; !exists {
				return immediate(notFound(id, "OIDC_SUBJECT_NOT_FOUND", "OIDC subject is not linked")), true
			}
			delete(provider.SubjectUserIDs, subject)
		}
		if err := s.oauth.saveProvider(guard.Context(), provider); err != nil {
			if errors.Is(err, errOAuthStateUnavailable) {
				return immediate(stateFailure(id, err)), true
			}
			return immediate(invalidParams(id, err)), true
		}
		return immediate(protocol.OK(id, map[string]any{"saved": providerID, "subject": subject})), true
	case "auth.oauth2.providers.manage.delete":
		if !platformRootAdmin(user) {
			return immediate(protocol.FailWith(id, protocol.Error{Code: "PERMISSION_DENIED", Message: "Nur Hauptadministratoren", Category: "permission"})), true
		}
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(rc.request.Params, &input); err != nil {
			return immediate(invalidParams(id, err)), true
		}
		if s.oauth == nil {
			return immediate(invalidParams(id, errors.New("provider unavailable"))), true
		}
		providerID := strings.TrimSpace(input.ID)
		guard, lockErr := s.locks.Acquire(rc.Context, "oauth.provider:"+providerID)
		if lockErr != nil {
			return immediate(lockFailure(id, lockErr)), true
		}
		unlock := guard.Release
		defer unlock()
		if err := lockservice.ContextError(guard.Context()); err != nil {
			return immediate(guardFailure(id, err)), true
		}
		if err := s.oauth.disableProvider(guard.Context(), providerID); err != nil {
			if errors.Is(err, errOAuthStateUnavailable) {
				return immediate(stateFailure(id, err)), true
			}
			return immediate(invalidParams(id, err)), true
		}
		return immediate(protocol.OK(id, map[string]any{"disabled": true})), true
	case "auth.oauth2.my-connections":
		if s.oauth == nil {
			return immediate(protocol.OK(id, OAuthConnectionListView{Connections: []OAuthConnectionView{}})), true
		}
		connections, err := s.oauth.listConnections(rc.Context, user.ID+"|"+user.OrganizationID+"|")
		if err != nil {
			if errors.Is(err, errOAuthStateUnavailable) {
				return immediate(stateFailure(id, err)), true
			}
			return immediate(applicationError(id, "OAUTH_STORAGE_ERROR", err)), true
		}
		providers, err := s.oauth.allProviders(rc.Context)
		if err != nil {
			if errors.Is(err, errOAuthStateUnavailable) {
				return immediate(stateFailure(id, err)), true
			}
			return immediate(applicationError(id, "OAUTH_STORAGE_ERROR", err)), true
		}
		host := rc.client.workspaceHost
		locale, localeErr := s.resolveLocale(rc.Context, user, requestLocale(rc.request))
		if localeErr != nil {
			return immediate(stateFailure(id, localeErr)), true
		}
		list := []OAuthConnectionView{}
		for _, c := range connections {
			name := c.ProviderID
			if p, ok := providers[c.ProviderID]; ok {
				name = p.Name
			}
			_, binding, status := s.oauthAppProvider(rc.Context, c.AppID, c.ProviderID, host, false)
			if status == "state_unavailable" {
				return immediate(stateUnavailable(id)), true
			}
			if c.AppID != "" {
				req := protocol.Request{Method: "auth.oauth2.connection.start", Context: &protocol.ClientContext{AppID: c.AppID}}
				approved, err := s.oauthPermissionApproved(rc.Context, user, c.AppID, "nelvi.oauth2.connect")
				if err != nil {
					return immediate(stateFailure(id, err)), true
				}
				denied := s.authorizeAppContext(rc.Context, req, user)
				if denied != nil && denied.Error != nil && denied.Error.Code == "SERVICE_UNAVAILABLE" {
					return immediate(stateUnavailable(id)), true
				}
				if denied != nil || !approved {
					status = "app_unavailable"
				}
			}
			if status == "ready" {
				if binding == c.Binding {
					status = "connected"
				} else {
					status = "reconnect_required"
				}
			}
			list = append(list, OAuthConnectionView{Provider: c.ProviderID, Name: name, AppID: c.AppID, Status: status, StatusLabel: oauthStatusLabel(locale, status), Updated: c.Updated.Format(time.RFC3339)})
		}
		return immediate(protocol.OK(id, OAuthConnectionListView{Connections: list})), true
	case "auth.oauth2.my-disconnect":
		var input struct {
			Provider string `json:"provider"`
			AppID    string `json:"appId"`
		}
		if err := decode(rc.request.Params, &input); err != nil {
			return immediate(invalidParams(id, err)), true
		}
		if input.Provider == "" || len(input.Provider) > 48 || len(input.AppID) > 200 || strings.Contains(input.AppID, "|") {
			return immediate(invalidParams(id, errors.New("invalid connection identifier"))), true
		}
		if s.oauth == nil {
			return immediate(protocol.OK(id, map[string]any{"disconnected": true})), true
		}
		key := user.ID + "|" + user.OrganizationID + "|" + input.AppID + "|" + input.Provider
		guard, lockErr := s.locks.Acquire(rc.Context, oauthConnectionLockKey(input.AppID, key))
		if lockErr != nil {
			return immediate(lockFailure(id, lockErr)), true
		}
		unlock := guard.Release
		defer unlock()
		if err := lockservice.ContextError(guard.Context()); err != nil {
			return immediate(guardFailure(id, err)), true
		}
		if err := s.oauth.deleteConnection(guard.Context(), key); err != nil {
			if errors.Is(err, errOAuthStateUnavailable) {
				return immediate(stateFailure(id, err)), true
			}
			return immediate(applicationError(id, "OAUTH_STORAGE_ERROR", err)), true
		}
		return immediate(protocol.OK(id, map[string]any{"disconnected": true})), true
	}
	return dispatchResult{}, false
}
func splitOAuthEntries(text string) []string {
	result := []string{}
	for _, v := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' || r == ' ' }) {
		if v = strings.TrimSpace(v); v != "" {
			result = append(result, v)
		}
	}
	return result
}
