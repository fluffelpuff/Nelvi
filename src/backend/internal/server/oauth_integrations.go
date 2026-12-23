package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"nelvi/internal/authz"
	"nelvi/internal/lockservice"
	"net/url"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/oauthclient"
	"nelvi/internal/protocol"
	"nelvi/internal/statebackend"
	"nelvi/internal/store"
)

// App-to-provider assignments come from the validated, installed NAR and the
// existing organization grant. No independent integration registry is needed.
type oauthAppIntegration struct {
	nar.OAuthIntegration
	InstalledAt time.Time
}

func (s *Server) oauthAppIntegrations(appID string) []oauthAppIntegration {
	if appID == "" {
		return nil
	}
	app, ok := s.appAuthorization(appID)
	if !ok {
		return nil
	}
	return app.OAuthIntegrations
}

func (s *Server) oauthIntegrationStatus(ctx context.Context, p oauthclient.Provider, item nar.OAuthIntegration, host string) string {
	if s.oauth.protector == nil {
		return "secrets_unavailable"
	}
	if p.Kind != "connection" {
		return "provider_configuration_required"
	}
	for _, scope := range item.Scopes {
		if !slices.Contains(p.Scopes, scope) {
			return "provider_scope_unavailable"
		}
	}
	callback, err := url.Parse(p.RedirectURI)
	if err != nil || callback.Path != "/_nelvi/oauth/callback" || !strings.EqualFold(callback.Host, host) {
		return "callback_host_unavailable"
	}
	if p.ClientID != "" {
		if slices.Contains(item.Scopes, "openid") && (p.Issuer == "" || p.JWKSURI == "") {
			return "provider_configuration_required"
		}
		return "ready"
	}
	_, unsupported, readErr := s.oauth.storage.OAuthRecord(ctx, oauthKey("registration-unsupported", p.ID))
	if readErr != nil {
		return "state_unavailable"
	}
	if unsupported {
		return "registration_unsupported"
	}
	if p.RegistrationEndpoint != "" || p.DiscoverRegistration {
		_, failed, readErr := s.oauth.storage.OAuthRecord(ctx, oauthKey("registration-failure", p.ID))
		if readErr != nil {
			return "state_unavailable"
		}
		if failed {
			return "registration_failed"
		}
		return "registration_required"
	}
	return "client_credentials_required"
}

func (s *Server) oauthAppProvider(ctx context.Context, appID, providerID, host string, provision bool) (oauthclient.Provider, string, string) {
	p, _, readErr := s.oauth.provider(ctx, providerID)
	if readErr != nil {
		return p, "", "state_unavailable"
	}
	items := s.oauthAppIntegrations(appID)
	if len(items) == 0 {
		if p.Kind == "connection" && p.ClientID != "" && p.RegistrationEndpoint == "" {
			return p, "", "ready"
		}
		return p, "", "provider_unavailable"
	}
	for _, item := range items {
		if item.Provider != providerID {
			continue
		}
		if p.ID == "" && item.Registration != nil && provision {
			var err error
			p, err = s.ensureAppOAuthProvider(ctx, item.OAuthIntegration, host)
			if err != nil {
				if errors.Is(err, statebackend.ErrCommitUnknown) {
					return p, "", "commit_outcome_unknown"
				}
				if errors.Is(err, statebackend.ErrCommitRejected) {
					return p, "", "commit_rejected"
				}
				if errors.Is(err, statebackend.ErrLockLost) {
					return p, "", "lock_lost"
				}
				if errors.Is(err, statebackend.ErrLockUnavailable) {
					return p, "", "lock_unavailable"
				}
				if errors.Is(err, errOAuthStateUnavailable) {
					return p, "", "state_unavailable"
				}
				return p, "", "registration_failed"
			}
		}
		status := s.oauthIntegrationStatus(ctx, p, item.OAuthIntegration, host)
		if status == "state_unavailable" {
			return p, "", status
		}
		if p.ID == "" && item.Registration != nil {
			status = "registration_required"
		}
		if (status == "registration_required" || status == "registration_failed") && provision {
			var err error
			p, err = s.ensureOAuthRegistration(ctx, p.ID)
			if err != nil {
				if errors.Is(err, statebackend.ErrCommitUnknown) {
					return p, "", "commit_outcome_unknown"
				}
				if errors.Is(err, statebackend.ErrCommitRejected) {
					return p, "", "commit_rejected"
				}
				if errors.Is(err, statebackend.ErrLockLost) {
					return p, "", "lock_lost"
				}
				if errors.Is(err, statebackend.ErrLockUnavailable) {
					return p, "", "lock_unavailable"
				}
				if errors.Is(err, errOAuthStateUnavailable) {
					return p, "", "state_unavailable"
				}
				if errors.Is(err, oauthclient.ErrRegistrationUnsupported) {
					return p, "", "registration_unsupported"
				}
				return p, "", "registration_failed"
			}
			status = s.oauthIntegrationStatus(ctx, p, item.OAuthIntegration, host)
		}
		if status != "ready" {
			return p, "", status
		}
		p.Scopes = slices.Clone(item.Scopes)
		sort.Strings(p.Scopes)
		// Bind the token to the approved scope set, provider configuration and
		// installation lifetime. An ordinary app version update retains it.
		encoded, _ := json.Marshal(struct {
			Provider    oauthclient.Provider
			InstalledAt time.Time
		}{p, item.InstalledAt})
		digest := sha256.Sum256(encoded)
		return p, hex.EncodeToString(digest[:]), status
	}
	return oauthclient.Provider{}, "", "integration_not_declared"
}

// ensureAppOAuthProvider registers package-declared, non-secret protocol metadata
// in the *existing* encrypted OAuth provider store. The signed NAR and the
// administrator's installation grant are its only authorization sources.
// There is deliberately no second app-provider registry or credential store.
func (s *Server) ensureAppOAuthProvider(ctx context.Context, item nar.OAuthIntegration, host string) (oauthclient.Provider, error) {
	guard, lockErr := s.locks.Acquire(ctx, "oauth.provider:"+item.Provider)
	if lockErr != nil {
		return oauthclient.Provider{}, lockErr
	}
	unlock := guard.Release
	defer unlock()
	existing, exists, readErr := s.oauth.provider(guard.Context(), item.Provider)
	if readErr != nil {
		return oauthclient.Provider{}, readErr
	}
	if exists {
		return existing, nil // never overwrite a platform-configured provider
	}
	// A platform administrator's explicit disabled state is authoritative.
	managed, readErr := s.oauth.managedProviderIDs(guard.Context())
	if readErr != nil {
		return oauthclient.Provider{}, readErr
	}
	if managed[item.Provider] {
		return oauthclient.Provider{}, errors.New("OAuth provider disabled")
	}
	if item.Registration == nil || s.oauth.protector == nil {
		return oauthclient.Provider{}, errors.New("automatic OAuth registration not declared")
	}
	if err := nar.ValidateOAuthIntegrations([]nar.OAuthIntegration{item}, []string{"nelvi.oauth2.connect"}, ""); err != nil {
		return oauthclient.Provider{}, err
	}
	callback := &url.URL{Scheme: "https", Host: host, Path: "/_nelvi/oauth/callback"}
	if callback.Hostname() == "" || callback.User != nil || strings.ContainsAny(host, "/?#@") {
		return oauthclient.Provider{}, errors.New("invalid Workspace callback hostname")
	}
	meta := item.Registration
	p := oauthclient.Provider{ID: item.Provider, Kind: "connection", Name: meta.Name,
		Issuer: meta.Issuer, AuthorizationEndpoint: meta.AuthorizationEndpoint,
		TokenEndpoint: meta.TokenEndpoint, JWKSURI: meta.JWKSURI,
		RegistrationEndpoint: meta.RegistrationEndpoint, DiscoverRegistration: meta.DiscoverRegistration, AllowedOrigins: slices.Clone(meta.AllowedOrigins),
		Scopes: slices.Clone(item.Scopes), RedirectURI: callback.String(), AppManaged: true}
	if err := oauthclient.ValidateProvider(p); err != nil {
		return oauthclient.Provider{}, err
	}
	if err := lockservice.ContextError(guard.Context()); err != nil {
		return p, err
	}
	if err := s.oauth.saveProvider(guard.Context(), p); err != nil {
		return oauthclient.Provider{}, err
	}
	return p, nil
}

func (s *Server) ensureOAuthRegistration(ctx context.Context, providerID string) (oauthclient.Provider, error) {
	guard, lockErr := s.locks.Acquire(ctx, "oauth.provider:"+providerID)
	if lockErr != nil {
		return oauthclient.Provider{}, lockErr
	}
	ctx = guard.Context()
	unlock := guard.Release
	defer unlock()
	p, ok, readErr := s.oauth.provider(ctx, providerID)
	if readErr != nil {
		return p, readErr
	}
	if !ok {
		return p, errors.New("OAuth provider unavailable")
	}
	if p.ClientID != "" {
		return p, nil
	}
	if s.oauth.protector == nil {
		return p, errors.New("OAuth registration unavailable")
	}
	if p.RegistrationEndpoint == "" && p.DiscoverRegistration {
		endpoint, jwks, err := oauthclient.DiscoverClientRegistration(ctx, s.oauth.httpClient, p)
		if err != nil {
			if errors.Is(err, oauthclient.ErrRegistrationUnsupported) {
				_ = s.oauth.save(guard.Context(), "registration-unsupported", p.ID, true, time.Now().Add(5*time.Minute))
			}
			return p, err
		}
		p.RegistrationEndpoint = endpoint
		if p.JWKSURI == "" {
			p.JWKSURI = jwks
		}
		// Retain the discovered, verified protocol configuration in the
		// existing protected provider store. No extra registry is created.
		if err := lockservice.ContextError(guard.Context()); err != nil {
			return p, err
		}
		if err := s.oauth.saveProvider(guard.Context(), p); err != nil {
			return p, err
		}
	}
	if p.RegistrationEndpoint == "" {
		return p, oauthclient.ErrRegistrationUnsupported
	}
	registered, err := oauthclient.Register(ctx, s.oauth.httpClient, p, p.RegistrationEndpoint)
	if err != nil {
		// Keep a short-lived, non-sensitive diagnostic in the OAuth store so
		// app status and platform administration report the same failure.
		_ = s.oauth.save(guard.Context(), "registration-failure", p.ID, true, time.Now().Add(time.Minute))
		return p, err
	}
	p.ClientID, p.ClientSecret = registered.ClientID, registered.ClientSecret
	if err := lockservice.ContextError(guard.Context()); err != nil {
		return p, err
	}
	if err := s.oauth.saveProvider(guard.Context(), p); err != nil {
		return p, err
	}
	return p, nil
}

func (s *Server) provisionInstalledOAuth(rc *requestContext, user store.PublicUser, installation narstore.Installation) {
	if s.oauth == nil || !installation.Enabled || rc.client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(rc.Context, 10*time.Second)
	defer cancel()
	for _, app := range installation.Components {
		for _, item := range app.OAuthIntegrations {
			// The package selects an existing trusted provider ID only. Remote
			// endpoints and credentials are exclusively platform configuration.
			_, _, status := s.oauthAppProvider(ctx, app.ID, item.Provider, rc.client.workspaceHost, true)
			s.auditBundle(ctx, user, "oauth.integration.provision", map[string]string{
				"installationId": installation.ID, "appId": app.ID, "provider": item.Provider, "status": status,
			})
		}
	}
}

func (s *Server) oauthIntegrationOverview(ctx context.Context, host, locale string) ([]OAuthIntegrationView, error) {
	apps, err := s.narStore.AppComponents(false)
	if err != nil {
		return nil, err
	}
	providers, err := s.oauth.allProviders(ctx)
	if err != nil {
		return nil, err
	}
	rows := make([]OAuthIntegrationView, 0)
	for _, app := range apps {
		for _, item := range app.Document.App.OAuthIntegrations {
			status := s.oauthIntegrationStatus(ctx, providers[item.Provider], item, host)
			if status == "state_unavailable" {
				return nil, errOAuthStateUnavailable
			}
			if providers[item.Provider].ID == "" && item.Registration != nil {
				status = "registration_required"
			}
			if !app.Enabled {
				status = "app_disabled"
			}
			rows = append(rows, OAuthIntegrationView{AppID: app.Document.ID, Provider: item.Provider, Scopes: strings.Join(item.Scopes, " "), Status: status, StatusLabel: oauthStatusLabel(locale, status)})
		}
	}
	return rows, nil
}

func oauthInstallNeedsApproval(next, current []narstore.Component) bool {
	before := make(map[string][]nar.OAuthIntegration)
	for _, component := range current {
		if len(component.OAuthIntegrations) > 0 {
			before[component.ID] = component.OAuthIntegrations
		}
	}
	for _, component := range next {
		previous := before[component.ID]
		if len(component.OAuthIntegrations) != len(previous) {
			return true
		}
		for _, item := range component.OAuthIntegrations {
			if !slices.ContainsFunc(previous, func(old nar.OAuthIntegration) bool {
				return old.Provider == item.Provider && oauthSameScopes(old.Scopes, item.Scopes) && reflect.DeepEqual(old.Registration, item.Registration)
			}) {
				return true
			}
		}
		delete(before, component.ID)
	}
	return len(before) > 0
}

func oauthSameScopes(expected, granted []string) bool {
	if len(expected) != len(granted) {
		return false
	}
	actual := slices.Clone(granted)
	sort.Strings(actual)
	want := slices.Clone(expected)
	sort.Strings(want)
	return slices.Equal(want, actual)
}

// oauthPermissionApproved allows the permission already approved by the
// administrator during NAR installation. It is NOT a platform-wide IAM grant:
// only a visible, installed, enabled NAR app with declared OAuth integrations
// and the specific permission may invoke the corresponding OAuth methods.
func (s *Server) oauthPermissionApproved(ctx context.Context, user store.PublicUser, appID, permission string) (bool, error) {
	authority, err := s.actorAuthority(ctx, user)
	if err != nil || !authority.Found {
		return false, err
	}
	user = authority.User
	if user.Kind != store.PrincipalHuman || !user.Enabled {
		return false, nil
	}
	decision := authz.DecideSnapshot(authority, permission)
	if decision.Allowed {
		return true, nil
	}
	if appID == "" || (permission != "nelvi.oauth2.connect" && permission != "nelvi.oauth2.request") {
		return false, nil
	}
	app, exists := s.appAuthorization(appID)
	if !exists || len(app.OAuthIntegrations) == 0 ||
		(app.SourceKind != "nar" && app.SourceKind != "nar-system") ||
		!slices.Contains(app.Permissions, permission) {
		return false, nil
	}
	return s.appResourceAuthorizedForAuthority(authority, appID), nil
}

func (s *Server) authorizeOAuthFlow(ctx context.Context, flow oauthPending) (bool, error) {
	if flow.SessionID == "" {
		return !flow.AdminWorkspace && flow.Binding == "", nil // pre-existing legacy flows
	}
	session, ok, err := s.store.SessionByID(ctx, flow.SessionID)
	if err != nil {
		return false, err
	}
	if !ok || session.UserID != flow.UserID || session.OrganizationID != flow.OrganizationID {
		return false, nil
	}
	ctx = adminWorkspaceContext(ctx, flow.AdminWorkspace)
	allowed, err := s.workspaceHostAllows(ctx, flow.Host, flow.OrganizationID)
	if err != nil || !allowed {
		return false, err
	}
	user, ok, err := s.store.ContextualUser(ctx, flow.UserID, flow.OrganizationID)
	if err != nil {
		return false, err
	}
	if !ok || !user.Enabled || user.Kind != store.PrincipalHuman || (flow.AdminWorkspace && !adminWorkspaceUserAllowed(user)) {
		return false, nil
	}
	approved, err := s.oauthPermissionApproved(ctx, user, flow.AppID, "nelvi.oauth2.connect")
	if err != nil || !approved {
		return false, err
	}
	if flow.AppID == "" {
		return flow.Binding == "", nil
	}
	request := protocol.Request{Method: "auth.oauth2.connection.start", Context: &protocol.ClientContext{AppID: flow.AppID}}
	denied := s.authorizeAppContext(ctx, request, user)
	if denied != nil && denied.Error != nil && denied.Error.Code == "SERVICE_UNAVAILABLE" {
		return false, statebackend.ErrUnavailable
	}
	return denied == nil, nil
}

func oauthStatusLabel(locale, status string) string {
	labels := map[string][2]string{
		"ready":                           {"Bereit", "Ready"},
		"connected":                       {"Verbunden", "Connected"},
		"reconnect_required":              {"Erneut verbinden", "Reconnect required"},
		"app_disabled":                    {"App deaktiviert", "App disabled"},
		"app_unavailable":                 {"App nicht verfügbar", "App unavailable"},
		"registration_required":           {"Registrierung ausstehend", "Registration pending"},
		"registration_failed":             {"Registrierung fehlgeschlagen", "Registration failed"},
		"registration_unsupported":        {"Anbieter erlaubt keine automatische Registrierung", "Provider does not support automatic registration"},
		"secrets_unavailable":             {"OAuth-Speicher nicht eingerichtet", "OAuth storage not configured"},
		"provider_configuration_required": {"Anbieter-Konfiguration fehlt", "Provider configuration required"},
		"provider_scope_unavailable":      {"Scope beim Anbieter nicht freigegeben", "Scope unavailable for this provider"},
		"callback_host_unavailable":       {"Anbieter für diese Workspace-Domain nicht eingerichtet", "Provider not configured for this Workspace domain"},
		"client_credentials_required":     {"Client-Zugangsdaten erforderlich", "Client credentials required"},
		"provider_unavailable":            {"Anbieter nicht verfügbar", "Provider unavailable"},
		"integration_not_declared":        {"Integration nicht deklariert", "Integration not declared"},
	}
	if label, ok := labels[status]; ok {
		if locale == "de-DE" {
			return label[0]
		}
		return label[1]
	}
	return status
}
