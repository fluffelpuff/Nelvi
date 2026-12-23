package server

import (
	"context"
	"errors"
	"nelvi/internal/store"
)

// Widgets are first-party controls; custom NAPP widget support will need a separate
// capability/permission model. User settings never contain HTML, code, or URLs.
var dashboardDefaultWidgets = []string{"apps", "active", "clock"}

func validateDashboardWidgetIDs(ids []string) error {
	if len(ids) < 1 || len(ids) > 4 {
		return errors.New("dashboard must contain 1 to 4 widgets")
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if (id != "apps" && id != "active" && id != "clock" && id != "account") || seen[id] {
			return errors.New("unknown or duplicate dashboard widget")
		}
		seen[id] = true
	}
	return nil
}

func (s *Server) dashboardWidgetsFor(ctx context.Context, user store.PublicUser) ([]string, error) {
	item, ok, err := s.store.Setting(ctx, store.SettingScopeUser, user.ID, "workspace", "dashboardwidgets")
	if err != nil {
		return nil, err
	}
	if ok {
		ids := []string{}
		switch data := item.Value.(type) {
		case []string:
			ids = append(ids, data...)
		case []any:
			for _, value := range data {
				v, ok := value.(string)
				if !ok {
					return append([]string(nil), dashboardDefaultWidgets...), nil
				}
				ids = append(ids, v)
			}
		}
		if validateDashboardWidgetIDs(ids) == nil {
			return ids, nil
		}
	}
	return append([]string(nil), dashboardDefaultWidgets...), nil
}
