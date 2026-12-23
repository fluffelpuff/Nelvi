package server

import (
	"context"
	"net/http"
	"strings"

	"nelvi/internal/authz"
	"nelvi/internal/filetransfer"
	"nelvi/internal/store"
)

const publicFileTransferPrefix = "/_nelvi/files/"
const serviceFileTransferPrefix = "/_nelvi/internal/files/"
const fileIngressHeader = "X-Nelvi-File-Ingress"

type fileAuthorityContextKey struct{}
type fileAuthority struct {
	workspace   *filetransfer.WorkspaceAuthority
	serviceOnly bool
}

func (s *Server) fileWorkspaceContext(ctx context.Context, c *client, user store.PublicUser) context.Context {
	if c == nil {
		return ctx
	}
	ctx = adminWorkspaceContext(ctx, c.adminWorkspace)
	_, _, session, ok := c.authSnapshot()
	if !ok || session.ID == "" || session.UserID != user.ID || session.OrganizationID != user.OrganizationID {
		return ctx
	}
	return context.WithValue(ctx, fileAuthorityContextKey{}, fileAuthority{workspace: &filetransfer.WorkspaceAuthority{
		Kind: s.workspaceAccessKind(ctx), Host: c.workspaceHost, SessionID: session.ID, UserID: user.ID, OrganizationID: user.OrganizationID,
	}})
}

func serviceFileContext(ctx context.Context, workspace *filetransfer.WorkspaceAuthority) context.Context {
	return context.WithValue(ctx, fileAuthorityContextKey{}, fileAuthority{workspace: workspace, serviceOnly: true})
}

func bindFileTicket(ctx context.Context, ticket *filetransfer.Ticket) {
	a, _ := ctx.Value(fileAuthorityContextKey{}).(fileAuthority)
	ticket.Workspace, ticket.ServiceOnly = a.workspace, a.serviceOnly
}

func fileTransferPath(ticket filetransfer.Ticket) string {
	if ticket.ServiceOnly {
		return serviceFileTransferPrefix + ticket.Kind
	}
	return publicFileTransferPrefix + ticket.Kind
}

// Revalidate the original Core authority, even when the file is transferred
// directly to the separate data-plane process. A change of edition, group,
// session organization or domain cannot upgrade or preserve a stale grant.
func (s *Server) fileWorkspaceAllowed(ctx context.Context, a *filetransfer.WorkspaceAuthority) (bool, error) {
	if a == nil || a.SessionID == "" || a.UserID == "" || a.Host == "" {
		return false, nil
	}
	ctx = adminWorkspaceContext(ctx, a.Kind == "admin")
	if s.workspaceAccessKind(ctx) != a.Kind || (a.Kind == "admin" && (s.cfg.Edition != store.EditionEnterprise || s.cfg.WorkspaceAdminAddr == "")) {
		return false, nil
	}
	session, ok, err := s.store.SessionByID(ctx, a.SessionID)
	if err != nil || !ok {
		return false, err
	}
	if session.UserID != a.UserID || session.OrganizationID != a.OrganizationID {
		return false, nil
	}
	user, ok, err := s.store.ContextualUser(ctx, a.UserID, a.OrganizationID)
	if err != nil || !ok {
		return false, err
	}
	if !user.Enabled || (a.Kind == "admin" && !adminWorkspaceUserAllowed(user)) {
		return false, nil
	}
	if len(a.DelegatedPermissions) > 0 {
		snapshot, err := s.store.AuthorizationSnapshot(ctx, a.UserID, a.OrganizationID, "")
		if err != nil {
			return false, err
		}
		if !snapshot.Found {
			return false, nil
		}
		for _, permission := range a.DelegatedPermissions {
			if !authz.DecideSnapshot(snapshot, permission).Allowed {
				return false, nil
			}
		}
		if a.DelegatedAccessScope != "" {
			scope, err := s.workspaceAccessScope(ctx, snapshot.User, a.Host)
			return err == nil && scope == a.DelegatedAccessScope, err
		}
	}
	return s.workspaceHostAllows(ctx, a.Host, a.OrganizationID)
}

// The public proxy overwrites both headers using its configured secret and
// actual listening port. NService uses the separate internal URI, which the
// public proxy never routes. No caller-supplied ingress header is trusted.
func (s *Server) fileTicketAllowed(r *http.Request, t filetransfer.Ticket) (bool, error) {
	internal := strings.HasPrefix(r.URL.Path, serviceFileTransferPrefix)
	if internal != t.ServiceOnly {
		return false, nil
	}
	if internal {
		if len(r.Header.Values(fileIngressHeader)) != 0 || len(r.Header.Values(ingressProxySecretHeader)) != 0 {
			return false, nil
		}
		if t.Workspace == nil {
			return t.DelegationID == "", nil
		}
		return s.fileWorkspaceAllowed(r.Context(), t.Workspace)
	}
	// Unbound tickets are not accepted by a deployed, proxy-authenticated
	// data plane. Local unsplit development fixtures retain their local path.
	if t.Workspace == nil {
		if s.cfg.IngressProxySecret != "" || s.cfg.WorkspaceAdminAddr != "" || t.DelegationID != "" {
			return false, nil
		}
		return s.workspaceHostAllows(r.Context(), r.Host, t.OrganizationID)
	}
	a := t.Workspace
	if s.cfg.IngressProxySecret != "" || a.Kind == "admin" || a.Kind == "consumer" {
		values := r.Header.Values(fileIngressHeader)
		if !s.trustedWorkspaceProxy(r) || len(values) != 1 {
			return false, nil
		}
		expected := "primary"
		if a.Kind == "admin" {
			expected = "admin"
		}
		if values[0] != expected {
			return false, nil
		}
	}
	// Compare the entire authority, including the port; the domain lookup
	// below separately enforces the current organization/domain assignment.
	if !strings.EqualFold(a.Host, r.Host) || (t.OrganizationID != "" && t.OrganizationID != a.OrganizationID) {
		return false, nil
	}
	if a.Kind == "consumer" && (t.Scope == store.FileScopeSystem || t.Scope == store.FileScopeAddon) {
		return false, nil
	}
	return s.fileWorkspaceAllowed(r.Context(), a)
}

func (s *Server) admitFileTicket(w http.ResponseWriter, r *http.Request, ticket filetransfer.Ticket) bool {
	allowed, err := s.fileTicketAllowed(r, ticket)
	if err != nil {
		http.Error(w, "state unavailable", http.StatusServiceUnavailable)
		return false
	}
	if !allowed {
		http.Error(w, "file transfer access denied", http.StatusForbidden)
		return false
	}
	return true
}

func (s *Server) fileManageAllowed(ctx context.Context, authority store.AuthorizationSnapshot) bool {
	return !s.isConsumerWorkspace(ctx) && authz.DecideSnapshot(authority, "nelvi.files.manage").Allowed
}
