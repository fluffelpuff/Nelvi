package store

import (
	"errors"
	"sort"
	"strings"
)

func groupScope(g Group) string {
	if g.OrganizationID == "" {
		return DefaultOrganizationID
	}
	return g.OrganizationID
}

func cloneGroup(g Group) Group {
	g.Permissions = append([]string(nil), g.Permissions...)
	g.MemberGroupIDs = append([]string{}, g.MemberGroupIDs...)
	return g
}

// Resolve the transitive parent closure of direct memberships. A group includes
// its member groups: a member of a child belongs to all its parents. System
// groups are never organization grants. Invalid cross-scope edges are ignored.
// A visited set bounds traversal even if imported data contains a cycle.
func EffectiveGroupIDs(groups []Group, direct []string, scope string, global bool) []string {
	eligible := make(map[string]bool, len(groups))
	for _, g := range groups {
		if groupScope(g) == scope && (global || (g.ID != "nelvi-administrators" && g.ID != "nelvi-users")) {
			eligible[g.ID] = true
		}
	}
	parents := make(map[string][]string)
	for _, g := range groups {
		if !eligible[g.ID] {
			continue
		}
		for _, child := range g.MemberGroupIDs {
			if eligible[child] && child != "nelvi-administrators" && child != "nelvi-users" {
				parents[child] = append(parents[child], g.ID)
			}
		}
	}
	seen := map[string]bool{}
	queue := []string{}
	add := func(id string) {
		id = strings.TrimSpace(id)
		if eligible[id] && !seen[id] {
			seen[id] = true
			queue = append(queue, id)
		}
	}
	for _, id := range direct {
		add(id)
	}
	for i := 0; i < len(queue); i++ {
		for _, p := range parents[queue[i]] {
			add(p)
		}
	}
	sort.Strings(queue)
	return queue
}

func (s *Store) effectivePublicUserLocked(base User) PublicUser {
	out := public(base)
	out.GlobalGroupIDs = EffectiveGroupIDs(s.data.Groups, base.GroupIDs, DefaultOrganizationID, true)
	// Only humans may acquire the technical administrator role by inheritance.
	// Persisted user role and direct assignments remain unchanged.
	if out.Enabled && out.Kind == PrincipalHuman && containsString(out.GlobalGroupIDs, "nelvi-administrators") {
		out.AssignedRole = base.Role
		out.Role = "admin"
	}
	if out.Kind != PrincipalHuman {
		out.GlobalGroupIDs = removeString(out.GlobalGroupIDs, "nelvi-administrators")
	}
	out.GroupIDs = append([]string(nil), out.GlobalGroupIDs...)
	return out
}

// Validate the replacement against the current graph under the Store write
// guard, before any mutation. A group cannot contain itself, a system group,
// an unknown group, a different tenant, or a descendant that reaches it.
func (s *Store) memberGroupsLocked(parent Group, requested []string) ([]string, error) {
	byID := map[string]Group{}
	for _, g := range s.data.Groups {
		byID[g.ID] = g
	}
	seen := map[string]bool{}
	result := []string{}
	for _, raw := range requested {
		id := strings.TrimSpace(raw)
		child, ok := byID[id]
		if !ok || id == parent.ID || groupScope(child) != groupScope(parent) || child.ID == "nelvi-administrators" || child.ID == "nelvi-users" {
			return nil, errors.New("INVALID_GROUP_MEMBER: unknown, self, system or cross-organization group")
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		visited := map[string]bool{}
		queue := []string{id}
		for len(queue) > 0 {
			next := queue[len(queue)-1]
			queue = queue[:len(queue)-1]
			if next == parent.ID {
				return nil, errors.New("GROUP_MEMBERSHIP_CYCLE")
			}
			if visited[next] {
				continue
			}
			visited[next] = true
			g, ok := byID[next]
			if ok && groupScope(g) == groupScope(parent) {
				queue = append(queue, g.MemberGroupIDs...)
			}
		}
		result = append(result, id)
	}
	sort.Strings(result)
	return result, nil
}

func (s *Store) removeGroupReferencesLocked(id string) {
	for i := range s.data.Groups {
		g := &s.data.Groups[i]
		if containsString(g.MemberGroupIDs, id) {
			g.MemberGroupIDs = removeString(g.MemberGroupIDs, id)
			g.UpdatedAt = now()
		}
	}
	for i := range s.data.Users {
		s.data.Users[i].GroupIDs = removeString(s.data.Users[i].GroupIDs, id)
	}
	for i := range s.data.OrganizationAssignments {
		s.data.OrganizationAssignments[i].GroupIDs = removeString(s.data.OrganizationAssignments[i].GroupIDs, id)
	}
	for i := range s.data.OrganizationBundles {
		b := &s.data.OrganizationBundles[i]
		b.AllowedGroupIDs = removeString(b.AllowedGroupIDs, id)
	}
	for i := range s.data.WorkspaceDomains {
		d := &s.data.WorkspaceDomains[i]
		d.AllowedGroupIDs = removeString(d.AllowedGroupIDs, id)
	}
}

func validateGroupGraph(groups []Group) error {
	byID := map[string]Group{}
	indegree := map[string]int{}
	hasLinks := false
	for _, g := range groups {
		byID[g.ID] = g
		if len(g.MemberGroupIDs) > 0 {
			hasLinks = true
		}
		indegree[g.ID] = 0
	}
	if !hasLinks {
		return nil
	}
	for _, g := range groups {
		for _, id := range g.MemberGroupIDs {
			child, ok := byID[id]
			if !ok || id == g.ID || groupScope(child) != groupScope(g) || id == "nelvi-administrators" || id == "nelvi-users" {
				return errors.New("INVALID_GROUP_MEMBER")
			}
			indegree[id]++
		}
	}
	queue := []string{}
	for id, n := range indegree {
		if n == 0 {
			queue = append(queue, id)
		}
	}
	for i := 0; i < len(queue); i++ {
		for _, id := range byID[queue[i]].MemberGroupIDs {
			indegree[id]--
			if indegree[id] == 0 {
				queue = append(queue, id)
			}
		}
	}
	if len(queue) != len(groups) {
		return errors.New("GROUP_MEMBERSHIP_CYCLE")
	}
	return nil
}
