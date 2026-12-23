package server

import (
	"context"
	"strings"

	"nelvi/internal/store"
)

// A storage group is a virtual directory containing source roots; it does not
// pool physical capacity or move provider-owned file contents.
func (s *Server) accessibleStorageGroups(ctx context.Context, user store.PublicUser) ([]store.StorageGroup, error) {
	org := user.OrganizationID
	if org == "" || !user.Enabled {
		return nil, nil
	}
	memberGroups := map[string]bool{}
	for _, id := range append(append(append([]string{}, user.GroupIDs...), user.GlobalGroupIDs...), user.OrganizationGroupIDs...) {
		memberGroups[id] = true
	}
	authorized := map[string]bool{}
	storageRead1, storageReadErr1 := s.store.StorageAssignments(ctx, org)
	if storageReadErr1 != nil {
		return nil, storageReadErr1
	}
	for _, a := range storageRead1 {
		if a.TargetKind != "group" || !(a.PrincipalKind == "organization" && a.PrincipalID == org || a.PrincipalKind == "user" && a.PrincipalID == user.ID || a.PrincipalKind == "group" && memberGroups[a.PrincipalID]) {
			continue
		}
		authorized[a.TargetID] = true
	}
	groups := []store.StorageGroup{}
	storageRead2, storageReadErr2 := s.store.StorageGroups(ctx, org)
	if storageReadErr2 != nil {
		return nil, storageReadErr2
	}
	for _, g := range storageRead2 {
		if authorized[g.ID] {
			groups = append(groups, g)
		}
	}
	return groups, nil
}
func (s *Server) accessibleStorageGroupRows(ctx context.Context, user store.PublicUser) ([]map[string]any, error) {
	out := []map[string]any{}
	storageRead1, storageReadErr1 := s.accessibleStorageGroups(ctx, user)
	if storageReadErr1 != nil {
		return nil, storageReadErr1
	}
	for _, g := range storageRead1 {
		out = append(out, map[string]any{"id": g.ID, "name": g.Name, "provider": "group", "available": true, "status": "Speichergruppe", "readOnly": true})
	}
	return out, nil
}
func (s *Server) storageGroupChildren(ctx context.Context, user store.PublicUser, id string) ([]FileView, bool, error) {
	group := store.StorageGroup{}
	found := false
	storageRead1, storageReadErr1 := s.accessibleStorageGroups(ctx, user)
	if storageReadErr1 != nil {
		return nil, false, storageReadErr1
	}
	for _, candidate := range storageRead1 {
		if candidate.ID == id {
			group = candidate
			found = true
			break
		}
	}
	if !found {
		return nil, false, nil
	}
	available := map[string]store.StorageSource{}
	groupIDs := append(append([]string{}, user.GroupIDs...), user.GlobalGroupIDs...)
	groupIDs = append(groupIDs, user.OrganizationGroupIDs...)
	storageRead2, storageReadErr2 := s.store.AccessibleStorage(ctx, user.OrganizationID, user.ID, groupIDs)
	if storageReadErr2 != nil {
		return nil, false, storageReadErr2
	}
	for _, source := range storageRead2 {
		available[source.ID] = source
	}
	result := []FileView{}
	for _, sourceID := range group.SourceIDs {
		src, ok := available[sourceID]
		if !ok || !supportedRemoteProvider(src.Provider) {
			continue
		}
		ready, readOnly, noMutation := supportedRemoteProvider(src.Provider), src.ReadOnly, false
		result = append(result, FileView{ID: "storage-source:" + src.ID, StorageSourceID: src.ID, Name: src.Name, Kind: "folder", Scope: "storage-group", SourceID: id, Path: "/" + src.Name, ParentPath: "/", Provider: src.Provider, ReadOnly: &readOnly, Available: &ready, Status: map[bool]string{true: "Adapter bereit", false: "Adapter fehlt"}[ready], CanDelete: noMutation, CanMove: noMutation})
	}
	return result, true, nil
}
func isStorageGroupScope(scope string) bool {
	return strings.EqualFold(strings.TrimSpace(scope), "storage-group")
}
