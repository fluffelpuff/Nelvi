package server

import (
	"context"
	"errors"
	"strings"
	"time"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
	"nelvi/internal/workspace"
)

type workspaceAttachment struct {
	Session workspace.Session    `json:"session"`
	Lease   workspace.LeaseGrant `json:"lease"`
	Resumed bool                 `json:"resumed,omitempty"`
}

type workspaceRestoreOption struct {
	ID                 string           `json:"id"`
	Status             workspace.Status `json:"status"`
	Revision           uint64           `json:"revision"`
	CheckpointRevision uint64           `json:"checkpointRevision"`
	CreatedAt          time.Time        `json:"createdAt"`
	UpdatedAt          time.Time        `json:"updatedAt"`
	LeaseExpiresAt     *time.Time       `json:"leaseExpiresAt,omitempty"`
	Recoverable        bool             `json:"recoverable"`
	Locked             bool             `json:"locked"`
}

func (s *Server) dispatchWorkspace(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	request := rc.request
	isWorkspaceMethod := strings.HasPrefix(request.Method, "workspace.")
	if isWorkspaceMethod && request.Context != nil && strings.TrimSpace(request.Context.AppID) != "" {
		return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "APP_WORKSPACE_CONTROL_DENIED", Message: "Apps dürfen die Core-WorkspaceSession nicht direkt verwalten.", Category: "permission", Retryable: false})), true
	}
	if !isWorkspaceMethod {
		return dispatchResult{}, false
	}
	var scope string
	switch request.Method {
	case "workspace.session.current", "workspace.session.restore-options", "workspace.session.close-and-create", "workspace.session.release":
		var scopeErr error
		scope, scopeErr = s.workspaceAccessScope(adminWorkspaceContext(rc.Context, rc.client.adminWorkspace), user, rc.client.workspaceHost)
		if scopeErr != nil {
			return immediate(workspaceFailure(request.ID, scopeErr)), true
		}
	}
	switch request.Method {
	case "workspace.session.current":
		grant, ok := rc.client.workspaceSnapshot()
		if !ok {
			return immediate(protocol.OK(request.ID, map[string]any{"attached": false})), true
		}
		if grant.UserID != user.ID || grant.OrganizationID != user.OrganizationID || grant.AccessScope != scope {
			return immediate(workspaceFailure(request.ID, workspace.ErrLeaseLost)), true
		}
		session, err := s.workspace.GetSession(rc.Context, grant.SessionID)
		if err != nil {
			if errors.Is(err, workspace.ErrNotFound) || errors.Is(err, workspace.ErrLeaseLost) {
				rc.client.clearWorkspace()
			}
			return immediate(workspaceFailure(request.ID, err)), true
		}
		if !workspaceGrantOwnsSession(grant, session, time.Now().UTC()) {
			rc.client.clearWorkspace()
			return immediate(workspaceFailure(request.ID, workspace.ErrLeaseLost)), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"attached": true, "session": session, "lease": grant})), true

	case "workspace.session.restore-options":
		sessions, err := s.workspace.ListRecoverable(rc.Context, user.ID, user.OrganizationID)
		if err != nil {
			return immediate(workspaceFailure(request.ID, err)), true
		}
		now := time.Now().UTC()
		options := make([]workspaceRestoreOption, 0, len(sessions))
		for _, session := range sessions {
			if session.AccessScope != scope {
				continue
			}
			active := session.HasActiveLeaseAt(now)
			if s.cfg.WorkspaceRecoveryRetention > 0 && !active && !session.UpdatedAt.After(now.Add(-s.cfg.WorkspaceRecoveryRetention)) {
				continue // avoid showing expired recovery points before the next cleanup
			}
			option := workspaceRestoreOption{
				ID: session.ID, Status: session.EffectiveStatusAt(now), Revision: session.Revision,
				CheckpointRevision: session.CheckpointRevision, CreatedAt: session.CreatedAt, UpdatedAt: session.UpdatedAt,
				Recoverable: !active && session.Status != workspace.StatusEnded, Locked: active,
			}
			if active && session.Lease != nil {
				expiry := session.Lease.ExpiresAt
				option.LeaseExpiresAt = &expiry
			}
			options = append(options, option)
		}
		return immediate(protocol.OK(request.ID, map[string]any{"sessions": options})), true

	case "workspace.session.takeover":
		var input struct {
			SessionID string `json:"sessionId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		attachment, err := s.takeoverClientWorkspace(rc.Context, rc.client, user, strings.TrimSpace(input.SessionID))
		if err != nil {
			return immediate(workspaceFailure(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, attachment)), true

	case "workspace.session.close-and-create":
		// Explicit confirmation: terminate old sessions for this user and this
		// organization and admission scope before creating the replacement workspace.
		if strings.TrimSpace(rc.client.clientInfo.ClientInstanceID) == "" {
			return immediate(workspaceFailure(request.ID, errWorkspaceClientInstanceRequired)), true
		}
		_, err := s.workspace.EndOwnedSessions(rc.Context, workspace.EndOwnedInput{AccessScope: scope, UserID: user.ID, OrganizationID: user.OrganizationID, Now: time.Now().UTC()})
		if err != nil {
			return immediate(workspaceFailure(request.ID, err)), true
		}
		rc.client.clearWorkspace()
		attachment, err := s.createClientWorkspace(rc.Context, rc.client, user)
		if err != nil {
			return immediate(workspaceFailure(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, attachment)), true

	case "workspace.session.create":
		attachment, err := s.createClientWorkspace(rc.Context, rc.client, user)
		if err != nil {
			return immediate(workspaceFailure(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, attachment)), true

	case "workspace.session.attach":
		var input struct {
			SessionID       string `json:"sessionId"`
			LeaseGeneration uint64 `json:"leaseGeneration,omitempty"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		attachment, err := s.attachClientWorkspace(rc.Context, rc.client, user, strings.TrimSpace(input.SessionID), input.LeaseGeneration)
		if err != nil {
			return immediate(workspaceFailure(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, attachment)), true

	case "workspace.recovery.snapshot":
		snapshot, err := s.clientWorkspaceRecoverySnapshot(rc.Context, rc.client, user)
		if err != nil {
			return immediate(workspaceFailure(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, snapshot)), true

	case "workspace.recovery.apply":
		var input struct {
			ExpectedRevision uint64                       `json:"expectedRevision"`
			MutationID       string                       `json:"mutationId"`
			Providers        []workspace.ProviderMutation `json:"providers"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		batchBytes := workspaceRecoveryPayloadBytes(input.Providers)
		result, err := s.applyClientWorkspaceRecovery(rc.Context, rc.client, user, input.ExpectedRevision, input.MutationID, input.Providers)
		outcome := "committed"
		if err != nil {
			outcome = "error"
		} else if result.Replayed {
			outcome = "replayed"
		}
		s.metrics.AddCounter("nelvi_workspace_recovery_batches_total", "Workspace recovery batches", map[string]string{"outcome": outcome}, 1)
		s.metrics.Observe("nelvi_workspace_recovery_batch_providers", "Workspace recovery providers per batch", nil, float64(len(input.Providers)))
		s.metrics.Observe("nelvi_workspace_recovery_batch_bytes", "Workspace recovery JSON payload bytes per batch", nil, float64(batchBytes))
		if err != nil {
			if errors.Is(err, workspace.ErrRevisionConflict) {
				failure := workspaceProtocolError(err)
				if grant, ok := rc.client.workspaceSnapshot(); ok {
					if session, getErr := s.workspace.GetSession(rc.Context, grant.SessionID); getErr == nil {
						failure.Details = map[string]any{"currentRevision": session.Revision}
					}
				}
				return immediate(protocol.FailWith(request.ID, failure)), true
			}
			return immediate(workspaceFailure(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, result)), true

	case "workspace.recovery.checkpoint":
		var input struct {
			ExpectedRevision uint64 `json:"expectedRevision"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		checkpoint, err := s.checkpointClientWorkspaceRecovery(rc.Context, rc.client, user, input.ExpectedRevision)
		if err != nil {
			if errors.Is(err, workspace.ErrRevisionConflict) {
				failure := workspaceProtocolError(err)
				if grant, ok := rc.client.workspaceSnapshot(); ok {
					if session, getErr := s.workspace.GetSession(rc.Context, grant.SessionID); getErr == nil {
						failure.Details = map[string]any{"currentRevision": session.Revision, "checkpointRevision": session.CheckpointRevision}
					}
				}
				return immediate(protocol.FailWith(request.ID, failure)), true
			}
			return immediate(workspaceFailure(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, checkpoint)), true

	case "workspace.session.release":
		grant, ok := rc.client.workspaceSnapshot()
		if !ok {
			return immediate(protocol.OK(request.ID, map[string]any{"released": false})), true
		}
		if grant.UserID != user.ID || grant.OrganizationID != user.OrganizationID || grant.AccessScope != scope {
			return immediate(workspaceFailure(request.ID, workspace.ErrLeaseLost)), true
		}
		err := s.workspaceLeases.Release(rc.Context, grant)
		if err != nil && !errors.Is(err, workspace.ErrLeaseLost) && !errors.Is(err, workspace.ErrEnded) {
			return immediate(workspaceFailure(request.ID, err)), true
		}
		rc.client.clearWorkspace()
		return immediate(protocol.OK(request.ID, map[string]any{"released": true, "sessionId": grant.SessionID})), true
	}
	return dispatchResult{}, false
}

func (s *Server) clientWorkspaceRecoverySnapshot(ctx context.Context, c *client, user store.PublicUser) (workspace.Snapshot, error) {
	scope, err := s.workspaceAccessScope(adminWorkspaceContext(ctx, c.adminWorkspace), user, c.workspaceHost)
	if err != nil {
		return workspace.Snapshot{}, err
	}
	grant, ok := c.workspaceSnapshot()
	if !ok || grant.AccessScope != scope || grant.UserID != user.ID || grant.OrganizationID != user.OrganizationID {
		return workspace.Snapshot{}, workspace.ErrLeaseLost
	}
	snapshot, err := s.workspace.Get(ctx, grant.SessionID)
	if err != nil {
		return workspace.Snapshot{}, err
	}
	if snapshot.Session.UserID != user.ID || snapshot.Session.OrganizationID != user.OrganizationID {
		return workspace.Snapshot{}, workspace.ErrNotFound
	}
	now := time.Now().UTC()
	if !workspaceGrantOwnsSession(grant, snapshot.Session, now) {
		c.clearWorkspace()
		return workspace.Snapshot{}, workspace.ErrLeaseLost
	}
	return snapshot, nil
}

func (s *Server) applyClientWorkspaceRecovery(ctx context.Context, c *client, user store.PublicUser, expectedRevision uint64, mutationID string, providers []workspace.ProviderMutation) (workspace.ApplyResult, error) {
	scope, err := s.workspaceAccessScope(adminWorkspaceContext(ctx, c.adminWorkspace), user, c.workspaceHost)
	if err != nil {
		return workspace.ApplyResult{}, err
	}
	grant, ok := c.workspaceSnapshot()
	if !ok || grant.AccessScope != scope || grant.UserID != user.ID || grant.OrganizationID != user.OrganizationID {
		return workspace.ApplyResult{}, workspace.ErrLeaseLost
	}
	// The ownership identity and tenant boundary are captured in the server-side
	// lease grant. Avoid a second GetSession() before every Recovery write; the
	// Store still validates the concrete lease/connection atomically during apply.
	result, err := s.workspace.ApplyRecovery(ctx, workspace.ApplyInput{
		SessionID:        grant.SessionID,
		ClientInstanceID: grant.ClientInstanceID,
		ConnectionID:     grant.ConnectionID,
		LeaseGeneration:  grant.Generation,
		ExpectedRevision: expectedRevision,
		MutationID:       strings.TrimSpace(mutationID),
		Providers:        providers,
	})
	if errors.Is(err, workspace.ErrLeaseLost) || errors.Is(err, workspace.ErrEnded) {
		c.clearWorkspace()
	}
	return result, err
}

func (s *Server) checkpointClientWorkspaceRecovery(ctx context.Context, c *client, user store.PublicUser, expectedRevision uint64) (workspace.Checkpoint, error) {
	scope, err := s.workspaceAccessScope(adminWorkspaceContext(ctx, c.adminWorkspace), user, c.workspaceHost)
	if err != nil {
		return workspace.Checkpoint{}, err
	}
	grant, ok := c.workspaceSnapshot()
	if !ok || grant.AccessScope != scope || grant.UserID != user.ID || grant.OrganizationID != user.OrganizationID {
		return workspace.Checkpoint{}, workspace.ErrLeaseLost
	}
	checkpoint, err := s.workspace.Checkpoint(ctx, workspace.CheckpointInput{
		SessionID:        grant.SessionID,
		ClientInstanceID: grant.ClientInstanceID,
		ConnectionID:     grant.ConnectionID,
		LeaseGeneration:  grant.Generation,
		ExpectedRevision: expectedRevision,
		Now:              time.Now().UTC(),
	})
	if errors.Is(err, workspace.ErrLeaseLost) || errors.Is(err, workspace.ErrEnded) {
		c.clearWorkspace()
	}
	return checkpoint, err
}

func (s *Server) createClientWorkspace(ctx context.Context, c *client, user store.PublicUser) (workspaceAttachment, error) {
	if strings.TrimSpace(c.clientInfo.ClientInstanceID) == "" {
		return workspaceAttachment{}, errWorkspaceClientInstanceRequired
	}
	scope, err := s.workspaceAccessScope(adminWorkspaceContext(ctx, c.adminWorkspace), user, c.workspaceHost)
	if err != nil {
		return workspaceAttachment{}, err
	}
	session, err := s.workspace.Create(ctx, workspace.CreateInput{UserID: user.ID, OrganizationID: user.OrganizationID, AccessScope: scope})
	if err != nil {
		return workspaceAttachment{}, err
	}
	return s.attachClientWorkspace(ctx, c, user, session.ID, 0)
}

func (s *Server) takeoverClientWorkspace(ctx context.Context, c *client, user store.PublicUser, sessionID string) (workspaceAttachment, error) {
	if sessionID == "" {
		return workspaceAttachment{}, workspace.ErrNotFound
	}
	clientInstanceID := strings.TrimSpace(c.clientInfo.ClientInstanceID)
	if clientInstanceID == "" {
		return workspaceAttachment{}, errWorkspaceClientInstanceRequired
	}
	scope, err := s.workspaceAccessScope(adminWorkspaceContext(ctx, c.adminWorkspace), user, c.workspaceHost)
	if err != nil {
		return workspaceAttachment{}, err
	}
	grant, err := s.workspaceLeases.Takeover(ctx, workspace.LeaseClaim{AccessScope: scope, SessionID: sessionID, UserID: user.ID, OrganizationID: user.OrganizationID, ClientInstanceID: clientInstanceID, ConnectionID: c.connectionID})
	if err != nil {
		return workspaceAttachment{}, err
	}
	old, hadOld := c.workspaceSnapshot()
	c.setWorkspace(grant)
	if hadOld && old.SessionID != grant.SessionID {
		_ = s.workspaceLeases.Release(ctx, old)
	}
	session, err := s.workspace.GetSession(ctx, grant.SessionID)
	if err != nil {
		c.clearWorkspace()
		return workspaceAttachment{}, err
	}
	return workspaceAttachment{Session: session, Lease: grant, Resumed: true}, nil
}

func (s *Server) attachClientWorkspace(ctx context.Context, c *client, user store.PublicUser, sessionID string, generation uint64) (workspaceAttachment, error) {
	if strings.TrimSpace(sessionID) == "" {
		return workspaceAttachment{}, workspace.ErrNotFound
	}
	clientInstanceID := strings.TrimSpace(c.clientInfo.ClientInstanceID)
	if clientInstanceID == "" {
		return workspaceAttachment{}, errWorkspaceClientInstanceRequired
	}
	scope, err := s.workspaceAccessScope(adminWorkspaceContext(ctx, c.adminWorkspace), user, c.workspaceHost)
	if err != nil {
		return workspaceAttachment{}, err
	}
	grant, err := s.workspaceLeases.Claim(ctx, workspace.LeaseClaim{
		AccessScope:      scope,
		SessionID:        sessionID,
		UserID:           user.ID,
		OrganizationID:   user.OrganizationID,
		ClientInstanceID: clientInstanceID,
		ConnectionID:     c.connectionID,
		Generation:       generation,
	})
	if err != nil {
		return workspaceAttachment{}, err
	}
	old, hadOld := c.workspaceSnapshot()
	c.setWorkspace(grant)
	if hadOld && old.SessionID != grant.SessionID {
		// The new workspace is already fenced to this connection. Releasing the
		// previous workspace afterwards avoids destroying a valid workspace when
		// acquisition of the new one fails.
		_ = s.workspaceLeases.Release(ctx, old)
	}
	updated, err := s.workspace.GetSession(ctx, grant.SessionID)
	if err != nil {
		c.clearWorkspace()
		return workspaceAttachment{}, err
	}
	return workspaceAttachment{Session: updated, Lease: grant, Resumed: generation > 0}, nil
}

func (s *Server) workspaceHandshakeContext(ctx context.Context, c *client, user store.PublicUser, resume *protocol.WorkspaceResume) protocol.WorkspaceContext {
	if resume == nil {
		return protocol.WorkspaceContext{}
	}
	out := protocol.WorkspaceContext{ResumeAttempted: true}
	attachment, err := s.attachClientWorkspace(ctx, c, user, strings.TrimSpace(resume.SessionID), resume.LeaseGeneration)
	if err != nil {
		failure := workspaceProtocolError(err)
		out.Error = &failure
		return out
	}
	out.Attached = true
	out.Resumed = attachment.Resumed
	out.SessionID = attachment.Lease.SessionID
	out.LeaseGeneration = attachment.Lease.Generation
	out.ExpiresAt = attachment.Lease.ExpiresAt
	out.RenewAt = attachment.Lease.RenewAt
	return out
}

func (s *Server) renewClientWorkspace(c *client) error {
	grant, ok := c.workspaceSnapshot()
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if s.store != nil {
		authCtx := adminWorkspaceContext(ctx, c.adminWorkspace)
		user, authenticated, err := s.currentAuthenticatedUser(authCtx, c)
		if err != nil {
			return err
		}
		if !authenticated || user.ID != grant.UserID || user.OrganizationID != grant.OrganizationID {
			c.clearWorkspace()
			return workspace.ErrLeaseLost
		}
		scope, err := s.workspaceAccessScope(authCtx, user, c.workspaceHost)
		if err == nil && scope == "" {
			allowed, hostErr := s.workspaceHostAllows(authCtx, c.workspaceHost, user.OrganizationID)
			if hostErr != nil {
				err = hostErr
			} else if !allowed {
				err = workspace.ErrNotFound
			}
		}
		if err != nil || scope != grant.AccessScope {
			c.clearWorkspace()
			if err != nil {
				return err
			}
			return workspace.ErrLeaseLost
		}
	}
	renewed, err := s.workspaceLeases.RenewOnHeartbeat(ctx, grant, c.connectionID)
	if err != nil {
		c.clearWorkspace()
		return err
	}
	c.setWorkspace(renewed)
	s.metrics.AddCounter("nelvi_workspace_lease_renewals_total", "Persisted WorkspaceSession lease renewals", nil, 1)
	return nil
}

func workspaceRecoveryPayloadBytes(providers []workspace.ProviderMutation) int {
	total := 0
	for _, provider := range providers {
		total += len(provider.Payload)
	}
	return total
}

func (s *Server) releaseClientWorkspace(ctx context.Context, c *client) {
	grant, ok := c.workspaceSnapshot()
	if !ok {
		return
	}
	if err := s.workspaceLeases.Release(ctx, grant); err != nil && !errors.Is(err, workspace.ErrLeaseLost) && !errors.Is(err, workspace.ErrEnded) {
		s.logger.Error("workspace.lease_release_failed", map[string]any{"sessionId": grant.SessionID, "connectionId": c.connectionID, "error": err.Error()})
	}
	c.clearWorkspace()
}

func workspaceGrantOwnsSession(grant workspace.LeaseGrant, session workspace.Session, now time.Time) bool {
	lease := session.Lease
	return session.AccessScope == grant.AccessScope && session.UserID == grant.UserID && session.OrganizationID == grant.OrganizationID && lease != nil && lease.ValidAt(now.UTC()) &&
		lease.ClientInstanceID == grant.ClientInstanceID &&
		lease.ConnectionID == grant.ConnectionID &&
		lease.Generation == grant.Generation
}

func workspaceFailure(id string, err error) protocol.Response {
	return protocol.FailWith(id, workspaceProtocolError(err))
}

func workspaceProtocolError(err error) protocol.Error {
	if failure, ok := persistenceFailure(err); ok {
		return failure
	}
	switch {
	case errors.Is(err, errWorkspaceClientInstanceRequired):
		return protocol.Error{Code: "WORKSPACE_CLIENT_INSTANCE_REQUIRED", Message: "Dieser Client kann keine Workspace-Sitzung besitzen.", Category: "validation", Retryable: false}
	case errors.Is(err, workspace.ErrLeaseHeld):
		return protocol.Error{Code: "WORKSPACE_LEASE_HELD", Message: "Diese Workspace-Sitzung wird bereits von einem aktiven Client verwendet.", Category: "conflict", Retryable: false}
	case errors.Is(err, workspace.ErrLeaseLost):
		return protocol.Error{Code: "WORKSPACE_LEASE_LOST", Message: "Die Workspace-Sitzung gehört nicht mehr zu diesem Client.", Category: "conflict", Retryable: false}
	case errors.Is(err, workspace.ErrEnded):
		return protocol.Error{Code: "WORKSPACE_ENDED", Message: "Diese Workspace-Sitzung wurde beendet.", Category: "conflict", Retryable: false}
	case errors.Is(err, workspace.ErrNotFound):
		return protocol.Error{Code: "WORKSPACE_NOT_FOUND", Message: "Workspace-Sitzung nicht gefunden.", Category: "not_found", Retryable: false}
	case errors.Is(err, workspace.ErrInvalidMutation):
		return protocol.Error{Code: "WORKSPACE_RECOVERY_INVALID", Message: "Recovery-State-Änderung ist ungültig.", Category: "validation", Retryable: false}
	case errors.Is(err, workspace.ErrMutationConflict):
		return protocol.Error{Code: "WORKSPACE_MUTATION_CONFLICT", Message: "Diese Recovery-Mutation-ID wurde bereits für andere Daten verwendet.", Category: "conflict", Retryable: false}
	case errors.Is(err, workspace.ErrRevisionConflict):
		return protocol.Error{Code: "WORKSPACE_REVISION_CONFLICT", Message: "Der Workspace-State hat bereits eine neuere Revision.", Category: "conflict", Retryable: true}
	case errors.Is(err, workspace.ErrRevisionExhausted):
		return protocol.Error{Code: "WORKSPACE_REVISION_EXHAUSTED", Message: "Workspace-Revision kann nicht weiter erhöht werden.", Category: "conflict", Retryable: false}
	case errors.Is(err, workspace.ErrLeaseGenerationExhausted):
		return protocol.Error{Code: "WORKSPACE_LEASE_EXHAUSTED", Message: "Workspace-Lease kann nicht weiter erhöht werden.", Category: "conflict", Retryable: false}
	default:
		return protocol.Error{Code: "WORKSPACE_UNAVAILABLE", Message: "Workspace-Sitzung ist vorübergehend nicht verfügbar.", Category: "internal", Retryable: true}
	}
}

var errWorkspaceClientInstanceRequired = errors.New("workspace clientInstanceId required")

func (c *client) setWorkspace(grant workspace.LeaseGrant) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.workspaceGrant = grant
}

func (c *client) clearWorkspace() {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.workspaceGrant = workspace.LeaseGrant{}
}

func (c *client) workspaceSnapshot() (workspace.LeaseGrant, bool) {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	grant := c.workspaceGrant
	return grant, grant.SessionID != "" && grant.Generation > 0
}

// cleanupWorkspaceLifecycle runs only on Core maintenance, not on the File
// Service. Persistent stores enforce the rules atomically across Core nodes.
func (s *Server) cleanupWorkspaceLifecycle() {
	if s.workspace == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	result, err := s.workspace.Cleanup(ctx, time.Now().UTC(), s.cfg.WorkspaceRecoveryRetention)
	if err != nil {
		s.logger.Error("workspace.lifecycle_cleanup_failed", map[string]any{"error": err.Error()})
		return
	}
	s.metrics.AddCounter("nelvi_workspace_lifecycle_total", "Workspace lifecycle transitions", map[string]string{"operation": "suspended"}, float64(result.Suspended))
	s.metrics.AddCounter("nelvi_workspace_lifecycle_total", "Workspace lifecycle transitions", map[string]string{"operation": "removed"}, float64(result.Removed))
}
