package server

import (
	"context"
	"nelvi/internal/authz"
	"time"

	"nelvi/internal/distribution"
	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/protocol"
	"nelvi/internal/serviceruntime"
	"nelvi/internal/store"
)

// System surface sessions are short-lived per-connection, per-Core-session
// capabilities. The system image/route trust is rooted ONLY in the loaded
// distribution manifest and its two content-addressed NAR installations.
// This temporary capability registry is NOT a new authentication system.
// The Core-controlled HTTP/WebSocket transport is limited to pinned service
// routes; ordinary NAPP access to frames remains prohibited.
const systemSurfaceTTL = 2 * time.Minute
const maxSystemSurfacesPerConnection = 16

type systemSurfaceSession struct {
	ID              string
	ConnectionID    string
	CoreSessionID   string
	UserID          string
	OrganizationID  string
	WorkspaceHost   string
	AdminWorkspace  bool
	WindowID        string
	ServiceID       string
	SurfaceID       string
	AppID           string
	InstanceID      string
	ServiceSHA256   string
	AppSHA256       string
	ExpiresAt       time.Time
	RouteID         string
	BootstrapTicket string
	CookieHash      string
}

func systemSurfaceDenied(requestID string) protocol.Response {
	return protocol.FailWith(requestID, protocol.Error{Code: "SYSTEM_SURFACE_DENIED", Message: "Systemoberfläche nicht autorisiert oder nicht verfügbar.", Category: "permission", Retryable: false})
}

// verifySystemArtifact binds the content-addressed NAR component back to the
// selected, immutable artifact path + digest, never to NAR-provided flags.
func (s *Server) verifySystemArtifact(componentID, artifactPath, digest, format string) (narstore.ResolvedComponent, bool) {
	if s.narStore == nil {
		return narstore.ResolvedComponent{}, false
	}
	resolved, err := s.narStore.ResolvedComponent(componentID, true)
	if err != nil || resolved.Document == nil || resolved.Document.Format != format || !resolved.Managed {
		return narstore.ResolvedComponent{}, false
	}
	installed, found, err := s.narStore.Get(resolved.BundleID)
	if err != nil || !found || !installed.Enabled || installed.Status != "enabled" || installed.SourceType != narstore.SourceTypeDistribution || !installed.Managed || installed.ManagedSource != "distribution/"+artifactPath || installed.SHA256 != digest {
		return narstore.ResolvedComponent{}, false
	}
	return resolved, true
}

func (s *Server) systemSurfaceAuthorized(ctx context.Context, user store.PublicUser, item distribution.SystemUISurface, instanceID string) (bool, error) {
	if (s.isConsumerWorkspace(ctx) && !consumerMethodAllowed("system.surfaces.open")) || !s.workspaceAppAllowed(ctx, item.AppID) || (isAdminWorkspace(ctx) && !adminWorkspaceUserAllowed(user)) || s.cfg.SafeMode || s.cfg.RecoveryMode || !user.Enabled || user.OrganizationID == "" || user.Kind == store.PrincipalComposeVisitor || s.services == nil || s.narStore == nil || s.authz == nil {
		return false, nil
	}
	authority, authorityErr := s.store.AuthorizationSnapshot(ctx, user.ID, user.OrganizationID, "")
	if authorityErr != nil {
		return false, authorityErr
	}
	if !authority.Found {
		return false, nil
	}
	user = authority.User
	if !authz.DecideSnapshot(authority, item.Permission).Allowed {
		return false, nil
	}
	app, ok := s.verifySystemArtifact(item.AppID, item.AppArtifactPath, item.AppSHA256, nar.FormatApp)
	if !ok || !authority.VisibleBundles[app.BundleID] {
		return false, nil
	}
	appAuth, ok := s.appAuthorization(item.AppID)
	if !ok || !appAllowsTarget(appAuth.Targets, "workspace") || (appAuth.LaunchPermission != "" && !authz.DecideSnapshot(authority, appAuth.LaunchPermission).Allowed) {
		return false, nil
	}
	service, ok := s.verifySystemArtifact(item.ServiceID, item.ServiceArtifactPath, item.ServiceSHA256, nar.FormatService)
	if !ok || service.Document.Service == nil || service.Document.Service.Execution != "container" {
		return false, nil
	}
	if !authority.AllowedBundles[service.BundleID] {
		return false, nil
	}
	for _, instance := range s.services.Status().Instances {
		if instance.ID != instanceID || instance.ServiceID != item.ServiceID || instance.BundleID != service.BundleID || instance.State != serviceruntime.StateRunning || instance.DesiredState != "running" {
			continue
		}
		// The physical target is already selected by the existing service
		// runtime. A platform admin MUST NOT cross tenant boundaries here.
		switch instance.Scope {
		case "organization":
			return instance.OrganizationID == user.OrganizationID && instance.UserID == "", nil
		case "user":
			return instance.OrganizationID == user.OrganizationID && instance.UserID == user.ID, nil
		case "system":
			return instance.OrganizationID == "" && instance.UserID == "", nil
		}
	}
	return false, nil
}

func (s *Server) dispatchSystemSurfaces(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	request := rc.request
	if result, handled := s.dispatchSystemFileDelegations(rc, user); handled {
		return result, true
	}
	switch request.Method {
	case "system.surfaces.open":
		if request.Context != nil && (request.Context.AppID != "" || request.Context.ComposeGrant != "") {
			return immediate(systemSurfaceDenied(request.ID)), true
		}
		var input struct {
			AppID      string `json:"appId"`
			ServiceID  string `json:"serviceId"`
			SurfaceID  string `json:"surfaceId"`
			InstanceID string `json:"instanceId"`
			WindowID   string `json:"windowId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		if !nar.ValidIdentifier(input.ServiceID) || !nar.ValidIdentifier(input.SurfaceID) || len(input.InstanceID) > 256 || len(input.InstanceID) == 0 || !protocol.ValidateID(input.WindowID) || len(input.WindowID) > 128 {
			return immediate(systemSurfaceDenied(request.ID)), true
		}
		item, found := s.distributionManifest.SystemUISurface(input.ServiceID, input.SurfaceID)
		allowed := false
		if found && item.AppID == input.AppID {
			var readErr error
			allowed, readErr = s.systemSurfaceAuthorized(rc.Context, user, item, input.InstanceID)
			if readErr != nil {
				return immediate(stateFailure(request.ID, readErr)), true
			}
		}
		if !allowed {
			return immediate(systemSurfaceDenied(request.ID)), true
		}
		_, _, coreSession, valid := rc.client.authSnapshot()
		if !valid || coreSession.ID == "" || coreSession.UserID != user.ID || coreSession.OrganizationID != user.OrganizationID || rc.client.connectionID == "" || !time.Now().Before(coreSession.ExpiresAt) {
			return immediate(systemSurfaceDenied(request.ID)), true
		}
		id, err := newScopedGrantID()
		if err != nil {
			return immediate(applicationError(request.ID, "SYSTEM_SURFACE_CREATE_FAILED", err)), true
		}
		expiresAt := time.Now().Add(systemSurfaceTTL)
		if coreSession.ExpiresAt.Before(expiresAt) {
			expiresAt = coreSession.ExpiresAt
		}
		routeID, routeErr := newScopedGrantID()
		bootstrap, ticketErr := newScopedGrantID()
		if routeErr != nil || ticketErr != nil {
			return immediate(systemSurfaceDenied(request.ID)), true
		}
		grant := systemSurfaceSession{RouteID: routeID, BootstrapTicket: bootstrap, ID: id, ConnectionID: rc.client.connectionID, CoreSessionID: coreSession.ID, UserID: user.ID, OrganizationID: user.OrganizationID, WorkspaceHost: rc.client.workspaceHost, AdminWorkspace: rc.client.adminWorkspace, WindowID: input.WindowID, ServiceID: item.ServiceID, SurfaceID: item.SurfaceID, AppID: item.AppID, InstanceID: input.InstanceID, ServiceSHA256: item.ServiceSHA256, AppSHA256: item.AppSHA256, ExpiresAt: expiresAt}
		s.systemSurfaceMu.Lock()
		if s.systemSurfaceSessions == nil {
			s.systemSurfaceSessions = make(map[string]systemSurfaceSession)
		}
		count := 0
		for key, current := range s.systemSurfaceSessions {
			if time.Now().After(current.ExpiresAt) {
				delete(s.systemSurfaceSessions, key)
				continue
			}
			if current.ConnectionID == grant.ConnectionID {
				count++
			}
		}
		if count >= maxSystemSurfacesPerConnection {
			s.systemSurfaceMu.Unlock()
			return immediate(systemSurfaceDenied(request.ID)), true
		}
		s.systemSurfaceSessions[id] = grant
		s.systemSurfaceMu.Unlock()
		return immediate(protocol.OK(request.ID, s.systemSurfaceDescriptor(grant, true))), true
	case "system.surfaces.status", "system.surfaces.renew", "system.surfaces.close":
		if request.Context != nil && (request.Context.AppID != "" || request.Context.ComposeGrant != "") {
			return immediate(systemSurfaceDenied(request.ID)), true
		}
		var input struct {
			SurfaceSessionID string `json:"surfaceSessionId"`
			WindowID         string `json:"windowId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		if len(input.SurfaceSessionID) != 64 || !protocol.ValidateID(input.WindowID) || len(input.WindowID) > 128 {
			return immediate(systemSurfaceDenied(request.ID)), true
		}
		_, _, coreSession, authenticated := rc.client.authSnapshot()
		if !authenticated || coreSession.ID == "" || coreSession.UserID != user.ID || coreSession.OrganizationID != user.OrganizationID {
			return immediate(systemSurfaceDenied(request.ID)), true
		}
		s.systemSurfaceMu.Lock()
		active, found := s.systemSurfaceSessions[input.SurfaceSessionID]
		s.systemSurfaceMu.Unlock()
		if !found || active.WindowID != input.WindowID || active.CoreSessionID != coreSession.ID || active.ConnectionID != rc.client.connectionID || active.WorkspaceHost != rc.client.workspaceHost || active.AdminWorkspace != rc.client.adminWorkspace || active.UserID != user.ID || active.OrganizationID != user.OrganizationID || !time.Now().Before(active.ExpiresAt) || !time.Now().Before(coreSession.ExpiresAt) {
			return immediate(systemSurfaceDenied(request.ID)), true
		}
		// Before *each* status, rotation and close, re-check artifact provenance,
		// user rights, organization/app visibility and live NService identity.
		item, registered := s.distributionManifest.SystemUISurface(active.ServiceID, active.SurfaceID)
		allowed := false
		if registered && item.AppID == active.AppID && item.ServiceSHA256 == active.ServiceSHA256 && item.AppSHA256 == active.AppSHA256 {
			var readErr error
			allowed, readErr = s.systemSurfaceAuthorized(rc.Context, user, item, active.InstanceID)
			if readErr != nil {
				return immediate(stateFailure(request.ID, readErr)), true
			}
		}
		if !allowed {
			s.dropSystemSurfaceSession(active.ID)
			return immediate(systemSurfaceDenied(request.ID)), true
		}
		switch request.Method {
		case "system.surfaces.status":
			return immediate(protocol.OK(request.ID, s.systemSurfaceDescriptor(active, false))), true
		case "system.surfaces.close":
			old := active
			s.systemSurfaceMu.Lock()
			current, ok := s.systemSurfaceSessions[active.ID]
			if ok && current == old {
				delete(s.systemSurfaceSessions, active.ID)
			}
			s.systemSurfaceMu.Unlock()
			if !ok || current != active {
				return immediate(systemSurfaceDenied(request.ID)), true
			}
			if s.store != nil {
				cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				if err := s.store.RevokeFileDelegationsForRoute(cleanupCtx, active.RouteID); err != nil {
					return immediate(applicationError(request.ID, "FILE_DELEGATION_REVOKE_FAILED", err)), true
				}
			}
			return immediate(protocol.OK(request.ID, map[string]any{"closed": true})), true
		case "system.surfaces.renew":
			id, err := newScopedGrantID()
			if err != nil {
				return immediate(applicationError(request.ID, "SYSTEM_SURFACE_RENEW_FAILED", err)), true
			}
			bootstrap, ticketErr := newScopedGrantID()
			if ticketErr != nil {
				return immediate(systemSurfaceDenied(request.ID)), true
			}
			old := active
			s.systemSurfaceMu.Lock()
			current, ok := s.systemSurfaceSessions[active.ID]
			if ok && current == old {
				delete(s.systemSurfaceSessions, active.ID)
				active.ID = id
				if active.CookieHash == "" {
					active.BootstrapTicket = bootstrap
				}
				active.ExpiresAt = time.Now().Add(systemSurfaceTTL)
				if coreSession.ExpiresAt.Before(active.ExpiresAt) {
					active.ExpiresAt = coreSession.ExpiresAt
				}
				s.systemSurfaceSessions[id] = active
			}
			s.systemSurfaceMu.Unlock()
			if !ok || current != old {
				return immediate(systemSurfaceDenied(request.ID)), true
			}
			return immediate(protocol.OK(request.ID, s.systemSurfaceDescriptor(active, true))), true
		}
		return immediate(systemSurfaceDenied(request.ID)), true
	}
	return dispatchResult{}, false
}

func (s *Server) systemSurfaceDescriptor(grant systemSurfaceSession, includeTicket bool) map[string]any {
	result := map[string]any{
		"surfaceSessionId": grant.ID, "surfaceId": grant.SurfaceID, "serviceId": grant.ServiceID, "appId": grant.AppID,
		"windowId": grant.WindowID, "instanceId": grant.InstanceID, "expiresAt": grant.ExpiresAt.UTC().Format(time.RFC3339Nano),
		"transportReady": false,
	}
	if origins, ok := configuredSystemUIOrigins(s.cfg); ok && grant.RouteID != "" {
		result["transportReady"] = true
		result["surfaceOrigin"] = origins.Surface
		result["bootstrapPath"] = systemSurfaceGatewayPrefix + "bootstrap"
		if includeTicket && grant.CookieHash == "" && grant.BootstrapTicket != "" {
			result["bootstrapTicket"] = grant.BootstrapTicket
		}
	}
	return result
}

// dropSystemSurfaceSession and the revocation helpers modify only the
// temporary capability registry; NAR and Core session stores remain canonical.
func (s *Server) dropSystemSurfaceSession(id string) {
	s.systemSurfaceMu.Lock()
	old, exists := s.systemSurfaceSessions[id]
	delete(s.systemSurfaceSessions, id)
	s.systemSurfaceMu.Unlock()
	if exists && s.store != nil {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := s.store.RevokeFileDelegationsForRoute(cleanupCtx, old.RouteID); err != nil {
			s.observeDependency("persistence", err)
		}
	}
}

func (s *Server) revokeSystemSurfaces(match func(systemSurfaceSession) bool) {
	s.systemSurfaceMu.Lock()
	routes := make([]string, 0)
	for id, item := range s.systemSurfaceSessions {
		if match(item) {
			delete(s.systemSurfaceSessions, id)
			routes = append(routes, item.RouteID)
		}
	}
	s.systemSurfaceMu.Unlock()
	if s.store != nil {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, route := range routes {
			if err := s.store.RevokeFileDelegationsForRoute(cleanupCtx, route); err != nil {
				s.observeDependency("persistence", err)
			}
		}
	}
}
func (s *Server) revokeSystemSurfacesForSession(sessionID string) {
	if sessionID == "" {
		return
	}
	s.revokeSystemSurfaces(func(item systemSurfaceSession) bool { return item.CoreSessionID == sessionID })
}
func (s *Server) revokeSystemSurfacesForConnection(connectionID string) {
	if connectionID == "" {
		return
	}
	s.revokeSystemSurfaces(func(item systemSurfaceSession) bool { return item.ConnectionID == connectionID })
}
func (s *Server) revokeSystemSurfacesForUser(userID string) {
	if userID == "" {
		return
	}
	s.revokeSystemSurfaces(func(item systemSurfaceSession) bool { return item.UserID == userID })
}
func (s *Server) revokeSystemSurfacesForInstance(instanceID string) {
	if instanceID == "" {
		return
	}
	s.revokeSystemSurfaces(func(item systemSurfaceSession) bool { return item.InstanceID == instanceID })
}
func (s *Server) revokeSystemSurfacesForService(serviceID string) {
	if serviceID == "" {
		return
	}
	s.revokeSystemSurfaces(func(item systemSurfaceSession) bool { return item.ServiceID == serviceID })
}
