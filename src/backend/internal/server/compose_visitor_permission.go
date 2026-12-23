package server

import (
	"context"
	"nelvi/internal/store"
)

// This is only used by the fixed visitor entity CRUD data plane. It is NOT
// equivalent to an IAM grant or authorization for arbitrary Core methods.
func (s *Server) composeVisitorEntityPermission(ctx context.Context, user store.PublicUser, appID, permission string) (bool, error) {
	if user.Kind != store.PrincipalComposeVisitor || permission == "" || appID == "" {
		return false, nil
	}
	current, found, err := s.store.ComposeVisitorByID(ctx, user.ID, user.OrganizationID, appID)
	if err != nil || !found {
		return false, err
	}
	user = current
	app, ok := s.appAuthorization(appID)
	var orgCondition1 bool
	var orgReadErr1 error
	orgCondition1 = !ok || !app.GuestAccess || app.LaunchPermission != "" || !appAllowsTarget(app.Targets, "compose")
	if !orgCondition1 {
		orgCondition1, orgReadErr1 = s.store.OrganizationBundleAllowed(ctx, user.OrganizationID, app.BundleID)
		if orgReadErr1 != nil {
			return false, orgReadErr1
		}
		orgCondition1 = !orgCondition1
	}
	if orgCondition1 {
		return false, nil
	}
	for _, declared := range app.Permissions {
		if declared == permission {
			return true, nil
		}
	}
	return false, nil
}
