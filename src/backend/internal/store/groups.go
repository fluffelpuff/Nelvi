package store

import (
	"context"
	"errors"
	"sort"
	"strings"
)

func (s *Store) ListGroups(ctx context.Context) ([]Group, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	result := []Group{}
	for _, g := range s.data.Groups {
		result = append(result, cloneGroup(g))
	}
	sort.Slice(result, func(i, j int) bool { return strings.ToLower(result[i].Name) < strings.ToLower(result[j].Name) })
	return result, nil
}

func (s *Store) CreateGroup(ctx context.Context, name, description string, permissions []string, memberGroupIDs ...[]string) (Group, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return Group{}, lockErr
	}
	defer s.mu.Unlock()
	name = strings.TrimSpace(name)
	if name == "" {
		return Group{}, errors.New("Gruppenname ist erforderlich")
	}
	if len(name) > 120 {
		return Group{}, errors.New("Gruppenname ist zu lang")
	}
	for _, group := range s.data.Groups {
		if strings.EqualFold(group.Name, name) {
			return Group{}, errors.New("Gruppenname ist bereits vergeben")
		}
	}
	before := cloneState(s.data)
	timestamp := now()
	group := Group{ID: "grp-" + randomID(), OrganizationID: DefaultOrganizationID, Name: name, Description: strings.TrimSpace(description), Permissions: normalizePermissions(permissions), CreatedAt: timestamp, UpdatedAt: timestamp}
	if len(memberGroupIDs) > 0 {
		members, err := s.memberGroupsLocked(group, memberGroupIDs[0])
		if err != nil {
			return Group{}, err
		}
		group.MemberGroupIDs = members
	}
	s.data.Groups = append(s.data.Groups, group)
	if err := s.persistMutationLocked(before); err != nil {
		return Group{}, err
	}
	return cloneGroup(group), nil
}

func (s *Store) UpdateGroup(ctx context.Context, id, name, description string, permissions []string, memberGroupIDs ...[]string) (Group, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return Group{}, lockErr
	}
	defer s.mu.Unlock()
	name = strings.TrimSpace(name)
	if name == "" {
		return Group{}, errors.New("Gruppenname ist erforderlich")
	}
	for i := range s.data.Groups {
		group := &s.data.Groups[i]
		if group.ID != id || groupScope(*group) != DefaultOrganizationID {
			continue
		}
		for _, other := range s.data.Groups {
			if other.ID != id && strings.EqualFold(other.Name, name) {
				return Group{}, errors.New("Gruppenname ist bereits vergeben")
			}
		}
		var members []string
		if len(memberGroupIDs) > 0 && memberGroupIDs[0] != nil {
			var err error
			members, err = s.memberGroupsLocked(*group, memberGroupIDs[0])
			if err != nil {
				return Group{}, err
			}
		}
		before := cloneState(s.data)
		if members != nil {
			group.MemberGroupIDs = members
		}
		group.Name = name
		group.Description = strings.TrimSpace(description)
		if group.ID == "nelvi-administrators" {
			group.Permissions = []string{"*"}
		} else {
			group.Permissions = normalizePermissions(permissions)
		}
		group.UpdatedAt = now()
		if err := s.persistMutationLocked(before); err != nil {
			return Group{}, err
		}
		return cloneGroup(*group), nil
	}
	return Group{}, errors.New("Gruppe wurde nicht gefunden")
}

func (s *Store) DeleteGroup(ctx context.Context, id string) error {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	if id == "nelvi-administrators" || id == "nelvi-users" {
		return errors.New("Nelvi-Systemgruppen können nicht gelöscht werden")
	}
	before := cloneState(s.data)
	found := false
	for i, group := range s.data.Groups {
		if group.ID == id && groupScope(group) == DefaultOrganizationID {
			s.data.Groups = append(s.data.Groups[:i], s.data.Groups[i+1:]...)
			found = true
			break
		}
	}
	if !found {
		return errors.New("Gruppe wurde nicht gefunden")
	}
	s.removeGroupReferencesLocked(id)
	return s.persistMutationLocked(before)
}

func (s *Store) EffectivePermissions(ctx context.Context, userID string) ([]string, error) {
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return nil, lockErr
	}
	defer s.mu.RUnlock()
	var user *User
	for i := range s.data.Users {
		if s.data.Users[i].ID == userID {
			user = &s.data.Users[i]
			break
		}
	}
	if user == nil || !user.Enabled {
		return nil, nil
	}
	effective := s.effectivePublicUserLocked(*user)
	if effective.Role == "admin" {
		return []string{"*"}, nil
	}
	groupSet := map[string]bool{}
	for _, id := range effective.GlobalGroupIDs {
		groupSet[id] = true
	}
	permissions := map[string]bool{}
	for _, group := range s.data.Groups {
		if !groupSet[group.ID] {
			continue
		}
		for _, permission := range group.Permissions {
			if permission != "" && permission != "*" {
				permissions[permission] = true
			}
		}
	}
	result := make([]string, 0, len(permissions))
	for permission := range permissions {
		result = append(result, permission)
	}
	sort.Strings(result)
	return result, nil
}

func normalizePermissions(values []string) []string {
	seen := map[string]bool{}
	result := []string{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" && !seen[value] && value != "*" {
			seen[value] = true
			result = append(result, value)
		}
	}
	sort.Strings(result)
	return result
}
