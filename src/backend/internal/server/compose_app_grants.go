package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"
	"time"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

// Compose grants are capabilities scoped to one authenticated WS connection,
// user, organization and active immutable publication slot. A grant is NOT a
// visitor session and is never delivered by the public Compose HTTP data plane.
const composeGrantTTL = 5 * time.Minute
const maxComposeGrantsPerClient = 16

type composeAppGrant struct {
	AppID          string
	Host           string
	Path           string
	Slot           string
	UserID         string
	OrganizationID string
	ExpiresAt      time.Time
}

func newScopedGrantID() (string, error) {
	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil {
		return "", err
	}
	return hex.EncodeToString(token), nil
}

func composeGrantDenied(requestID string) protocol.Response {
	return protocol.FailWith(requestID, protocol.Error{Code: "COMPOSE_APP_GRANT_DENIED", Message: "Keine gültige Compose-App-Freigabe vorhanden.", Category: "permission", Retryable: false})
}

func (s *Server) allowedPublishedComposeApp(ctx context.Context, user store.PublicUser, host, pagePath, slot string) (string, bool, error) {
	appID, ownerOrg, ok, readErr := s.store.ResolvePublishedComposeApp(ctx, host, pagePath, slot)
	if readErr != nil {
		return "", false, readErr
	}
	if !ok || user.OrganizationID != ownerOrg {
		return "", false, nil
	}
	app, ok := s.appAuthorization(appID)
	if !ok || !appAllowsTarget(app.Targets, "compose") {
		return "", false, nil
	}
	bundleID := ""
	if app.SourceKind == "bundle" || app.SourceKind == "nar" {
		bundleID = app.BundleID
		if bundleID == "" {
			return "", false, nil
		}
	}
	decision, visible, err := s.authz.DecideBundle(ctx, user, app.LaunchPermission, bundleID)
	if err != nil || !visible || !decision.Allowed {
		return "", false, err
	}
	return appID, true, nil
}

// eligiblePublishedComposeGuestApp is the guest admission policy only; it never
// grants Core permissions or creates a visitor identity. A published slot is
// insufficient unless the developer AND site administrator both opted in.
// Until the isolated guest transport exists, the public website must fail closed.
func (s *Server) eligiblePublishedComposeGuestApp(ctx context.Context, host, pagePath, slot string) (string, bool, error) {
	appID, ownerOrg, siteAllowsGuest, published, readErr := s.store.ResolvePublishedComposeAppPolicy(ctx, host, pagePath, slot)
	if readErr != nil {
		return "", false, readErr
	}
	if !published || !siteAllowsGuest {
		return "", false, nil
	}
	app, found := s.appAuthorization(appID)
	if !found || !app.GuestAccess || !appAllowsTarget(app.Targets, "compose") {
		return "", false, nil
	}
	org, found, err := s.store.OrganizationByID(ctx, ownerOrg)
	if err != nil {
		return "", false, err
	}
	if !found || !org.Enabled {
		return "", false, nil
	}
	var orgCondition1 bool
	var orgReadErr1 error
	orgCondition1 = (app.SourceKind == "bundle" || app.SourceKind == "nar")
	if orgCondition1 {
		orgCondition1, orgReadErr1 = s.store.OrganizationBundleAllowed(ctx, ownerOrg, app.BundleID)
		if orgReadErr1 != nil {
			return "", false, orgReadErr1
		}
		orgCondition1 = !orgCondition1
	}
	if orgCondition1 {
		return "", false, nil
	}
	// A managed bundle must remain available to its owning organization.
	// Do not reuse a Workspace principal as an anonymous guest.
	return appID, true, nil
}

// eligiblePublishedComposeVisitorApp authorizes a separate visitor identity,
// NOT anonymous guest UI. The administrator must explicitly opt in (or have a
// legacy guest-enabled slot), and the signed app must declare public support.
// A registration-only portal never becomes eligible for guest-view.
func (s *Server) eligiblePublishedComposeVisitorApp(ctx context.Context, host, pagePath, slot string) (string, bool, error) {
	appID, ownerOrg, _, siteAllowsVisitors, published, readErr := s.store.ResolvePublishedComposeAppAdmission(ctx, host, pagePath, slot)
	if readErr != nil {
		return "", false, readErr
	}
	if !published || !siteAllowsVisitors {
		return "", false, nil
	}
	app, found := s.appAuthorization(appID)
	if !found || !app.GuestAccess || !appAllowsTarget(app.Targets, "compose") {
		return "", false, nil
	}
	org, found, err := s.store.OrganizationByID(ctx, ownerOrg)
	if err != nil {
		return "", false, err
	}
	if !found || !org.Enabled {
		return "", false, nil
	}
	var orgCondition2 bool
	var orgReadErr2 error
	orgCondition2 = (app.SourceKind == "bundle" || app.SourceKind == "nar")
	if orgCondition2 {
		orgCondition2, orgReadErr2 = s.store.OrganizationBundleAllowed(ctx, ownerOrg, app.BundleID)
		if orgReadErr2 != nil {
			return "", false, orgReadErr2
		}
		orgCondition2 = !orgCondition2
	}
	if orgCondition2 {
		return "", false, nil
	}
	return appID, true, nil
}

func (s *Server) dispatchComposeAppGrant(rc *requestContext, user store.PublicUser) dispatchResult {
	request, c := rc.request, rc.client
	if request.Context != nil && (request.Context.AppID != "" || request.Context.ComposeGrant != "") {
		return immediate(composeGrantDenied(request.ID))
	}
	switch request.Method {
	case "compose.apps.open":
		var input struct {
			Host string `json:"host"`
			Path string `json:"path"`
			Slot string `json:"slot"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err))
		}
		appID, ok, readErr := s.allowedPublishedComposeApp(rc.Context, user, input.Host, input.Path, input.Slot)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr))
		}
		if !ok {
			return immediate(composeGrantDenied(request.ID))
		}
		// Coordinates are bounded before storing them for future revalidation.
		if len(input.Host) > 253 || len(input.Path) > 1024 || len(input.Slot) > 128 {
			return immediate(composeGrantDenied(request.ID))
		}
		id, err := newScopedGrantID()
		if err != nil {
			return immediate(applicationError(request.ID, "COMPOSE_GRANT_CREATE_FAILED", err))
		}
		expires := time.Now().Add(composeGrantTTL)
		c.stateMu.Lock()
		if c.composeGrants == nil {
			c.composeGrants = make(map[string]composeAppGrant)
		}
		for key, grant := range c.composeGrants {
			if time.Now().After(grant.ExpiresAt) {
				delete(c.composeGrants, key)
			}
		}
		if len(c.composeGrants) >= maxComposeGrantsPerClient {
			c.stateMu.Unlock()
			return immediate(composeGrantDenied(request.ID))
		}
		c.composeGrants[id] = composeAppGrant{AppID: appID, Host: input.Host, Path: input.Path, Slot: input.Slot, UserID: user.ID, OrganizationID: user.OrganizationID, ExpiresAt: expires}
		c.stateMu.Unlock()
		return immediate(protocol.OK(request.ID, map[string]any{"grantId": id, "appId": appID, "expiresAt": expires.UTC().Format(time.RFC3339Nano)}))
	case "compose.apps.renew":
		// Rotate the existing per-connection capability without ever extending a
		// revoked, expired or unpublished grant. The caller cannot change the
		// target coordinates or app identity during renewal.
		var input struct {
			GrantID string `json:"grantId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err))
		}
		if len(input.GrantID) != 64 {
			return immediate(composeGrantDenied(request.ID))
		}
		c.stateMu.RLock()
		previous, exists := c.composeGrants[input.GrantID]
		c.stateMu.RUnlock()
		if !exists || previous.UserID != user.ID || previous.OrganizationID != user.OrganizationID || !time.Now().Before(previous.ExpiresAt) {
			return immediate(composeGrantDenied(request.ID))
		}
		appID, allowed, readErr := s.allowedPublishedComposeApp(rc.Context, user, previous.Host, previous.Path, previous.Slot)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr))
		}
		if !allowed || appID != previous.AppID {
			return immediate(composeGrantDenied(request.ID))
		}
		id, err := newScopedGrantID()
		if err != nil {
			return immediate(applicationError(request.ID, "COMPOSE_GRANT_CREATE_FAILED", err))
		}
		c.stateMu.Lock()
		// Recheck under the lock: close, logout, expiry or another renewal may
		// have invalidated the grant while the publication was revalidated.
		current, exists := c.composeGrants[input.GrantID]
		if !exists || current != previous || !time.Now().Before(current.ExpiresAt) {
			c.stateMu.Unlock()
			return immediate(composeGrantDenied(request.ID))
		}
		delete(c.composeGrants, input.GrantID)
		expires := time.Now().Add(composeGrantTTL)
		current.ExpiresAt = expires
		c.composeGrants[id] = current
		c.stateMu.Unlock()
		return immediate(protocol.OK(request.ID, map[string]any{"grantId": id, "appId": current.AppID, "expiresAt": expires.UTC().Format(time.RFC3339Nano)}))
	case "compose.apps.close":
		var input struct {
			GrantID string `json:"grantId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err))
		}
		if len(input.GrantID) != 64 {
			return immediate(composeGrantDenied(request.ID))
		}
		c.stateMu.Lock()
		grant, present := c.composeGrants[input.GrantID]
		if present && grant.UserID == user.ID && grant.OrganizationID == user.OrganizationID {
			delete(c.composeGrants, input.GrantID)
		}
		c.stateMu.Unlock()
		if !present || grant.UserID != user.ID || grant.OrganizationID != user.OrganizationID {
			return immediate(composeGrantDenied(request.ID))
		}
		return immediate(protocol.OK(request.ID, map[string]any{"closed": true}))
	}
	return immediate(composeGrantDenied(request.ID))
}

// Requests carrying a Compose grant must use only its published app identity,
// and must revalidate publication/permissions on EVERY action (not only open).
// Other Workspace requests retain their pre-existing authentication path.
func (s *Server) authorizeComposeGrantContext(c *client, request protocol.Request, user store.PublicUser) *protocol.Response {
	if request.Context == nil || request.Context.ComposeGrant == "" {
		return nil
	}
	deny := func() *protocol.Response { response := composeGrantDenied(request.ID); return &response }
	id := request.Context.ComposeGrant
	if len(id) != 64 || strings.TrimSpace(request.Context.AppID) == "" {
		return deny()
	}
	c.stateMu.RLock()
	grant, ok := c.composeGrants[id]
	c.stateMu.RUnlock()
	if !ok || grant.UserID != user.ID || grant.OrganizationID != user.OrganizationID || grant.AppID != request.Context.AppID || !time.Now().Before(grant.ExpiresAt) {
		return deny()
	}
	appID, allowed, readErr := s.allowedPublishedComposeApp(context.Background(), user, grant.Host, grant.Path, grant.Slot)
	if readErr != nil {
		response := stateFailure(request.ID, readErr)
		return &response
	}
	if !allowed || appID != grant.AppID {
		return deny()
	}
	return nil
}
