package server

import (
	"context"
	"nelvi/internal/protocol"
	"nelvi/internal/registry"
	"nelvi/internal/store"
	"strings"
	"time"
)

func technicalAdmin(user store.PublicUser) bool { return user.Role == "admin" }

// Platform-wide settings and system secrets are only available to technical
// administrators whose canonical home is the platform root. A technical role
// assigned inside a customer branch does not override tenant isolation.
func platformRootAdmin(user store.PublicUser) bool {
	return technicalAdmin(user) && user.HomeOrganizationID == store.DefaultOrganizationID
}

func (s *Server) userByIDAny(ctx context.Context, id string) (store.PublicUser, bool, error) {
	principals, err := s.store.ListPrincipals(ctx)
	if err != nil {
		return store.PublicUser{}, false, err
	}
	for _, user := range principals {
		if user.ID == id {
			return user, true, nil
		}
	}
	return store.PublicUser{}, false, nil
}

func groupByIDIn(groups []store.Group, id string) (store.Group, bool) {
	id = strings.TrimSpace(id)
	for _, group := range groups {
		if group.ID == id {
			return group, true
		}
	}
	return store.Group{}, false
}

func dangerousPermission(reg *registry.Registry, permission string) bool {
	if permission == "*" {
		return true
	}
	registered, ok := reg.Permission(permission)
	return ok && registered.Definition.Dangerous
}

func (s *Server) groupPrivileged(reg *registry.Registry, group store.Group) bool {
	if group.ID == "nelvi-administrators" {
		return true
	}
	for _, permission := range group.Permissions {
		if dangerousPermission(reg, permission) {
			return true
		}
	}
	return false
}

func (s *Server) groupIDsPrivilegedIn(reg *registry.Registry, groups []store.Group, ids []string) bool {
	for _, id := range store.EffectiveGroupIDs(groups, ids, store.DefaultOrganizationID, true) {
		if group, ok := groupByIDIn(groups, id); ok && s.groupPrivileged(reg, group) {
			return true
		}
	}
	return false
}

func (s *Server) permissionsPrivileged(reg *registry.Registry, permissions []string) bool {
	for _, permission := range permissions {
		if dangerousPermission(reg, permission) {
			return true
		}
	}
	return false
}

func (s *Server) userPrivilegedIn(reg *registry.Registry, groups []store.Group, user store.PublicUser) bool {
	return technicalAdmin(user) || s.groupIDsPrivilegedIn(reg, groups, user.GroupIDs)
}

func privilegeDenied(id string) protocol.Response {
	return protocol.FailWith(id, protocol.Error{
		Code:      "PRIVILEGE_ESCALATION_DENIED",
		Message:   "Diese Änderung betrifft technische oder gefährliche Nelvi-Rechte und erfordert ein Administratorkonto.",
		Category:  "permission",
		Retryable: false,
	})
}

// currentAuthenticatedUser refreshes identity and account state from durable
// storage for every authenticated request/event decision. Cached WebSocket
// identity data is never an authorization source after login.
func (s *Server) currentAuthenticatedUser(ctx context.Context, c *client) (store.PublicUser, bool, error) {
	_, token, _, cached := c.authSnapshot()
	if !cached || token == "" {
		return store.PublicUser{}, false, nil
	}
	user, item, ok, err := s.store.ResolveSession(ctx, token)
	// Unavailable storage is not a revocation. Never authorize from cached identity.
	if err != nil {
		return store.PublicUser{}, false, err
	}
	if !ok || !user.Enabled || (c.adminWorkspace && !adminWorkspaceUserAllowed(user)) {
		c.clearAuth()
		return store.PublicUser{}, false, nil
	}
	c.setAuth(user, token, item)
	return user, true, nil
}

func (s *Server) revokeUserSessions(userID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := s.store.RevokeUserSessions(ctx, userID, ""); err != nil {
		return err
	}
	s.closeUserSessionSurfaces(userID)
	return nil
}

func (s *Server) closeUserSessionSurfaces(userID string) {
	s.terminalCloseUser(userID)
	s.revokeSystemSurfacesForUser(userID)
}

// actorAuthority reads the canonical authorization state for an actor. A
// PublicUser passed into a dispatcher identifies the actor and selected
// organization only; its role and groups are never independent authority.
func (s *Server) actorAuthority(ctx context.Context, user store.PublicUser) (store.AuthorizationSnapshot, error) {
	return s.store.AuthorizationSnapshot(ctx, user.ID, user.OrganizationID, "")
}

// refreshActor is for role-only RPCs and the beginning of decisions which
// derive their required permission from the actor's current scope.
func (s *Server) refreshActor(ctx context.Context, user *store.PublicUser, requestID string) *protocol.Response {
	authority, err := s.actorAuthority(ctx, *user)
	if err != nil {
		r := stateFailure(requestID, err)
		return &r
	}
	if !authority.Found {
		r := permissionDenied(requestID, "authenticated identity")
		return &r
	}
	*user = authority.User
	return nil
}

// A failed login must discard its own unpublished credential even when the
// original request has ended. This is a separate, bounded compensating action.
func (s *Server) discardUnpublishedSession(id string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return s.store.RevokeSession(ctx, id)
}

// Membership sets are unordered. An unchanged field in a form is not a
// privilege-bearing change; nil is handled separately by the caller.
func sameGroupMembers(a, b []string) bool {
	left := map[string]bool{}
	right := map[string]bool{}
	for _, id := range a {
		left[strings.TrimSpace(id)] = true
	}
	for _, id := range b {
		right[strings.TrimSpace(id)] = true
	}
	if len(left) != len(right) {
		return false
	}
	for id := range left {
		if !right[id] {
			return false
		}
	}
	return true
}
