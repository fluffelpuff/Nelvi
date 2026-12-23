package server

import (
	"context"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"nelvi/internal/nar"
	"nelvi/internal/serviceruntime"
	"nelvi/internal/store"
)

// systemSurfaceEndpoint is resolved exclusively from a pinned system distribution
// and a live NService instance. The caller can never provide a host or port.
type systemSurfaceEndpoint struct {
	URL   *url.URL
	Route string
}

func privateSystemSurfaceURL(containerName, network string, port uint64) (*url.URL, bool) {
	if !strings.HasPrefix(containerName, "nelvi-service-") || !serviceContainerDNSName.MatchString(containerName) ||
		!strings.HasPrefix(network, "nelvi-svc-net-") || !serviceContainerDNSName.MatchString(network) || port < 1024 || port > 65535 {
		return nil, false
	}
	return &url.URL{Scheme: "http", Host: net.JoinHostPort(containerName, strconv.FormatUint(port, 10))}, true
}

func (s *Server) resolveSystemSurfaceEndpoint(ctx context.Context, grant systemSurfaceSession) (systemSurfaceEndpoint, bool, error) {
	if s.store == nil || s.services == nil || s.narStore == nil || grant.ID == "" || !time.Now().Before(grant.ExpiresAt) {
		return systemSurfaceEndpoint{}, false, nil
	}
	ctx = adminWorkspaceContext(ctx, grant.AdminWorkspace)
	if (grant.AdminWorkspace && (s.cfg.Edition != store.EditionEnterprise || s.cfg.WorkspaceAdminAddr == "")) || (s.isConsumerWorkspace(ctx) && !consumerMethodAllowed("system.surfaces.open")) {
		return systemSurfaceEndpoint{}, false, nil
	}
	coreSession, ok, err := s.store.SessionByID(ctx, grant.CoreSessionID)
	if err != nil {
		return systemSurfaceEndpoint{}, false, err
	}
	if !ok || coreSession.UserID != grant.UserID || coreSession.OrganizationID != grant.OrganizationID || !time.Now().Before(coreSession.ExpiresAt) {
		return systemSurfaceEndpoint{}, false, nil
	}
	user, ok, err := s.store.ContextualUser(ctx, grant.UserID, grant.OrganizationID)
	if err != nil {
		return systemSurfaceEndpoint{}, false, err
	}
	if !ok || (grant.AdminWorkspace && !adminWorkspaceUserAllowed(user)) {
		return systemSurfaceEndpoint{}, false, nil
	}
	allowed, err := s.workspaceHostAllows(adminWorkspaceContext(ctx, grant.AdminWorkspace), grant.WorkspaceHost, grant.OrganizationID)
	if err != nil || !allowed {
		return systemSurfaceEndpoint{}, false, err
	}
	item, ok := s.distributionManifest.SystemUISurface(grant.ServiceID, grant.SurfaceID)
	if !ok || item.AppID != grant.AppID || item.ServiceSHA256 != grant.ServiceSHA256 || item.AppSHA256 != grant.AppSHA256 {
		return systemSurfaceEndpoint{}, false, nil
	}
	allowed, err = s.systemSurfaceAuthorized(ctx, user, item, grant.InstanceID)
	if err != nil || !allowed {
		return systemSurfaceEndpoint{}, false, err
	}
	service, ok := s.verifySystemArtifact(item.ServiceID, item.ServiceArtifactPath, item.ServiceSHA256, nar.FormatService)
	if !ok || service.Document.Service == nil || service.Document.Service.Container == nil {
		return systemSurfaceEndpoint{}, false, nil
	}
	port := service.Document.Service.Container.APIPort
	for _, inst := range s.services.Status().Instances {
		if inst.ID != grant.InstanceID || inst.ServiceID != item.ServiceID || inst.BundleID != service.BundleID || inst.State != serviceruntime.StateRunning || inst.DesiredState != "running" || inst.ContainerID == "" {
			continue
		}
		u, ok := privateSystemSurfaceURL(inst.ContainerName, inst.ContainerNetwork, port)
		if !ok {
			return systemSurfaceEndpoint{}, false, nil
		}
		return systemSurfaceEndpoint{URL: u, Route: item.Route}, true, nil
	}
	return systemSurfaceEndpoint{}, false, nil
}

// Avoid directly returning any internal Docker host, API port, or token to the
// Workspace shell. The descriptor is not itself a service-routing permission.
