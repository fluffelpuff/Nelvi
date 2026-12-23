package server

import (
	"nelvi/internal/authz"

	"context"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
	"nelvi/internal/workspace"
	"strings"
	"time"
)

// The trusted Workspace shell reports its instance registry. Identity comes
// only from the live Core lease, never from supplied user/org/workspace IDs.
func (s *Server) dispatchWorkspaceExecution(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	r := rc.request
	if r.Method != "workspace.execution.report" && r.Method != "system.execution.status" {
		return dispatchResult{}, false
	}
	if user.Kind == store.PrincipalComposeVisitor || (r.Context != nil && (strings.TrimSpace(r.Context.AppID) != "" || strings.TrimSpace(r.Context.ComposeGrant) != "")) {
		return immediate(permissionDenied(r.ID, "workspace.execution")), true
	}
	if r.Method == "system.execution.status" {
		permissionAuthority1, permissionAuthorityErr1 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr1 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr1)), true
		}
		if !permissionAuthority1.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority1.User
		if !platformRootAdmin(user) || !authz.DecideSnapshot(permissionAuthority1, "nelvi.platform.manage").Allowed {
			return immediate(permissionDenied(r.ID, "nelvi.platform.manage")), true
		}
		sessions, err := s.workspace.ListExecutionSessions(rc.Context)
		if err != nil {
			return immediate(workspaceFailure(r.ID, err)), true
		}
		now := time.Now().UTC()
		type row struct {
			WorkspaceID    string                   `json:"workspaceId"`
			UserID         string                   `json:"userId"`
			OrganizationID string                   `json:"organizationId"`
			Reachable      bool                     `json:"reachable"`
			Apps           []workspace.ExecutionApp `json:"apps"`
		}
		rows := []row{}
		apps, dirty, saving, failed, unknown := 0, 0, 0, 0, 0
		for _, session := range sessions {
			ex := session.Execution
			reachable := session.HasActiveLeaseAt(now) && ex != nil && ex.Generation == session.Lease.Generation && ex.ConnectionID == session.Lease.ConnectionID
			if !reachable {
				unknown++
			}
			item := row{WorkspaceID: session.ID, UserID: session.UserID, OrganizationID: session.OrganizationID, Reachable: reachable, Apps: []workspace.ExecutionApp{}}
			if ex != nil {
				item.Apps = ex.Apps
				for _, app := range ex.Apps {
					apps++
					hasDirty := false
					for _, c := range app.Contexts {
						if c.State != "clean" {
							hasDirty = true
						}
						if c.State == "saving" {
							saving++
						}
						if c.State == "save-failed" {
							failed++
						}
					}
					if hasDirty {
						dirty++
					}
				}
			}
			rows = append(rows, item)
		}
		// Native provider state is independently authoritative. Do not equate an
		// absent frontend snapshot with a terminated native process.
		native := []map[string]any{}
		if s.runtime != nil {
			items, err := s.runtime.ListSessions(rc.Context, "", "")
			if err != nil {
				return immediate(applicationError(r.ID, "EXECUTION_RUNTIME_UNAVAILABLE", err)), true
			}
			for _, item := range items {
				if item.Native != nil && item.State != "terminated" {
					// Join the canonical native state to its reported workspace/app
					// identity; never invent a workspace for an ambiguous orphan.
					workspaceID := ""
					matches := 0
					for _, row := range rows {
						if row.UserID != item.UserID || row.OrganizationID != item.OrganizationID {
							continue
						}
						if item.Native.HasWorkspaceAdmission() {
							if row.WorkspaceID == item.Native.WorkspaceSessionID {
								workspaceID = row.WorkspaceID
								matches++
							}
							continue
						}
						for _, app := range row.Apps {
							if app.ID == item.Native.AppInstanceID && app.AppID == item.AppID {
								workspaceID = row.WorkspaceID
								matches++
							}
						}
					}
					if matches != 1 {
						workspaceID = ""
					}
					native = append(native, map[string]any{"sessionId": item.ID, "appId": item.AppID, "instanceId": item.Native.AppInstanceID, "workspaceId": workspaceID, "userId": item.UserID, "organizationId": item.OrganizationID, "providerId": item.ProviderID, "state": item.State})

				}
			}
		}
		return immediate(protocol.OK(r.ID, map[string]any{"workspaces": rows, "reportedApps": apps, "dirtyApps": dirty, "savingContexts": saving, "failedContexts": failed, "unknownWorkspaces": unknown, "nativeSessions": native})), true
	}
	if rc.client == nil {
		return immediate(workspaceFailure(r.ID, workspace.ErrLeaseLost)), true
	}
	scope, err := s.workspaceAccessScope(rc.Context, user, rc.client.workspaceHost)
	if err != nil {
		return immediate(workspaceFailure(r.ID, err)), true
	}
	grant, ok := rc.client.workspaceSnapshot()
	if !ok || grant.UserID != user.ID || grant.OrganizationID != user.OrganizationID || grant.AccessScope != scope {
		return immediate(workspaceFailure(r.ID, workspace.ErrLeaseLost)), true
	}
	var input struct {
		Sequence uint64                   `json:"sequence"`
		Apps     []workspace.ExecutionApp `json:"apps"`
	}
	if err := decode(r.Params, &input); err != nil {
		return immediate(invalidParams(r.ID, err)), true
	}
	in := workspace.ExecutionInput{SessionID: grant.SessionID, ClientInstanceID: grant.ClientInstanceID, ConnectionID: grant.ConnectionID, Generation: grant.Generation, Sequence: input.Sequence, Apps: input.Apps}
	if err := workspace.ValidateExecution(in); err != nil {
		return immediate(invalidParams(r.ID, err)), true
	}
	for i := range in.Apps {
		app := &in.Apps[i]
		if !s.workspaceAppAllowed(rc.Context, app.AppID) {
			return immediate(consumerWorkspaceDenied(r.ID)), true
		}
		allowed, readErr := s.appResourceAuthorizedForUser(rc.Context, user, app.AppID)
		if readErr != nil {
			return immediate(stateFailure(r.ID, readErr)), true
		}
		if !allowed {
			return immediate(permissionDenied(r.ID, "workspace.execution.app")), true
		}
		app.Version = ""
		if s.narStore != nil {
			resolved, err := s.narStore.AppComponent(app.AppID, true)
			if err == nil && resolved.Document != nil && resolved.Document.App != nil {
				app.Version = resolved.Document.Version
			}
		}
	}
	current, err := s.workspace.GetSession(rc.Context, grant.SessionID)
	if err != nil {
		return immediate(workspaceFailure(r.ID, err)), true
	}
	if !workspaceGrantOwnsSession(grant, current, time.Now().UTC()) {
		return immediate(workspaceFailure(r.ID, workspace.ErrLeaseLost)), true
	}
	if _, err := workspace.AdvanceExecution(current, in, time.Now().UTC()); err != nil {
		return immediate(workspaceFailure(r.ID, err)), true
	}
	if err := s.workspace.UpdateExecution(rc.Context, in); err != nil {

		return immediate(workspaceFailure(r.ID, err)), true
	}
	return immediate(protocol.OK(r.ID, map[string]any{"sequence": in.Sequence})), true
}

func (s *Server) executionCounters() map[string]any {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sessions, err := s.workspace.ListExecutionSessions(ctx)
	if err != nil {
		return map[string]any{"available": false}
	}
	apps, dirty, saving, unknown := 0, 0, 0, 0
	now := time.Now().UTC()
	for _, session := range sessions {
		ex := session.Execution
		if !session.HasActiveLeaseAt(now) || ex == nil || ex.Generation != session.Lease.Generation || ex.ConnectionID != session.Lease.ConnectionID {
			unknown++
		}
		if ex == nil {
			continue
		}
		for _, app := range ex.Apps {
			apps++
			hasDirty := false
			for _, c := range app.Contexts {
				if c.State != "clean" {
					hasDirty = true
				}
				if c.State == "saving" {
					saving++
				}
			}
			if hasDirty {
				dirty++
			}
		}
	}
	return map[string]any{"available": true, "reportedApps": apps, "dirtyApps": dirty, "savingContexts": saving, "unknownWorkspaces": unknown}
}
