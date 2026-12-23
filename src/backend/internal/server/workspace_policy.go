package server

import (
	"context"
	"errors"
	"strings"

	"nelvi/internal/store"
)

// Workspace policy is owned by the authenticated user's home organization.
// User display preferences must never elevate launch privileges or override it.
type workspacePolicy struct {
	DefaultMode  string   `json:"defaultMode"`
	AllowedModes []string `json:"allowedModes"`
	SingleAppID  string   `json:"singleAppId"`
}

func defaultWorkspacePolicy() workspacePolicy {
	return workspacePolicy{DefaultMode: "desktop", AllowedModes: []string{"desktop"}}
}
func validWorkspaceMode(mode string) bool {
	return mode == "desktop" || mode == "single" || mode == "tabs" || mode == "sidebar" || mode == "dashboard"
}
func modeAllowed(policy workspacePolicy, mode string) bool {
	for _, allowed := range policy.AllowedModes {
		if mode == allowed {
			return true
		}
	}
	return false
}
func validateWorkspacePolicy(policy workspacePolicy) error {
	if !validWorkspaceMode(policy.DefaultMode) {
		return errors.New("unsupported workspace default mode")
	}
	if len(policy.AllowedModes) == 0 || len(policy.AllowedModes) > 5 {
		return errors.New("invalid workspace allowed modes")
	}
	seen := map[string]bool{}
	for _, mode := range policy.AllowedModes {
		if !validWorkspaceMode(mode) || seen[mode] {
			return errors.New("invalid workspace allowed mode")
		}
		seen[mode] = true
	}
	if !seen[policy.DefaultMode] {
		return errors.New("workspace default must be enabled")
	}
	if seen["single"] && strings.TrimSpace(policy.SingleAppID) == "" {
		return errors.New("single app view requires a configured application")
	}
	if len(policy.SingleAppID) > 180 || strings.ContainsAny(policy.SingleAppID, " \n\r\t") {
		return errors.New("invalid single app ID")
	}
	return nil
}
func (s *Server) workspacePolicyFor(ctx context.Context, user store.PublicUser) (workspacePolicy, error) {
	policy := defaultWorkspacePolicy()
	if user.OrganizationID == "" {
		return policy, nil
	}
	item, ok, err := s.store.Setting(ctx, store.SettingScopeOrganization, user.OrganizationID, "workspace", "policy")
	if err != nil {
		return workspacePolicy{}, err
	}
	if !ok {
		return policy, nil
	}
	value, ok := item.Value.(map[string]any)
	if !ok {
		return policy, nil
	}
	newPolicy := workspacePolicy{}
	newPolicy.DefaultMode, _ = value["defaultMode"].(string)
	newPolicy.SingleAppID, _ = value["singleAppId"].(string)
	if modes, ok := value["allowedModes"].([]any); ok {
		for _, mode := range modes {
			if name, ok := mode.(string); ok {
				newPolicy.AllowedModes = append(newPolicy.AllowedModes, name)
			}
		}
	} else if modes, ok := value["allowedModes"].([]string); ok {
		newPolicy.AllowedModes = modes
	}
	if validateWorkspacePolicy(newPolicy) != nil {
		return policy, nil
	} // fail closed on stale or damaged policies
	return newPolicy, nil
}
func parseWorkspaceAllowedModes(value string) []string {
	modes := []string{}
	for _, mode := range strings.Split(value, ",") {
		mode = strings.TrimSpace(mode)
		if mode != "" {
			modes = append(modes, mode)
		}
	}
	return modes
}
func (s *Server) setWorkspacePolicyFor(ctx context.Context, user store.PublicUser, policy workspacePolicy) error {
	if err := validateWorkspacePolicy(policy); err != nil {
		return err
	}
	// The assigned app must currently be launchable by the administrator.
	// Actual launch permissions are rechecked by the app catalog for every user.
	if modeAllowed(policy, "single") {
		catalog, err := s.appCatalog(ctx, user)
		if err != nil {
			return err
		}
		found := false
		if apps, ok := catalog["apps"].([]map[string]any); ok {
			for _, entry := range apps {
				if app, ok := entry["app"].(map[string]any); ok {
					if def, ok := app["definition"].(map[string]any); ok && def["id"] == policy.SingleAppID {
						found = true
					}
				}
			}
		}
		if !found {
			return errors.New("single app is not in the administrator's available app catalog")
		}
	}
	_, err := s.store.SetSetting(ctx, store.SettingScopeOrganization, user.OrganizationID, "workspace", "policy", map[string]any{
		"defaultMode": policy.DefaultMode, "allowedModes": policy.AllowedModes, "singleAppId": policy.SingleAppID,
	})
	return err
}
func (s *Server) resolvedWorkspaceMode(ctx context.Context, user store.PublicUser, policy workspacePolicy) (string, error) {
	if item, ok, err := s.store.Setting(ctx, store.SettingScopeUser, user.ID, "workspace", "mode"); err != nil {
		return "", err
	} else if ok {
		if pref, ok := item.Value.(string); ok && modeAllowed(policy, pref) {
			return pref, nil
		}
	}
	return policy.DefaultMode, nil
}
