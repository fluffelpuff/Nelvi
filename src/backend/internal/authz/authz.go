package authz

import (
	"context"
	"sort"
	"strings"

	"nelvi/internal/persistence"
	"nelvi/internal/registry"
	"nelvi/internal/store"
)

type Engine struct {
	store interface {
		persistence.IAMStore
		persistence.OrganizationStore
	}
}

type GrantSource struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

type Decision struct {
	Permission string        `json:"permission"`
	Allowed    bool          `json:"allowed"`
	Sources    []GrantSource `json:"sources,omitempty"`
}

func New(dataStore interface {
	persistence.IAMStore
	persistence.OrganizationStore
}) *Engine {
	return &Engine{store: dataStore}
}

var organizationAdminPermissions = []string{
	"nelvi.organizations.read", "nelvi.organizations.manage",
	"nelvi.registry.read", "nelvi.settings.read", "nelvi.settings.write", "nelvi.settings.manage",
	"nelvi.files.use", "nelvi.files.share", "nelvi.files.manage",
	"nelvi.runtime.use",
	"nelvi.secrets.read", "nelvi.secrets.manage",
	"nelvi.bundles.read", "nelvi.bundles.manage", "nelvi.repositories.read", "nelvi.repositories.manage",
}

func organizationAdminCan(permission string) bool {
	for _, value := range organizationAdminPermissions {
		if value == permission {
			return true
		}
	}
	return false
}

// scopedGroups separates platform grants from home-organization grants.
// The legacy GroupIDs fallback is used only for non-contextual callers.
func scopedGroups(user store.PublicUser, groups []store.Group) []struct {
	group store.Group
	kind  string
} {
	result := []struct {
		group store.Group
		kind  string
	}{}
	globalIDs := user.GlobalGroupIDs
	orgIDs := user.OrganizationGroupIDs
	if user.HomeOrganizationID == "" && user.OrganizationID == "" && globalIDs == nil && orgIDs == nil {
		globalIDs = user.GroupIDs
	}
	globalSet := map[string]bool{}
	for _, id := range globalIDs {
		globalSet[id] = true
	}
	for _, group := range groups {
		if globalSet[group.ID] && (group.OrganizationID == "" || group.OrganizationID == store.DefaultOrganizationID) {
			result = append(result, struct {
				group store.Group
				kind  string
			}{group, "global-group"})
		}
	}
	orgID := user.HomeOrganizationID
	if orgID == "" {
		orgID = user.OrganizationID
	}
	orgSet := map[string]bool{}
	for _, id := range orgIDs {
		orgSet[id] = true
	}
	for _, group := range groups {
		if group.OrganizationID != orgID {
			continue
		}
		// The platform's built-in groups can appear under the default root
		// organization in legacy data. They are NEVER tenant grants.
		if group.ID == "nelvi-administrators" || group.ID == "nelvi-users" {
			continue
		}
		if orgSet[group.ID] {
			result = append(result, struct {
				group store.Group
				kind  string
			}{group, "organization-group"})
		}
	}
	return result
}

func (e *Engine) Effective(ctx context.Context, user store.PublicUser) ([]string, error) {
	snapshot, err := e.store.AuthorizationSnapshot(ctx, user.ID, user.OrganizationID, "")
	if err != nil || !snapshot.Found {
		return nil, err
	}
	return EffectiveSnapshot(snapshot), nil
}

func EffectiveSnapshot(snapshot store.AuthorizationSnapshot) []string {
	if !snapshot.Found {
		return nil
	}
	user := snapshot.User
	if user.Role == "admin" {
		return []string{"*"}
	}
	permissions := map[string]bool{}
	if user.OrganizationRole == "admin" {
		for _, permission := range organizationAdminPermissions {
			permissions[permission] = true
		}
	}
	groups := scopedGroups(user, snapshot.Groups)
	for _, entry := range groups {
		for _, permission := range entry.group.Permissions {
			if permission != "" && permission != "*" && (entry.kind != "organization-group" || !registry.IsCorePermission(permission) || organizationPermissionDelegable(permission)) {
				permissions[permission] = true
			}
		}
	}
	out := make([]string, 0, len(permissions))
	for permission := range permissions {
		out = append(out, permission)
	}
	sort.Strings(out)
	return out
}

func (e *Engine) Decide(ctx context.Context, user store.PublicUser, permission string) (Decision, error) {
	decision, _, err := e.DecideBundle(ctx, user, permission, "")
	return decision, err
}

// DecideBundle evaluates the audience and permission on the same state revision.
func (e *Engine) DecideBundle(ctx context.Context, user store.PublicUser, permission, bundleID string) (Decision, bool, error) {
	snapshot, err := e.store.AuthorizationSnapshot(ctx, user.ID, user.OrganizationID, bundleID)
	if err != nil || !snapshot.Found || !snapshot.BundleVisible {
		return Decision{Permission: permission}, false, err
	}
	return DecideSnapshot(snapshot, permission), true, nil
}

func DecideSnapshot(snapshot store.AuthorizationSnapshot, permission string) Decision {
	if !snapshot.Found {
		return Decision{Permission: permission}
	}
	user := snapshot.User
	permission = strings.TrimSpace(permission)
	decision := Decision{Permission: permission, Allowed: permission == ""}
	if permission == "" {
		decision.Sources = []GrantSource{{Kind: "implicit", ID: "public"}}
		return decision
	}
	if user.Role == "admin" {
		decision.Allowed = true
		if user.AssignedRole == "user" {
			decision.Sources = []GrantSource{{Kind: "global-group", ID: "nelvi-administrators", Name: "Administrator"}}
		} else {
			decision.Sources = []GrantSource{{Kind: "technical-role", ID: "admin", Name: "Administrator"}}
		}
		return decision
	}
	if user.OrganizationRole == "admin" && organizationAdminCan(permission) {
		decision.Allowed = true
		decision.Sources = append(decision.Sources, GrantSource{Kind: "organization-role", ID: user.OrganizationID + ":admin", Name: "Organisationsadministrator"})
	}
	groups := scopedGroups(user, snapshot.Groups)
	for _, entry := range groups {
		for _, value := range entry.group.Permissions {
			// Persisted tenant groups must never carry a wildcard, even
			// if the group was loaded from an older state snapshot.
			if entry.kind == "organization-group" && (value == "*" || (registry.IsCorePermission(value) && !organizationPermissionDelegable(value))) {
				continue
			}
			if value == permission || (value == "*" && entry.kind == "global-group") {
				decision.Allowed = true
				decision.Sources = append(decision.Sources, GrantSource{Kind: entry.kind, ID: entry.group.ID, Name: entry.group.Name})
				break
			}
		}
	}
	sort.Slice(decision.Sources, func(i, j int) bool { return decision.Sources[i].ID < decision.Sources[j].ID })
	return decision
}

// ValidateOrganizationAssignments accepts bundle-defined permissions and the
// explicitly tenant-safe subset of Core permissions. Platform/recovery IAM
// permissions can therefore never be delegated through an organization group.
func (e *Engine) ValidateOrganizationAssignments(values []string, reg *registry.Registry) (valid []string, unknown []string) {
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		registered, ok := reg.Permission(value)
		if !ok || value == "*" {
			unknown = append(unknown, value)
			continue
		}
		if registered.Source.Kind != "core" || organizationPermissionDelegable(value) {
			valid = append(valid, value)
		} else {
			unknown = append(unknown, value)
		}
	}
	sort.Strings(valid)
	sort.Strings(unknown)
	return
}

func organizationPermissionDelegable(permission string) bool {
	switch permission {
	case "nelvi.organizations.read",
		"nelvi.registry.read",
		"nelvi.settings.read", "nelvi.settings.write",
		"nelvi.files.use", "nelvi.files.share", "nelvi.files.manage",
		"nelvi.secrets.read", "nelvi.secrets.manage",
		"nelvi.bundles.read", "nelvi.repositories.read",
		"nelvi.background.read", "nelvi.runtime.use", "nelvi.jobs.read", "nelvi.jobs.manage",
		"nelvi.audit.read":
		return true
	default:
		return false
	}
}

func (e *Engine) ValidateAssignments(values []string, reg *registry.Registry) (valid []string, unknown []string) {
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		if value == "*" {
			unknown = append(unknown, value)
			continue
		}
		if reg.HasPermission(value) {
			valid = append(valid, value)
		} else {
			unknown = append(unknown, value)
		}
	}
	sort.Strings(valid)
	sort.Strings(unknown)
	return
}
