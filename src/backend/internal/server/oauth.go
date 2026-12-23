package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"nelvi/internal/statebackend"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"nelvi/internal/lockservice"
	"nelvi/internal/oauthclient"
	"nelvi/internal/protocol"
	secretservice "nelvi/internal/secrets"
	"nelvi/internal/store"
)

const oauthBrowserCookie = "__Host-nelvi-oauth-browser"

type oauthPending struct {
	AdminWorkspace                                                                         bool
	ProviderID, Mode, State, Nonce, Verifier, Browser, Host, UserID, OrganizationID, AppID string
	SessionID, Binding                                                                     string
	InstalledAt                                                                            time.Time
	Expires                                                                                time.Time
}
type oidcGrant struct {
	AdminWorkspace        bool
	UserID, Browser, Host string
	Expires               time.Time
}
type oauthConnection struct {
	UserID, OrganizationID, ProviderID, AppID string
	Binding                                   string
	InstalledAt                               time.Time
	Token                                     oauthclient.Token
	Updated                                   time.Time
}
type oauthManager struct {
	mu          sync.Mutex
	providers   map[string]oauthclient.Provider
	pending     map[string]oauthPending
	grants      map[string]oidcGrant
	connections map[string]oauthConnection
	tickets     map[string]oauthPending
	httpClient  *http.Client
	storage     oauthStateStorage
	protector   secretservice.Protector
}

func loadOAuthManager(file string) (*oauthManager, error) {
	m := &oauthManager{providers: map[string]oauthclient.Provider{}, pending: map[string]oauthPending{}, grants: map[string]oidcGrant{}, connections: map[string]oauthConnection{}, tickets: map[string]oauthPending{}, httpClient: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if file == "" {
		return m, nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	if len(data) > 1<<20 {
		return nil, errors.New("OAuth configuration exceeds 1 MiB")
	}
	providers, err := oauthclient.LoadJSON(data)
	if err != nil {
		return nil, err
	}
	for _, p := range providers {
		m.providers[p.ID] = p
	}
	return m, nil
}

// outboundOAuthClient retains legacy platform-configured providers, while
// app-managed endpoints are restricted to public networks at connect time.
func (m *oauthManager) outboundOAuthClient(p oauthclient.Provider) *http.Client {
	if p.AppManaged {
		return oauthclient.PublicNetworkClient(m.httpClient)
	}
	return m.httpClient
}

func (m *oauthManager) pruneLocked() {
	now := time.Now()
	for k, v := range m.pending {
		if !v.Expires.After(now) {
			delete(m.pending, k)
		}
	}
	for k, v := range m.grants {
		if !v.Expires.After(now) {
			delete(m.grants, k)
		}
	}
	for k, v := range m.tickets {
		if !v.Expires.After(now) {
			delete(m.tickets, k)
		}
	}
}
func (s *Server) oauthPublicProviders(ctx context.Context, host string) (map[string]any, error) {
	items := make([]map[string]string, 0)
	if s.oauth == nil {
		return map[string]any{"providers": items}, nil
	}
	providers, err := s.oauth.allProviders(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range providers {
		// Each configured provider belongs to its registered Workspace host.
		// Do not offer a provider on a domain where its callback cannot run.
		callback, err := url.Parse(p.RedirectURI)
		if p.Kind == "login" && err == nil && strings.EqualFold(callback.Host, host) {
			items = append(items, map[string]string{"id": p.ID, "name": p.Name})
		}
	}
	return map[string]any{"providers": items}, nil
}

// The shell obtains a same-origin, HttpOnly browser binding before opening the
// WebSocket. Connection tickets issued by that socket cannot be redeemed by
// somebody browsing a link from a different browser (OAuth login CSRF).
func (s *Server) handleOAuthBrowser(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if oauthBrowserFromRequest(r) == "" {
		browser, err := oauthclient.Random()
		if err != nil {
			oauthHTTPError(w, "OAuth entropy unavailable", http.StatusServiceUnavailable)
			return
		}
		secureCookie(w, browser)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleOAuthProviders(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		w.WriteHeader(405)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	payload, err := s.oauthPublicProviders(r.Context(), r.Host)
	if err != nil {
		oauthHTTPError(w, "state unavailable", 503)
		return
	}
	_ = json.NewEncoder(w).Encode(payload)
}
func oauthBrowserFromRequest(r *http.Request) string {
	v, err := r.Cookie(oauthBrowserCookie)
	if err != nil || len(v.Value) != 43 {
		return ""
	}
	return v.Value
}
func sameBrowser(a, b string) bool {
	return len(a) > 0 && len(a) == len(b) && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
func secureCookie(w http.ResponseWriter, browser string) {
	http.SetCookie(w, &http.Cookie{Name: oauthBrowserCookie, Value: browser, Path: "/", MaxAge: 600, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
}
func oauthHTTPError(w http.ResponseWriter, msg string, code int) {
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, msg, code)
}
func (s *Server) startOAuthLogin(r *http.Request, p oauthclient.Provider, browser string) (string, error) {
	state, err := oauthclient.Random()
	if err != nil {
		return "", err
	}
	nonce, err := oauthclient.Random()
	if err != nil {
		return "", err
	}
	verifier, err := oauthclient.Random()
	if err != nil {
		return "", err
	}
	d, err := oauthclient.Discover(r.Context(), s.oauth.httpClient, p)
	if err != nil {
		return "", err
	}
	location, err := oauthclient.AuthorizationURL(p, d.AuthorizationEndpoint, state, nonce, verifier)
	if err != nil {
		return "", err
	}
	if err := s.oauth.putPending(r.Context(), oauthPending{AdminWorkspace: isAdminWorkspace(r.Context()), ProviderID: p.ID, Mode: "login", State: state, Nonce: nonce, Verifier: verifier, Browser: browser, Host: r.Host, Expires: time.Now().Add(5 * time.Minute)}); err != nil {
		return "", err
	}
	return location, nil
}
func (s *Server) handleOAuthStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		w.WriteHeader(405)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	required, readErr := s.store.SetupRequired(r.Context())
	if readErr != nil {
		oauthHTTPError(w, "state unavailable", 503)
		return
	}
	if s.oauth == nil || required {
		oauthHTTPError(w, "OIDC unavailable", 404)
		return
	}
	providerID := r.URL.Query().Get("provider")
	p, ok, providerErr := s.oauth.provider(r.Context(), providerID)
	if providerErr != nil {
		oauthHTTPError(w, "state unavailable", 503)
		return
	}
	if !ok || p.Kind != "login" {
		oauthHTTPError(w, "unknown OIDC provider", 404)
		return
	}
	callback, _ := url.Parse(p.RedirectURI)
	if !strings.EqualFold(callback.Host, r.Host) || callback.Path != "/_nelvi/oauth/callback" {
		oauthHTTPError(w, "OIDC redirect host is not this Workspace domain", 400)
		return
	}
	_, _, recognized, readErr := s.workspaceHostDomain(r.Context(), r.Host)
	if readErr != nil {
		oauthHTTPError(w, "state unavailable", 503)
		return
	}
	if !recognized {
		oauthHTTPError(w, "unknown Workspace domain", 403)
		return
	}
	browser := oauthBrowserFromRequest(r)
	if browser == "" {
		var err error
		browser, err = oauthclient.Random()
		if err != nil {
			oauthHTTPError(w, "OAuth entropy unavailable", 503)
			return
		}
	}
	location, err := s.startOAuthLogin(r, p, browser)
	if err != nil {
		oauthHTTPError(w, "OIDC provider unavailable", 502)
		return
	}
	secureCookie(w, browser)
	http.Redirect(w, r, location, http.StatusFound)
}
func (s *Server) handleOAuthCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		w.WriteHeader(405)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if s.oauth == nil {
		oauthHTTPError(w, "OAuth unavailable", 404)
		return
	}
	state := r.URL.Query().Get("state")
	if state == "" || r.URL.Query().Get("error") != "" {
		oauthHTTPError(w, "OAuth authorization was denied", 401)
		return
	}
	pending, ok, readErr := s.oauth.takePending(r.Context(), state)
	if readErr != nil {
		if writePersistenceFailure(w, statebackend.Unavailable(readErr)) {
			return
		}
		oauthHTTPError(w, "OAuth state storage error", 503)
		return
	}
	if !ok || pending.AdminWorkspace != isAdminWorkspace(r.Context()) || !sameBrowser(pending.Browser, oauthBrowserFromRequest(r)) || !strings.EqualFold(pending.Host, r.Host) || time.Now().After(pending.Expires) {
		oauthHTTPError(w, "expired or mismatched OAuth callback", 401)
		return
	}
	p, providerOK, providerErr := s.oauth.provider(r.Context(), pending.ProviderID)
	if providerErr != nil {
		oauthHTTPError(w, "state unavailable", 503)
		return
	}
	if pending.Mode == "connection" {
		resolved, binding, status := s.oauthAppProvider(r.Context(), pending.AppID, pending.ProviderID, r.Host, false)
		if status == "state_unavailable" {
			oauthHTTPError(w, "state unavailable", 503)
			return
		}
		authorized, err := s.authorizeOAuthFlow(r.Context(), pending)
		if err != nil {
			oauthHTTPError(w, "state unavailable", 503)
			return
		}
		p, providerOK = resolved, status == "ready" && binding == pending.Binding && authorized
	}
	if !providerOK || p.Kind != pending.Mode {
		oauthHTTPError(w, "OAuth provider unavailable", 403)
		return
	}
	callback, _ := url.Parse(p.RedirectURI)
	if !strings.EqualFold(callback.Host, r.Host) || r.URL.Path != callback.Path {
		oauthHTTPError(w, "OAuth callback host mismatch", 403)
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		oauthHTTPError(w, "OAuth code missing", 400)
		return
	}
	endpoint := p.TokenEndpoint
	jwks := p.JWKSURI
	if p.Kind == "login" {
		d, err := oauthclient.Discover(r.Context(), s.oauth.httpClient, p)
		if err != nil {
			oauthHTTPError(w, "OIDC discovery failed", 502)
			return
		}
		endpoint = d.TokenEndpoint
		jwks = d.JWKSURI
	}
	token, err := oauthclient.Exchange(r.Context(), s.oauth.outboundOAuthClient(p), p, endpoint, code, pending.Verifier)
	if err != nil {
		oauthHTTPError(w, "OAuth token exchange failed", 401)
		return
	}
	if pending.Mode == "login" {
		if token.IDToken == "" {
			oauthHTTPError(w, "OIDC ID token missing", 401)
			return
		}
		subject, err := oauthclient.VerifyIDToken(r.Context(), s.oauth.httpClient, p, jwks, token.IDToken, pending.Nonce)
		if err != nil {
			oauthHTTPError(w, "OIDC ID token rejected", 401)
			return
		}
		userID := p.SubjectUserIDs[subject]
		if userID == "" {
			oauthHTTPError(w, "OIDC identity not linked to a Nelvi account", 403)
			return
		}
		linkedUser, ok, identityErr := s.store.UserByID(r.Context(), userID)
		if identityErr != nil {
			oauthHTTPError(w, "state unavailable", 503)
			return
		}
		if !ok || linkedUser.Kind != store.PrincipalHuman {
			oauthHTTPError(w, "OIDC identity has no access to this Workspace", 403)
			return
		}
		if isAdminWorkspace(r.Context()) {
			admin, found, readErr := s.store.UserByID(r.Context(), userID)
			if readErr != nil {
				oauthHTTPError(w, "state unavailable", 503)
				return
			}
			if !found || !adminWorkspaceUserAllowed(admin) {
				oauthHTTPError(w, "administrator group required", 403)
				return
			}
		}
		target, readErr := s.workspaceHostLoginOrganization(r.Context(), r.Host, userID)
		if readErr != nil {
			oauthHTTPError(w, "state unavailable", 503)
			return
		}
		if target == "" {
			oauthHTTPError(w, "OIDC identity has no access to this Workspace", 403)
			return
		}
		grant, err := oauthclient.Random()
		if err != nil {
			oauthHTTPError(w, "unable to finish OIDC login", 503)
			return
		}
		if err := s.oauth.putGrant(r.Context(), grant, oidcGrant{AdminWorkspace: pending.AdminWorkspace, UserID: userID, Host: r.Host, Browser: pending.Browser, Expires: time.Now().Add(90 * time.Second)}); err != nil {
			if writePersistenceFailure(w, statebackend.Unavailable(err)) {
				return
			}
			oauthHTTPError(w, "OAuth state storage error", 503)
			return
		}
		http.Redirect(w, r, "/#nelvi_oidc_grant="+url.QueryEscape(grant), http.StatusSeeOther)
		return
	}
	if pending.Mode != "connection" || pending.UserID == "" {
		oauthHTTPError(w, "invalid connection flow", 403)
		return
	}
	user, ok, identityErr := s.store.UserByID(r.Context(), pending.UserID)
	if identityErr != nil {
		oauthHTTPError(w, "state unavailable", 503)
		return
	}
	if !ok || (isAdminWorkspace(r.Context()) && !adminWorkspaceUserAllowed(user)) {
		oauthHTTPError(w, "organization access revoked", 403)
		return
	}
	allowed, readErr := s.workspaceHostAllows(r.Context(), r.Host, pending.OrganizationID)
	if readErr != nil {
		oauthHTTPError(w, "state unavailable", 503)
		return
	}
	if !allowed {
		oauthHTTPError(w, "organization access revoked", 403)
		return
	}
	_, authorized, readErr := s.store.CanAccessOrganization(r.Context(), user.ID, pending.OrganizationID)
	if readErr != nil {
		oauthHTTPError(w, "state unavailable", 503)
		return
	}
	if !authorized {
		oauthHTTPError(w, "organization membership revoked", 403)
		return
	}
	if pending.Binding != "" {
		if slices.Contains(p.Scopes, "openid") {
			if _, err := oauthclient.VerifyIDToken(r.Context(), s.oauth.outboundOAuthClient(p), p, p.JWKSURI, token.IDToken, pending.Nonce); err != nil {
				oauthHTTPError(w, "OIDC connection token rejected", 401)
				return
			}
		}
		if token.Scope == "" && p.AppManaged {
			oauthHTTPError(w, "OAuth provider did not confirm granted scopes", 403)
			return
		}
		if token.Scope == "" {
			token.Scope = strings.Join(p.Scopes, " ")
		}
		if !oauthSameScopes(p.Scopes, strings.Fields(token.Scope)) {
			oauthHTTPError(w, "OAuth provider granted different scopes", 403)
			return
		}
	}
	key := pending.UserID + "|" + pending.OrganizationID + "|" + pending.AppID + "|" + p.ID
	guard, lockErr := s.locks.Acquire(r.Context(), oauthConnectionLockKey(pending.AppID, key))
	if lockErr != nil {
		if writePersistenceFailure(w, statebackend.LockUnavailable(lockErr)) {
			return
		}
		oauthHTTPError(w, "Coordination lock unavailable", 503)
		return
	}
	unlock := guard.Release
	defer unlock()
	_, binding, status := s.oauthAppProvider(guard.Context(), pending.AppID, pending.ProviderID, r.Host, false)
	if status == "state_unavailable" {
		oauthHTTPError(w, "state unavailable", 503)
		return
	}
	authorized, readErr = s.authorizeOAuthFlow(guard.Context(), pending)
	if readErr != nil {
		oauthHTTPError(w, "state unavailable", 503)
		return
	}
	if status != "ready" || binding != pending.Binding || !authorized {
		oauthHTTPError(w, "OAuth authorization changed", 403)
		return
	}
	if err := guard.Context().Err(); err != nil {
		if writePersistenceFailure(w, statebackend.LockLost(lockservice.ContextError(guard.Context()))) {
			return
		}
		oauthHTTPError(w, "Coordination lock lost", 503)
		return
	}
	token.IDToken = ""
	if err := s.oauth.putConnection(guard.Context(), key, oauthConnection{UserID: pending.UserID, OrganizationID: pending.OrganizationID, ProviderID: p.ID, AppID: pending.AppID, Binding: pending.Binding, InstalledAt: pending.InstalledAt, Token: token, Updated: time.Now()}); err != nil {
		if writePersistenceFailure(w, statebackend.Unavailable(err)) {
			return
		}
		oauthHTTPError(w, "OAuth connection storage error", 503)
		return
	}
	http.Redirect(w, r, "/#nelvi_oauth_connected="+url.QueryEscape(p.ID), http.StatusSeeOther)
}
func (s *Server) exchangeOIDCGrant(rc *requestContext) dispatchResult {
	id := rc.request.ID
	required, readErr := s.store.SetupRequired(rc.Context)
	if readErr != nil {
		return immediate(stateFailure(id, readErr))
	}
	if s.oauth == nil || required {
		return immediate(protocol.FailWith(id, protocol.Error{Code: "OIDC_UNAVAILABLE", Message: "OIDC-Anmeldung nicht konfiguriert", Category: "authentication"}))
	}
	var input struct {
		Grant string `json:"grant"`
	}
	if err := decode(rc.request.Params, &input); err != nil {
		return immediate(invalidParams(id, err))
	}
	grant, ok, readErr := s.oauth.takeGrant(rc.Context, input.Grant)
	if readErr != nil {
		if errors.Is(readErr, errOAuthStateUnavailable) {
			return immediate(stateFailure(id, readErr))
		}
		return immediate(applicationError(id, "OAUTH_STORAGE_ERROR", readErr))
	}
	if !ok || grant.AdminWorkspace != rc.client.adminWorkspace || !sameBrowser(grant.Browser, rc.client.oauthBrowser) || !strings.EqualFold(rc.client.workspaceHost, grant.Host) || time.Now().After(grant.Expires) {
		return immediate(protocol.FailWith(id, protocol.Error{Code: "OIDC_GRANT_INVALID", Message: "Anmeldebestätigung ungültig oder abgelaufen", Category: "authentication"}))
	}
	user, ok, identityErr := s.store.UserByID(rc.Context, grant.UserID)
	if identityErr != nil {
		return immediate(stateFailure(id, identityErr))
	}
	if !ok || user.Kind != store.PrincipalHuman {
		return immediate(protocol.FailWith(id, protocol.Error{Code: "OIDC_ACCOUNT_DISABLED", Message: "Benutzer nicht verfügbar", Category: "authentication"}))
	}
	return s.finishLogin(rc, user, nil)
}

func (s *Server) dispatchOAuthConnections(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	id := rc.request.ID
	method := rc.request.Method
	if method != "auth.oauth2.connections" && !strings.HasPrefix(method, "auth.oauth2.connection.") {
		return dispatchResult{}, false
	}
	definition, ok := coreMethod(method)
	if !ok {
		return dispatchResult{}, false
	}
	for _, permission := range definition.Permissions {
		approved, err := s.oauthPermissionApproved(rc.Context, user, oauthRequestAppID(rc), permission)
		if err != nil {
			return immediate(stateFailure(id, err)), true
		}
		if !approved {
			return immediate(permissionDenied(id, permission)), true
		}
	}
	if s.oauth == nil {
		return immediate(applicationError(id, "OAUTH_UNAVAILABLE", errors.New("OAuth manager unavailable"))), true
	}
	keyPrefix := oauthConnectionKeyPrefix(rc, user)
	switch method {
	case "auth.oauth2.connections":
		appID := oauthRequestAppID(rc)
		providers, err := s.oauth.allProviders(rc.Context)
		if err != nil {
			if errors.Is(err, errOAuthStateUnavailable) {
				return immediate(stateFailure(id, err)), true
			}
			return immediate(applicationError(id, "OAUTH_STORAGE_ERROR", err)), true
		}
		items := s.oauthAppIntegrations(appID)
		providerIDs := make([]string, 0)
		for _, item := range items {
			providerIDs = append(providerIDs, item.Provider)
		}
		if len(items) == 0 {
			for providerID, provider := range providers {
				if provider.Kind == "connection" && provider.ClientID != "" && provider.RegistrationEndpoint == "" {
					providerIDs = append(providerIDs, providerID)
				}
			}
		}
		sort.Strings(providerIDs)
		list := make([]map[string]any, 0, len(providerIDs))
		for _, providerID := range providerIDs {
			p, binding, status := s.oauthAppProvider(rc.Context, appID, providerID, rc.client.workspaceHost, false)
			if status == "state_unavailable" {
				return immediate(stateUnavailable(id)), true
			}
			connection, exists, err := s.oauth.getConnection(rc.Context, keyPrefix+providerID)
			if err != nil {
				if errors.Is(err, errOAuthStateUnavailable) {
					return immediate(stateFailure(id, err)), true
				}
				return immediate(applicationError(id, "OAUTH_STORAGE_ERROR", err)), true
			}
			name := p.Name
			if name == "" {
				name = providerID
			}
			list = append(list, map[string]any{"id": providerID, "name": name, "status": status,
				"connected": status == "ready" && exists && connection.Binding == binding})
		}
		return immediate(protocol.OK(id, map[string]any{"connections": list})), true
	case "auth.oauth2.connection.disconnect":
		var input struct {
			Provider string `json:"provider"`
		}
		if err := decode(rc.request.Params, &input); err != nil {
			return immediate(invalidParams(id, err)), true
		}
		if input.Provider == "" || len(input.Provider) > 48 || strings.Trim(input.Provider, "abcdefghijklmnopqrstuvwxyz0123456789_-") != "" {
			return immediate(invalidParams(id, errors.New("invalid OAuth provider identifier"))), true
		}
		key := keyPrefix + input.Provider
		guard, lockErr := s.locks.Acquire(rc.Context, oauthConnectionLockKey(oauthRequestAppID(rc), key))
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
	case "auth.oauth2.connection.start", "auth.oauth2.connection.open":
		var input struct {
			Provider string `json:"provider"`
		}
		if err := decode(rc.request.Params, &input); err != nil {
			return immediate(invalidParams(id, err)), true
		}
		p, binding, status := s.oauthAppProvider(rc.Context, oauthRequestAppID(rc), input.Provider, rc.client.workspaceHost, true)
		if status == "commit_outcome_unknown" {
			return immediate(stateFailure(id, statebackend.ErrCommitUnknown)), true
		}
		if status == "commit_rejected" {
			return immediate(stateFailure(id, statebackend.ErrCommitRejected)), true
		}
		if status == "lock_lost" {
			return immediate(stateFailure(id, statebackend.ErrLockLost)), true
		}
		if status == "lock_unavailable" {
			return immediate(stateFailure(id, statebackend.ErrLockUnavailable)), true
		}
		if status == "state_unavailable" {
			return immediate(stateUnavailable(id)), true
		}
		if status != "ready" {
			return immediate(protocol.FailWith(id, protocol.Error{Code: "OAUTH_INTEGRATION_UNAVAILABLE", Message: "OAuth integration unavailable", Category: "configuration", Details: map[string]any{"status": status}})), true
		}
		callback, _ := url.Parse(p.RedirectURI)
		if !strings.EqualFold(callback.Host, rc.client.workspaceHost) || callback.Path != "/_nelvi/oauth/callback" {
			return immediate(invalidParams(id, errors.New("connection redirectUri must match the current Workspace host"))), true
		}
		// The one-time ticket must also be tied to the HTTP-only cookie
		// presented when the authenticated WebSocket was established.
		if rc.client.oauthBrowser == "" {
			return immediate(protocol.FailWith(id, protocol.Error{Code: "OAUTH_BROWSER_BINDING_REQUIRED", Message: "Browserbindung fehlt; Workspace erneut verbinden", Category: "authentication"})), true
		}
		ticket, err := oauthclient.Random()
		if err != nil {
			return immediate(applicationError(id, "OAUTH_RANDOM_FAILED", err)), true
		}
		_, _, session, _ := rc.client.authSnapshot()
		if binding != "" && (session.ID == "" || user.Kind != store.PrincipalHuman) {
			return immediate(permissionDenied(id, "nelvi.oauth2.connect")), true
		}
		var installedAt time.Time
		for _, item := range s.oauthAppIntegrations(oauthRequestAppID(rc)) {
			if item.Provider == p.ID {
				installedAt = item.InstalledAt
				break
			}
		}
		if err := s.oauth.putTicket(rc.Context, ticket, oauthPending{AdminWorkspace: rc.client.adminWorkspace, InstalledAt: installedAt, SessionID: session.ID, Binding: binding, Mode: "connection", ProviderID: p.ID, Host: rc.client.workspaceHost, Browser: rc.client.oauthBrowser, UserID: user.ID, OrganizationID: user.OrganizationID, AppID: oauthRequestAppID(rc), Expires: time.Now().Add(time.Minute)}); err != nil {
			if errors.Is(err, errOAuthStateUnavailable) {
				return immediate(stateFailure(id, err)), true
			}
			return immediate(applicationError(id, "OAUTH_STORAGE_ERROR", err)), true
		}
		return immediate(protocol.OK(id, map[string]any{"url": "/_nelvi/oauth/connect?ticket=" + url.QueryEscape(ticket)})), true
	case "auth.oauth2.connection.request", "auth.oauth2.connection.stream":
		return s.oauthConnectionRequest(rc, user), true
	}
	return dispatchResult{}, false
}
func (s *Server) handleOAuthConnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		w.WriteHeader(405)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if s.oauth == nil {
		oauthHTTPError(w, "OAuth unavailable", 404)
		return
	}
	ticket := r.URL.Query().Get("ticket")
	flow, ok, readErr := s.oauth.takeTicket(r.Context(), ticket)
	if readErr != nil {
		if writePersistenceFailure(w, statebackend.Unavailable(readErr)) {
			return
		}
		oauthHTTPError(w, "OAuth ticket storage error", 503)
		return
	}
	if !ok || flow.AdminWorkspace != isAdminWorkspace(r.Context()) || flow.Mode != "connection" || !strings.EqualFold(flow.Host, r.Host) || !sameBrowser(flow.Browser, oauthBrowserFromRequest(r)) {
		oauthHTTPError(w, "invalid connection ticket", 403)
		return
	}
	p, binding, status := s.oauthAppProvider(r.Context(), flow.AppID, flow.ProviderID, r.Host, false)
	if status == "state_unavailable" {
		oauthHTTPError(w, "state unavailable", 503)
		return
	}
	authorized, readErr := s.authorizeOAuthFlow(r.Context(), flow)
	if readErr != nil {
		oauthHTTPError(w, "state unavailable", 503)
		return
	}
	if status != "ready" || binding != flow.Binding || !authorized {
		oauthHTTPError(w, "OAuth provider unavailable", 404)
		return
	}
	state, err := oauthclient.Random()
	if err != nil {
		oauthHTTPError(w, "OAuth unavailable", 503)
		return
	}
	verifier, err := oauthclient.Random()
	if err != nil {
		oauthHTTPError(w, "OAuth unavailable", 503)
		return
	}
	browser := flow.Browser
	if flow.Binding != "" && slices.Contains(p.Scopes, "openid") {
		flow.Nonce, err = oauthclient.Random()
		if err != nil {
			oauthHTTPError(w, "OAuth unavailable", 503)
			return
		}
	}
	location, err := oauthclient.AuthorizationURL(p, p.AuthorizationEndpoint, state, flow.Nonce, verifier)
	if err != nil {
		oauthHTTPError(w, "OAuth provider invalid", 500)
		return
	}
	flow.State = state
	flow.Verifier = verifier
	flow.Browser = browser
	flow.Expires = time.Now().Add(5 * time.Minute)
	if err := s.oauth.putPending(r.Context(), flow); err != nil {
		if writePersistenceFailure(w, statebackend.Unavailable(err)) {
			return
		}
		oauthHTTPError(w, "OAuth state storage error", 503)
		return
	}
	secureCookie(w, browser)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, location, http.StatusFound)
}
func (s *Server) oauthConnectionRequest(rc *requestContext, user store.PublicUser) dispatchResult {
	id := rc.request.ID
	var input struct {
		Provider string `json:"provider"`
		Method   string `json:"method"`
		URL      string `json:"url"`
		Body     string `json:"body"`
	}
	if err := decode(rc.request.Params, &input); err != nil {
		return immediate(invalidParams(id, err))
	}
	p, binding, status := s.oauthAppProvider(rc.Context, oauthRequestAppID(rc), input.Provider, rc.client.workspaceHost, false)
	if status == "state_unavailable" {
		return immediate(stateUnavailable(id))
	}
	if status != "ready" {
		return immediate(invalidParams(id, errors.New("unknown OAuth provider")))
	}
	u, err := url.Parse(input.URL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return immediate(invalidParams(id, errors.New("only absolute HTTPS resource URLs are allowed")))
	}
	allowed := false
	for _, origin := range p.AllowedOrigins {
		ou, _ := url.Parse(origin)
		if u.Scheme == ou.Scheme && strings.EqualFold(u.Host, ou.Host) {
			allowed = true
		}
	}
	if !allowed {
		return immediate(protocol.FailWith(id, protocol.Error{Code: "OAUTH_TARGET_DENIED", Message: "Resource origin is not enabled for this provider", Category: "permission"}))
	}
	method := strings.ToUpper(input.Method)
	if method == "" {
		method = "GET"
	}
	if method != "GET" && method != "POST" && method != "PUT" && method != "PATCH" && method != "DELETE" {
		return immediate(invalidParams(id, errors.New("unsupported HTTP method")))
	}
	if len(input.Body) > 256*1024 {
		return immediate(invalidParams(id, errors.New("request body too large")))
	}
	key := oauthConnectionKeyPrefix(rc, user) + p.ID
	connection, found, storageErr := s.oauth.getConnection(rc.Context, key)
	if storageErr != nil {
		if errors.Is(storageErr, errOAuthStateUnavailable) {
			return immediate(stateFailure(id, storageErr))
		}
		return immediate(applicationError(id, "OAUTH_STORAGE_ERROR", storageErr))
	}
	if !found || connection.Binding != binding {
		return immediate(protocol.FailWith(id, protocol.Error{Code: "OAUTH_NOT_CONNECTED", Message: "Provider connection missing", Category: "authentication"}))
	}
	if !connection.Token.ExpiresAt.IsZero() && time.Until(connection.Token.ExpiresAt) < time.Minute {
		guard, lockErr := s.locks.Acquire(rc.Context, oauthConnectionLockKey(oauthRequestAppID(rc), key))
		if lockErr != nil {
			return immediate(lockFailure(id, lockErr))
		}
		defer guard.Release()
		unlock := guard.Release
		// The application may have been removed or replaced while waiting.
		_, currentBinding, currentStatus := s.oauthAppProvider(guard.Context(), oauthRequestAppID(rc), p.ID, rc.client.workspaceHost, false)
		if currentStatus == "state_unavailable" {
			return immediate(stateUnavailable(id))
		}
		if currentStatus != "ready" || currentBinding != binding {
			return immediate(protocol.FailWith(id, protocol.Error{Code: "OAUTH_CONNECTION_CHANGED", Message: "OAuth authorization changed", Category: "conflict"}))
		}
		current, exists, readErr := s.oauth.getConnection(guard.Context(), key)
		if readErr != nil {
			unlock()
			if errors.Is(readErr, errOAuthStateUnavailable) {
				return immediate(stateFailure(id, readErr))
			}
			return immediate(applicationError(id, "OAUTH_STORAGE_ERROR", readErr))
		}
		if !exists || !current.Updated.Equal(connection.Updated) {
			unlock()
			return immediate(protocol.FailWith(id, protocol.Error{Code: "OAUTH_CONNECTION_CHANGED", Message: "Connection changed during refresh", Category: "conflict"}))
		}
		if err := lockservice.Validate(guard.Context()); err != nil {
			return immediate(guardFailure(id, err))
		}
		next, err := oauthclient.Refresh(guard.Context(), s.oauth.outboundOAuthClient(p), p, p.TokenEndpoint, current.Token)
		if err != nil {
			if guard.Context().Err() != nil {
				return immediate(guardFailure(id, lockservice.ContextError(guard.Context())))
			}
			return immediate(protocol.FailWith(id, protocol.Error{Code: "OAUTH_REFRESH_FAILED", Message: "OAuth connection expired; reconnect required", Category: "authentication"}))
		}
		if binding != "" && !oauthSameScopes(p.Scopes, strings.Fields(next.Scope)) {
			return immediate(protocol.FailWith(id, protocol.Error{Code: "OAUTH_SCOPE_CHANGED", Message: "OAuth scopes changed; reconnect required", Category: "permission"}))
		}
		next.IDToken = ""
		connection.Token, connection.Updated = next, time.Now()
		if err := lockservice.ContextError(guard.Context()); err != nil {
			return immediate(guardFailure(id, err))
		}
		saveErr := s.oauth.putConnection(guard.Context(), key, connection)
		unlock()
		if saveErr != nil {
			if errors.Is(saveErr, errOAuthStateUnavailable) {
				return immediate(stateFailure(id, saveErr))
			}
			return immediate(applicationError(id, "OAUTH_STORAGE_ERROR", saveErr))
		}
	}
	request, err := http.NewRequestWithContext(rc.Context, method, u.String(), strings.NewReader(input.Body))
	if err != nil {
		return immediate(invalidParams(id, err))
	}
	request.Header.Set("Authorization", "Bearer "+connection.Token.AccessToken)
	if rc.request.Method == "auth.oauth2.connection.stream" {
		request.Header.Set("Accept", "text/event-stream")
	} else {
		request.Header.Set("Accept", "application/json")
	}
	if input.Body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	if rc.request.Method == "auth.oauth2.connection.stream" {
		// The same provider, token, app/tenant and origin checks above apply.
		// The upstream request starts only after the WS stream descriptor is sent.
		c := rc.client
		_, _, originalSession, authenticated := c.authSnapshot()
		if !authenticated || originalSession.ID == "" || originalSession.UserID != user.ID || originalSession.OrganizationID != user.OrganizationID {
			return immediate(permissionDenied(id, "nelvi.oauth2.request"))
		}
		originalRequest := rc.request
		appID := oauthRequestAppID(rc)
		verify := func(ctx context.Context) bool {
			// Do not refresh or rewrite the live WebSocket identity from an
			// asynchronous stream. Revalidate the exact original session.
			if c.closed.Load() {
				return false
			}
			_, _, activeSession, ok := c.authSnapshot()
			if !ok || activeSession.ID != originalSession.ID || activeSession.OrganizationID != user.OrganizationID {
				return false
			}
			ctx = adminWorkspaceContext(ctx, c.adminWorkspace)
			saved, ok, err := s.store.SessionByID(ctx, originalSession.ID)
			if err != nil || !ok || saved.UserID != user.ID || saved.OrganizationID != user.OrganizationID {
				return false
			}
			principal, ok, err := s.store.ContextualUser(ctx, user.ID, user.OrganizationID)
			if err != nil || !ok || !principal.Enabled || (c.adminWorkspace && !adminWorkspaceUserAllowed(principal)) {
				return false
			}
			allowed, err := s.workspaceHostAllows(ctx, c.workspaceHost, principal.OrganizationID)
			if err != nil || !allowed {
				return false
			}
			if s.cfg.SafeMode || s.cfg.RecoveryMode {
				return false
			}
			approved, err := s.oauthPermissionApproved(ctx, principal, appID, "nelvi.oauth2.request")
			if err != nil || !approved || s.authorizeAppContext(ctx, originalRequest, principal) != nil {
				return false
			}
			_, currentBinding, currentStatus := s.oauthAppProvider(ctx, appID, p.ID, c.workspaceHost, false)
			if currentStatus != "ready" || currentBinding != binding {
				return false
			}
			current, exists, err := s.oauth.getConnection(ctx, key)
			return err == nil && exists && current.Binding == binding && current.Updated.Equal(connection.Updated)
		}
		descriptor, start := s.prepareOAuthEventStream(c, request, s.oauth.outboundOAuthClient(p), verify)
		return dispatchResult{response: protocol.OK(id, descriptor), afterSend: start}
	}
	res, err := s.oauth.outboundOAuthClient(p).Do(request)
	if err != nil {
		return immediate(applicationError(id, "OAUTH_RESOURCE_FAILED", err))
	}
	defer res.Body.Close()
	limited, err := io.ReadAll(io.LimitReader(res.Body, 512*1024+1))
	if err != nil {
		return immediate(applicationError(id, "OAUTH_RESOURCE_FAILED", err))
	}
	if len(limited) > 512*1024 {
		return immediate(protocol.FailWith(id, protocol.Error{Code: "OAUTH_RESPONSE_TOO_LARGE", Message: "OAuth resource response too large", Category: "validation"}))
	}
	return immediate(protocol.OK(id, map[string]any{"status": res.StatusCode, "body": string(limited), "contentType": res.Header.Get("Content-Type")}))
}

// Different apps cannot access one another's OAuth grants, even if they run
// for the same person inside the same Workspace and request the same provider.
func oauthRequestAppID(rc *requestContext) string {
	if rc.request.Context == nil {
		return ""
	}
	return strings.TrimSpace(rc.request.Context.AppID)
}
func oauthConnectionKeyPrefix(rc *requestContext, user store.PublicUser) string {
	return user.ID + "|" + user.OrganizationID + "|" + oauthRequestAppID(rc) + "|"
}
