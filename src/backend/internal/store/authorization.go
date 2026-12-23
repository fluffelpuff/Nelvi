package store

import "context"

// AuthorizationSnapshot reads the current identity, scoped membership, groups
// and optional installation audience from one verified state revision.
// A missing/disabled identity or invalid organization never grants authority.
type AuthorizationSnapshot struct {
	User           PublicUser
	Groups         []Group
	Found          bool
	BundleVisible  bool
	VisibleBundles map[string]bool
	AllowedBundles map[string]bool
	// Both sets use the actor's canonical home, not caller-provided roles.
	OrganizationSubtree       map[string]bool
	AccessibleOrganizations   map[string]bool
	ActiveOrganizationSubtree map[string]bool
	DomainDelegation          WorkspaceDomainDelegation
}

func (s *Store) AuthorizationSnapshot(ctx context.Context, userID, organizationID, bundleID string) (AuthorizationSnapshot, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return AuthorizationSnapshot{}, err
	}
	defer s.mu.RUnlock()
	return s.authorizationSnapshotLocked(userID, organizationID, bundleID), nil
}

func (s *Store) authorizationSnapshotLocked(userID, organizationID, bundleID string) AuthorizationSnapshot {
	for _, base := range s.data.Users {
		if base.ID != userID || !base.Enabled {
			continue
		}
		user, ok := s.contextualUserLocked(base, organizationID)
		if !ok {
			return AuthorizationSnapshot{}
		}
		result := AuthorizationSnapshot{User: user, Found: true, BundleVisible: bundleID == ""}
		hierarchy := newOrganizationHierarchy(s.data.Organizations)
		result.OrganizationSubtree = hierarchy.descendants(user.HomeOrganizationID)
		result.ActiveOrganizationSubtree = hierarchy.descendants(user.OrganizationID)
		if user.HomeOrganizationID != DefaultOrganizationID {
			result.DomainDelegation = s.domainDelegationEffectiveLocked(user.HomeOrganizationID, hierarchy)
		} else {
			result.DomainDelegation = WorkspaceDomainDelegation{OrganizationID: user.HomeOrganizationID}
		}
		result.AccessibleOrganizations = make(map[string]bool)
		for _, org := range s.data.Organizations {
			if org.Enabled && result.OrganizationSubtree[org.ID] {
				result.AccessibleOrganizations[org.ID] = true
			}
		}
		result.Groups = append([]Group(nil), s.data.Groups...)
		for i := range result.Groups {
			result.Groups[i] = cloneGroup(result.Groups[i])
		}
		result.VisibleBundles = map[string]bool{}
		result.AllowedBundles = map[string]bool{}
		membership, _ := s.organizationAssignmentLocked(userID)
		membership.GroupIDs = user.OrganizationGroupIDs
		for _, item := range s.data.OrganizationBundles {
			if item.OrganizationID == user.OrganizationID && item.Enabled {
				result.AllowedBundles[item.BundleID] = true
			}
			if s.organizationBundleAudienceAllowsLocked(item, user, membership, user.Role == "admin") {
				result.VisibleBundles[item.BundleID] = true
			}
		}
		result.BundleVisible = bundleID == "" || result.VisibleBundles[bundleID]
		return result
	}
	return AuthorizationSnapshot{}
}

// FileAuthorizationSnapshot binds identity, the file revision and inherited
// grants to one verified state. Historical event records are intentionally
// used only by the internal event visibility path, never ordinary file I/O.
func (s *Store) FileAuthorizationSnapshot(ctx context.Context, userID, orgID string, item FileRecord, historical bool) (AuthorizationSnapshot, []FileRecord, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return AuthorizationSnapshot{}, nil, err
	}
	defer s.mu.RUnlock()
	authority := s.authorizationSnapshotLocked(userID, orgID, "")
	if !authority.Found {
		return authority, nil, nil
	}
	if !historical {
		found := false
		for _, current := range s.data.Files {
			if current.ID == item.ID {
				if current.Path != item.Path || current.Version != item.Version || !current.UpdatedAt.Equal(item.UpdatedAt) {
					return authority, nil, nil
				}
				item = current
				found = true
				break
			}
		}
		if !found {
			return authority, nil, nil
		}
	}
	chain := []FileRecord{cloneFileRecord(item)}
	cursor := item.ParentPath
	seen := map[string]bool{}
	for depth := 0; depth < 128 && cursor != "" && !seen[cursor]; depth++ {
		seen[cursor] = true
		found := false
		for _, parent := range s.data.Files {
			if parent.Path == cursor && parent.Kind == FileKindFolder && parent.OrganizationID == item.OrganizationID && parent.OwnerID == item.OwnerID && parent.Scope == item.Scope {
				chain = append(chain, cloneFileRecord(parent))
				cursor = parent.ParentPath
				found = true
				break
			}
		}
		if !found {
			break
		}
	}
	return authority, chain, nil
}
