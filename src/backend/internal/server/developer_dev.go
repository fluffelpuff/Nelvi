//go:build nelvi_dev

package server

import (
	"context"
	"nelvi/internal/authz"
	"nelvi/internal/buildinfo"
	"nelvi/internal/observability"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
	"strings"
	"time"
)

func developerMethods() []coreMethodDefinition {
	return []coreMethodDefinition{
		{Name: "developer.access", ReadOnly: true, Permissions: []string{"nelvi.system.read"}},
		{Name: "developer.logs.stream", ReadOnly: true, Permissions: []string{"nelvi.system.read"}},
	}
}

// The console is a trusted Workspace tool, not an app capability. All other
// operations use the existing authorized Core methods; no new debug transport.
func (s *Server) dispatchDeveloper(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	r := rc.request
	if r.Method != "developer.access" && r.Method != "developer.logs.stream" {
		return dispatchResult{}, false
	}
	if s.isConsumerWorkspace(rc.Context) || (r.Context != nil && (r.Context.AppID != "" || r.Context.AppInstanceID != "")) {
		return immediate(permissionDenied(r.ID, "nelvi.system.read")), true
	}
	authority, err := s.actorAuthority(rc.Context, user)
	if err != nil {
		return immediate(stateFailure(r.ID, err)), true
	}
	if !authority.Found || !technicalAdmin(authority.User) || !authz.DecideSnapshot(authority, "nelvi.system.read").Allowed {
		return immediate(permissionDenied(r.ID, "nelvi.system.read")), true
	}
	if r.Method == "developer.logs.stream" {
		return s.prepareDeveloperLogStream(rc, user), true
	}
	return immediate(protocol.OK(r.ID, map[string]any{
		"allowed": true, "canRunTests": testCenterAccess(authority.User),
		"buildMode": buildinfo.BuildMode,
	})), true
}

// Reuse the normal WebSocket stream registry, cancellation and disconnect
// handling. Each batch is independently authorized against the current session.
func (s *Server) prepareDeveloperLogStream(rc *requestContext, user store.PublicUser) dispatchResult {
	c := rc.client
	grant, attached := c.workspaceSnapshot()
	_, token, originalSession, authenticated := c.authSnapshot()
	if !attached || !authenticated || grant.UserID != user.ID || grant.OrganizationID != user.OrganizationID || s.logger == nil || s.workspace == nil {
		return immediate(permissionDenied(rc.request.ID, "nelvi.system.read"))
	}
	streamID := randomID("developer-log", 12)
	ctx, cancel := context.WithCancel(context.Background())
	c.streamsMu.Lock()
	for id := range c.streams {
		if strings.HasPrefix(id, "developer-log-") {
			c.streamsMu.Unlock()
			cancel()
			return immediate(protocol.FailWith(rc.request.ID, protocol.Error{Code: "DEVELOPER_LOG_STREAM_ACTIVE", Message: "A developer log stream is already open", Category: "conflict"}))
		}
	}
	c.streams[streamID] = cancel
	c.streamsMu.Unlock()
	descriptor := protocol.StreamDescriptor{StreamID: streamID, Direction: "server-to-client", ContentType: "application/nelvi+json", Metadata: map[string]any{"topic": "developer.logs"}}
	start := func() {
		go func() {
			defer s.guardGoroutine("ws.stream.developer_logs", c)
			defer cancel()
			defer func() { c.streamsMu.Lock(); delete(c.streams, streamID); c.streamsMu.Unlock() }()
			records, dropped, stop := s.logger.SubscribeDeveloperLogs(user.OrganizationID)
			defer stop()
			verify := func() bool {
				check, done := context.WithTimeout(adminWorkspaceContext(ctx, c.adminWorkspace), 3*time.Second)
				defer done()
				cached, currentToken, currentSession, ok := c.authSnapshot()
				currentGrant, hasGrant := c.workspaceSnapshot()
				if !ok || !hasGrant || cached.ID != user.ID || cached.OrganizationID != user.OrganizationID || currentToken != token || currentSession.ID != originalSession.ID || currentGrant.SessionID != grant.SessionID || currentGrant.Generation != grant.Generation || s.isConsumerWorkspace(check) {
					return false
				}
				current, session, ok, err := s.store.ResolveSession(check, token)
				if err != nil || !ok || current.ID != user.ID || current.OrganizationID != user.OrganizationID || session.ID != originalSession.ID || !current.Enabled {
					return false
				}
				authority, err := s.actorAuthority(check, current)
				if err != nil || !authority.Found || !technicalAdmin(authority.User) || !authz.DecideSnapshot(authority, "nelvi.system.read").Allowed || (c.adminWorkspace && !adminWorkspaceUserAllowed(authority.User)) {
					return false
				}
				workspace, err := s.workspace.GetSession(check, grant.SessionID)
				return err == nil && workspaceGrantOwnsSession(currentGrant, workspace, time.Now())
			}
			seq := uint64(0)
			reason := "cancelled"
			defer func() {
				_ = c.conn.WriteJSON(protocol.StreamEnd{Protocol: protocol.Name, Type: "stream.end", StreamID: streamID, Sequence: seq, Summary: map[string]any{"reason": reason}, Time: time.Now().UTC()})
			}()
			if !verify() {
				reason = "authorization-ended"
				return
			}
			tick := time.NewTicker(time.Second)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
					if !verify() {
						reason = "authorization-ended"
						return
					}
					batch := make([]observability.DeveloperLogRecord, 0, 128)
					for len(batch) < 128 {
						select {
						case record := <-records:
							batch = append(batch, record)
						default:
							goto send
						}
					}
				send:
					lost := dropped()
					if len(batch) == 0 && lost == 0 {
						continue
					}
					// Recheck local identity after the store reads; an organization switch
					// must never deliver a previously queued batch to the new workspace.
					latest, latestToken, latestSession, ok := c.authSnapshot()
					latestGrant, hasGrant := c.workspaceSnapshot()
					if ctx.Err() != nil || !ok || !hasGrant || latest.ID != user.ID || latest.OrganizationID != user.OrganizationID || latestToken != token || latestSession.ID != originalSession.ID || latestGrant.SessionID != grant.SessionID || latestGrant.Generation != grant.Generation {
						reason = "authorization-ended"
						return
					}
					seq++
					if c.conn.WriteJSON(protocol.StreamChunk{Protocol: protocol.Name, Type: "stream.chunk", StreamID: streamID, Sequence: seq, Data: map[string]any{"records": batch, "dropped": lost}, Time: time.Now().UTC()}) != nil {
						return
					}
				}
			}
		}()
	}
	return dispatchResult{response: protocol.OK(rc.request.ID, descriptor), afterSend: start}
}
