package server

import (
	"context"
	"fmt"
	"strings"
	"time"

	"nelvi/internal/filetransfer"
	"nelvi/internal/protocol"
	"nelvi/internal/serviceruntime"
	"nelvi/internal/store"
)

// system.surfaces.files.grant is shell-only. It never accepts an arbitrary
// filesystem path, remote URL or self-declared service identity: the surface
// session already binds Core session, window, user, organization, source NAR
// hashes and live NService instance.
func (s *Server) dispatchSystemFileDelegations(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	request := rc.request
	if request.Method != "system.surfaces.files.grant" && request.Method != "system.surfaces.files.revoke" {
		return dispatchResult{}, false
	}
	if s.store == nil || rc.client == nil || user.Kind != store.PrincipalHuman || request.Context != nil && (request.Context.AppID != "" || request.Context.ComposeGrant != "") {
		return immediate(systemSurfaceDenied(request.ID)), true
	}
	var in struct {
		SurfaceSessionID string `json:"surfaceSessionId"`
		WindowID         string `json:"windowId"`
		FileID           string `json:"fileId"`
		Mode             string `json:"mode"`
		DelegationID     string `json:"delegationId"`
	}
	if err := decode(request.Params, &in); err != nil {
		return immediate(invalidParams(request.ID, err)), true
	}
	_, _, session, logged := rc.client.authSnapshot()
	if !logged || session.ID == "" || session.UserID != user.ID || session.OrganizationID != user.OrganizationID || !time.Now().Before(session.ExpiresAt) || len(in.SurfaceSessionID) != 64 || !protocol.ValidateID(in.WindowID) {
		return immediate(systemSurfaceDenied(request.ID)), true
	}
	s.systemSurfaceMu.Lock()
	surface, found := s.systemSurfaceSessions[in.SurfaceSessionID]
	s.systemSurfaceMu.Unlock()
	if !found || surface.WindowID != in.WindowID || surface.CoreSessionID != session.ID || surface.ConnectionID != rc.client.connectionID || surface.UserID != user.ID || surface.OrganizationID != user.OrganizationID || surface.WorkspaceHost != rc.client.workspaceHost || surface.AdminWorkspace != rc.client.adminWorkspace || !time.Now().Before(surface.ExpiresAt) {
		return immediate(systemSurfaceDenied(request.ID)), true
	}
	item, ok := s.distributionManifest.SystemUISurface(surface.ServiceID, surface.SurfaceID)
	allowed := false
	if ok && item.AppID == surface.AppID && item.AppSHA256 == surface.AppSHA256 && item.ServiceSHA256 == surface.ServiceSHA256 {
		var readErr error
		allowed, readErr = s.systemSurfaceAuthorized(rc.Context, user, item, surface.InstanceID)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
	}
	if !allowed {
		s.dropSystemSurfaceSession(surface.ID)
		return immediate(systemSurfaceDenied(request.ID)), true
	}
	if request.Method == "system.surfaces.files.revoke" {
		grant, _, valid, storageReadErr1 := s.store.FileDelegationByID(rc.Context, in.DelegationID)
		if storageReadErr1 != nil {
			return immediate(stateFailure(request.ID, storageReadErr1)), true
		}

		if !valid || grant.SurfaceRouteID != surface.RouteID || grant.UserID != user.ID {
			return immediate(systemSurfaceDenied(request.ID)), true
		}
		if err := s.store.RevokeFileDelegation(rc.Context, grant.ID); err != nil {
			return immediate(applicationError(request.ID, "FILE_DELEGATION_REVOKE_FAILED", err)), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"revoked": true})), true
	}
	mode := strings.TrimSpace(in.Mode)
	if mode != "read" && mode != "write" {
		return immediate(systemSurfaceDenied(request.ID)), true
	}
	file, found, storageReadErr2 := s.store.FileByID(rc.Context, strings.TrimSpace(in.FileID))
	if storageReadErr2 != nil {
		return immediate(stateFailure(request.ID, storageReadErr2)), true
	}

	var fileCondition1 bool
	var fileReadErr1 error
	fileCondition1 = !found || file.Kind != store.FileKindFile || file.OrganizationID != user.OrganizationID || (file.Scope != store.FileScopeUser && file.Scope != store.FileScopeShared)
	if !fileCondition1 {
		fileCondition1, fileReadErr1 = s.canReadFile(rc.Context, request, user, file)
		if fileReadErr1 != nil {
			return immediate(stateFailure(request.ID, fileReadErr1)), true
		}
		fileCondition1 = !fileCondition1
	}
	if !fileCondition1 {
		fileCondition1 = mode == "write"
		if fileCondition1 {
			fileCondition1, fileReadErr1 = s.canWriteFile(rc.Context, request, user, file)
			if fileReadErr1 != nil {
				return immediate(stateFailure(request.ID, fileReadErr1)), true
			}
			fileCondition1 = !fileCondition1
		}
	}
	if fileCondition1 {
		return immediate(systemSurfaceDenied(request.ID)), true
	}
	id, err := newScopedGrantID()
	if err != nil {
		return immediate(applicationError(request.ID, "FILE_DELEGATION_CREATE_FAILED", err)), true
	}
	expires := time.Now().UTC().Add(systemSurfaceTTL)
	if surface.ExpiresAt.Before(expires) {
		expires = surface.ExpiresAt
	}
	if session.ExpiresAt.Before(expires) {
		expires = session.ExpiresAt
	}
	grant := store.FileDelegation{ID: id, SurfaceRouteID: surface.RouteID, FileID: file.ID, OrganizationID: user.OrganizationID, UserID: user.ID, InstanceID: surface.InstanceID, Mode: mode, ExpiresAt: expires}
	if err := s.store.GrantFileDelegation(rc.Context, grant); err != nil {
		return immediate(applicationError(request.ID, "FILE_DELEGATION_CREATE_FAILED", err)), true
	}
	// If a concurrent window-close/revoke has invalidated this surface, do
	// not leave a usable grant behind in the shared File Service store.
	s.systemSurfaceMu.Lock()
	current, live := s.systemSurfaceSessions[surface.ID]
	s.systemSurfaceMu.Unlock()
	if !live || current != surface {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := s.store.RevokeFileDelegation(cleanupCtx, id); err != nil {
			s.observeDependency("persistence", err)
		}
		return immediate(systemSurfaceDenied(request.ID)), true
	}
	return immediate(protocol.OK(request.ID, map[string]any{"delegationId": id, "fileId": file.ID, "mode": mode, "expiresAt": expires.Format(time.RFC3339Nano), "version": file.Version})), true
}

func (s *Server) activeServiceFileDelegation(ctx context.Context, instance serviceruntime.Instance, params map[string]any, action string) (store.FileDelegation, store.FileRecord, *filetransfer.WorkspaceAuthority, error) {
	if s.store == nil {
		return store.FileDelegation{}, store.FileRecord{}, nil, store.ErrFileDelegation
	}
	grant, file, ok, storageReadErr1 := s.store.FileDelegationByID(ctx, serviceString(params, "delegationId"))
	if storageReadErr1 != nil {
		return store.FileDelegation{}, store.FileRecord{}, nil, storageReadErr1
	}

	if !ok || grant.OrganizationID != instance.OrganizationID || grant.InstanceID != instance.ID ||
		(action == "write" && grant.Mode != "write") || file.Kind != store.FileKindFile {
		return store.FileDelegation{}, store.FileRecord{}, nil, store.ErrFileDelegation
	}
	s.systemSurfaceMu.Lock()
	var surface systemSurfaceSession
	found := false
	for _, item := range s.systemSurfaceSessions {
		if item.RouteID == grant.SurfaceRouteID && item.UserID == grant.UserID && item.InstanceID == instance.ID && item.OrganizationID == instance.OrganizationID && time.Now().Before(item.ExpiresAt) {
			surface, found = item, true
			break
		}
	}
	s.systemSurfaceMu.Unlock()
	if delegated, ok := serviceruntime.DelegationFromContext(ctx); ok && (delegated.UserID != grant.UserID || delegated.SessionID != surface.CoreSessionID || delegated.Host != surface.WorkspaceHost || (delegated.Kind == "admin") != surface.AdminWorkspace) {
		return store.FileDelegation{}, store.FileRecord{}, nil, store.ErrFileDelegation
	}
	if !found || surface.ServiceID != instance.ServiceID {
		return store.FileDelegation{}, store.FileRecord{}, nil, store.ErrFileDelegation
	}
	principal, valid, readErr := s.store.ContextualUser(ctx, grant.UserID, grant.OrganizationID)
	if readErr != nil {
		return store.FileDelegation{}, store.FileRecord{}, nil, readErr
	}
	if !valid || !principal.Enabled {
		return store.FileDelegation{}, store.FileRecord{}, nil, store.ErrFileDelegation
	}
	surfaceCtx := adminWorkspaceContext(ctx, surface.AdminWorkspace)
	_, allowed, readErr := s.resolveSystemSurfaceEndpoint(surfaceCtx, surface)
	if readErr != nil {
		return store.FileDelegation{}, store.FileRecord{}, nil, readErr
	}
	var fileCondition2 bool
	var fileReadErr2 error
	fileCondition2 = !allowed
	if !fileCondition2 {
		fileCondition2, fileReadErr2 = s.canReadFile(surfaceCtx, protocol.Request{}, principal, file)
		if fileReadErr2 != nil {
			return store.FileDelegation{}, store.FileRecord{}, nil, fileReadErr2
		}
		fileCondition2 = !fileCondition2
	}
	if !fileCondition2 {
		fileCondition2 = action == "write"
		if fileCondition2 {
			fileCondition2, fileReadErr2 = s.canWriteFile(surfaceCtx, protocol.Request{}, principal, file)
			if fileReadErr2 != nil {
				return store.FileDelegation{}, store.FileRecord{}, nil, fileReadErr2
			}
			fileCondition2 = !fileCondition2
		}
	}
	if fileCondition2 {
		return store.FileDelegation{}, store.FileRecord{}, nil, store.ErrFileDelegation
	}
	// Retain store-side revocation as the final authority for transfer tickets.
	_, grantValid, storageReadErr2 := s.store.ValidFileDelegation(ctx, grant.ID, file.ID, file.OrganizationID, instance.ID, action)
	if storageReadErr2 != nil {
		return store.FileDelegation{}, store.FileRecord{}, nil, storageReadErr2
	}

	if !grantValid {
		return store.FileDelegation{}, store.FileRecord{}, nil, store.ErrFileDelegation
	}
	return grant, file, &filetransfer.WorkspaceAuthority{Kind: s.workspaceAccessKind(surfaceCtx), Host: surface.WorkspaceHost, SessionID: surface.CoreSessionID, UserID: surface.UserID, OrganizationID: surface.OrganizationID}, nil
}

func (s *Server) serviceDelegatedFileHostCall(ctx context.Context, instance serviceruntime.Instance, method string, params map[string]any) (any, error) {
	mode := "read"
	if method == "files.delegated.upload.create" {
		mode = "write"
	}
	grant, file, workspace, err := s.activeServiceFileDelegation(ctx, instance, params, mode)
	if err != nil {
		return nil, err
	}
	if delegated, ok := serviceruntime.DelegationFromContext(ctx); ok {
		workspace.DelegatedPermissions = append([]string(nil), delegated.Permissions...)
		workspace.DelegatedAccessScope = delegated.AccessScope
	}
	ctx = serviceFileContext(ctx, workspace)
	switch method {
	case "files.delegated.stat":
		return map[string]any{"id": file.ID, "name": file.Name, "mime": file.MIME, "size": file.Size, "sha256": file.SHA256, "version": file.Version, "mode": grant.Mode}, nil
	case "files.delegated.download.create":
		return s.createFileDownloadTicketWithDelegation(ctx, file, 0, grant.UserID, grant.ID)
	case "files.delegated.upload.create":
		// The client must acknowledge the exact revision it edited. The same
		// revision is checked at reservation AND inside the atomic blob commit.
		size, valid := serviceInt64(params["size"])
		if !valid || size < 0 || size > s.cfg.FilesMaxUploadBytes {
			return nil, errFileUploadSizeInvalid
		}
		expected, valid := serviceInt64(params["expectedVersion"])
		if !valid || expected < 1 || expected != int64(file.Version) {
			return nil, store.ErrFileVersionConflict
		}
		return s.createFileUploadTicket(ctx, fileUploadTicketInput{
			File: store.FileCreateInput{
				OrganizationID: file.OrganizationID, Kind: store.FileKindFile,
				Name: file.Name, Path: file.Path, ParentPath: file.ParentPath,
				Scope: file.Scope, OwnerID: file.OwnerID, OwnerUsername: file.OwnerUsername,
				Size: size,
			},
			ExpectedSHA256: serviceString(params, "sha256"),
			Overwrite:      true, ReplaceFileID: file.ID,
			DelegationID: grant.ID, ExpectedVersion: file.Version,
		})
	default:
		return nil, fmt.Errorf("unsupported delegated file method %q", method)
	}
}
