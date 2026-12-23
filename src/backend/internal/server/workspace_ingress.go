package server

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
	"nelvi/internal/workspace"
)

type adminWorkspaceContextKey struct{}

func adminWorkspaceContext(ctx context.Context, admin bool) context.Context {
	return context.WithValue(ctx, adminWorkspaceContextKey{}, admin)
}

func isAdminWorkspace(ctx context.Context) bool {
	admin, _ := ctx.Value(adminWorkspaceContextKey{}).(bool)
	return admin
}

// Only effective global group membership from the Store counts, including
// transitive membership; organization-scoped group IDs and an
// arbitrary role or permission claim are not accepted as ingress authority.
func adminWorkspaceUserAllowed(user store.PublicUser) bool {
	if !user.Enabled || user.Kind != store.PrincipalHuman {
		return false
	}
	for _, id := range user.GlobalGroupIDs {
		if id == "nelvi-administrators" {
			return true
		}
	}
	return false
}

// Mounted exclusively on the configured Core admin listener. The existing
// authenticated ingress proxy must reach this listener. Host, Origin and
// arbitrary caller-supplied headers do not select the listener's authority.
func (s *Server) AdminWorkspaceHandler() http.Handler {
	next := s.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.Edition != store.EditionEnterprise || s.cfg.WorkspaceAdminAddr == "" || !s.trustedWorkspaceProxy(r) {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/_nelvi/internal/") || strings.HasPrefix(r.URL.Path, systemSurfaceGatewayPrefix) || r.URL.Path == "/metrics" {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r.WithContext(adminWorkspaceContext(r.Context(), true)))
	})
}

func (s *Server) isConsumerWorkspace(ctx context.Context) bool {
	return s.cfg.Edition == store.EditionEnterprise && s.cfg.WorkspaceAdminAddr != "" && !isAdminWorkspace(ctx)
}

func (s *Server) trustedWorkspaceProxy(r *http.Request) bool {
	secret := s.cfg.IngressProxySecret
	provided := r.Header.Values(ingressProxySecretHeader)
	return len(secret) >= 32 && len(provided) == 1 && subtle.ConstantTimeCompare([]byte(provided[0]), []byte(secret)) == 1
}

// The administrative system app is not part of the consumer workspace.
func (s *Server) workspaceAppAllowed(ctx context.Context, id string) bool {
	return !s.isConsumerWorkspace(ctx) || strings.TrimSpace(id) != "nelvi.admin-center"
}

// Shell-facing informational value; never consumed as an authorization claim.
func (s *Server) workspaceAccessKind(ctx context.Context) string {
	if isAdminWorkspace(ctx) {
		return "admin"
	}
	if s.cfg.Edition == store.EditionBasic {
		return "basic"
	}
	if s.isConsumerWorkspace(ctx) {
		return "consumer"
	}
	return "legacy"
}

func consumerWorkspaceDenied(id string) protocol.Response {
	return protocol.FailWith(id, protocol.Error{Code: "WORKSPACE_ADMIN_REQUIRED", Message: "This operation is not available in the Consumer Workspace", Category: "permission"})
}

func (s *Server) workspaceCoreMethods(ctx context.Context, appOnly bool) []coreMethodDefinition {
	all := describeCoreMethods(appOnly)
	if !s.isConsumerWorkspace(ctx) {
		return all
	}
	out := all[:0]
	for _, method := range all {
		if method.ConsumerAllowed {
			out = append(out, method)
		}
	}
	return out
}

// workspaceAccessScope derives persistent recovery authority from the actual
// listener and the current verified domain, never from client recovery data.
func (s *Server) workspaceAccessScope(ctx context.Context, user store.PublicUser, host string) (string, error) {
	if isAdminWorkspace(ctx) {
		if !adminWorkspaceUserAllowed(user) {
			return "", workspace.ErrNotFound
		}
		return "admin", nil
	}
	if !s.isConsumerWorkspace(ctx) {
		return "", nil
	}
	domain, bound, recognized, err := s.workspaceHostDomain(ctx, host)
	if err != nil {
		return "", err
	}
	if !bound || !recognized || domain.ID == "" {
		return "", workspace.ErrNotFound
	}
	allowed, err := s.store.WorkspaceDomainAllowsOrganization(ctx, domain, user.OrganizationID)
	if err != nil {
		return "", err
	}
	if !allowed {
		return "", workspace.ErrNotFound
	}
	return "consumer:" + domain.ID, nil
}

// A persisted runtime can be reconciled without a browser connection, but
// only as long as its original Workspace authority is still valid.
func (s *Server) persistedWorkspaceAccessAllowed(ctx context.Context, user store.PublicUser, scope string) (bool, error) {
	split := s.cfg.Edition == store.EditionEnterprise && s.cfg.WorkspaceAdminAddr != ""
	if !split {
		return scope == "", nil
	}
	if scope == "admin" {
		return adminWorkspaceUserAllowed(user), nil
	}
	if !strings.HasPrefix(scope, "consumer:") {
		return false, nil
	}
	domain, found, err := s.store.WorkspaceDomainByID(ctx, strings.TrimPrefix(scope, "consumer:"))
	if err != nil || !found {
		return false, err
	}
	return s.store.WorkspaceDomainAllowsOrganization(ctx, domain, user.OrganizationID)
}

type workspaceAccessScopeKey struct{}

func (s *Server) requestWorkspaceAccessScope(rc *requestContext, user store.PublicUser) (string, error) {
	if scope, ok := rc.Context.Value(workspaceAccessScopeKey{}).(string); ok {
		return scope, nil
	}
	host := ""
	if rc.client != nil {
		host = rc.client.workspaceHost
	}
	return s.workspaceAccessScope(rc.Context, user, host)
}
