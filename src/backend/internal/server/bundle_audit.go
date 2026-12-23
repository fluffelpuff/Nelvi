package server

import (
	"context"
	"nelvi/internal/store"
)

func (s *Server) auditBundle(ctx context.Context, user store.PublicUser, action string, details any) {
	if err := s.store.AppendBundleAudit(ctx, action, details, store.BundleAuditContext{OrganizationID: user.OrganizationID, UserID: user.ID, Username: user.Username}); err != nil {
		s.logger.Error("bundle.audit_failed", map[string]any{"error": err.Error(), "action": action, "organizationId": user.OrganizationID, "userId": user.ID})
	}
}
