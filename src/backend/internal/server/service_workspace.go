package server

import (
	"context"
	"errors"
	"time"

	"nelvi/internal/authz"
	"nelvi/internal/filetransfer"
	"nelvi/internal/narstore"
	"nelvi/internal/serviceruntime"
	"nelvi/internal/store"
)

func serviceWorkspaceFileAuthority(a serviceruntime.WorkspaceDelegation) *filetransfer.WorkspaceAuthority {
	return &filetransfer.WorkspaceAuthority{Kind: a.Kind, Host: a.Host, SessionID: a.SessionID, UserID: a.UserID, OrganizationID: a.OrganizationID}
}

func (s *Server) validateServiceWorkspace(ctx context.Context, a serviceruntime.WorkspaceDelegation, service narstore.ResolvedComponent) (store.PublicUser, error) {
	denied := errors.New("original Workspace service authority is no longer authorized")
	allowed, err := s.fileWorkspaceAllowed(ctx, serviceWorkspaceFileAuthority(a))
	if err != nil {
		return store.PublicUser{}, err
	}
	if !allowed {
		return store.PublicUser{}, denied
	}
	ctx = adminWorkspaceContext(ctx, a.Kind == "admin")
	snapshot, err := s.store.AuthorizationSnapshot(ctx, a.UserID, a.OrganizationID, "")
	if err != nil {
		return store.PublicUser{}, err
	}
	if !snapshot.Found || !snapshot.User.Enabled || !s.workspaceAppAllowed(ctx, a.AppID) || !s.appResourceAuthorizedForAuthority(snapshot, a.AppID) || (!service.Managed && !snapshot.VisibleBundles[service.BundleID]) {
		return store.PublicUser{}, denied
	}
	for _, permission := range a.Permissions {
		if !authz.DecideSnapshot(snapshot, permission).Allowed {
			return store.PublicUser{}, denied
		}
	}
	scope, err := s.workspaceAccessScope(ctx, snapshot.User, a.Host)
	if err != nil {
		return store.PublicUser{}, err
	}
	if scope != a.AccessScope {
		return store.PublicUser{}, denied
	}
	return snapshot.User, nil
}

func (s *Server) invokeWorkspaceService(ctx context.Context, instance serviceruntime.Instance, service narstore.ResolvedComponent, method string, params, callContext map[string]any, a serviceruntime.WorkspaceDelegation) (any, error) {
	if _, err := s.validateServiceWorkspace(ctx, a, service); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	token, release, err := s.services.BindInvocation(ctx, instance, a)
	if err != nil {
		return nil, err
	}
	defer release()
	return invokeContainerServiceWithToken(ctx, instance, service.Document.Service.Container.APIPort, method, params, callContext, token)
}
