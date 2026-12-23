package server

import (
	"nelvi/internal/authz"

	"context"
	"errors"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
	"strings"
	"time"
)

// Storage management deliberately uses the existing Store state, quota logic,
// organization/session authorization, and Files data-plane; no second filesystem.
func (s *Server) dispatchStorageManagement(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	r := rc.request
	if !strings.HasPrefix(r.Method, "storage.") {
		return dispatchResult{}, false
	}
	const managePermission = "nelvi.organizations.manage"
	const readPermission = "nelvi.organizations.read"
	orgID := user.OrganizationID
	if orgID == "" {
		return immediate(permissionDenied(r.ID, readPermission)), true
	}
	if r.Method == "storage.accessible.list" {
		permissionAuthority1, permissionAuthorityErr1 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr1 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr1)), true
		}
		if !permissionAuthority1.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority1.User
		if !authz.DecideSnapshot(permissionAuthority1, "nelvi.files.use").Allowed && !authz.DecideSnapshot(permissionAuthority1, "nelvi.files.manage").Allowed {
			return immediate(permissionDenied(r.ID, "nelvi.files.use")), true
		}
		// Never accept a requested user ID or organization ID from the caller.
		groupIDs := append(append([]string(nil), user.OrganizationGroupIDs...), user.GlobalGroupIDs...)
		groupIDs = append(groupIDs, user.GroupIDs...)
		accessible, storageReadErr1 := s.store.AccessibleStorage(rc.Context, orgID, user.ID, groupIDs)
		if storageReadErr1 != nil {
			return immediate(stateFailure(r.ID, storageReadErr1)), true
		}

		items, storageReadErr2 := s.accessibleStorageGroupRows(rc.Context, user)
		if storageReadErr2 != nil {
			return immediate(stateFailure(r.ID, storageReadErr2)), true
		}

		for _, x := range accessible {
			items = append(items, map[string]any{"id": x.ID, "name": x.Name, "provider": x.Provider, "readOnly": x.ReadOnly, "available": supportedRemoteProvider(x.Provider), "status": map[bool]string{true: "adapter-ready", false: "adapter-not-ready"}[supportedRemoteProvider(x.Provider)]})
		}
		quota, readErr := s.personalQuotaSummary(rc.Context, user)
		if readErr != nil {
			return immediate(stateFailure(r.ID, readErr)), true
		}
		storageRead3, storageReadErr3 := s.store.StoragePrimary(rc.Context, orgID, user.ID)
		if storageReadErr3 != nil {
			return immediate(stateFailure(r.ID, storageReadErr3)), true
		}
		return immediate(protocol.OK(r.ID, map[string]any{"items": items, "primary": storageRead3, "quota": quota})), true
	}
	var orgCondition1 bool
	var orgReadErr1 error
	orgCondition1, orgReadErr1 = s.organizationScopeAllowed(rc.Context, user, orgID)
	if orgReadErr1 != nil {
		return immediate(stateFailure(r.ID, orgReadErr1)), true
	}
	orgCondition1 = !orgCondition1
	if !orgCondition1 {
		permissionAuthority2, permissionAuthorityErr2 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr2 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr2)), true
		}
		if !permissionAuthority2.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority2.User
		orgCondition1 = !authz.DecideSnapshot(permissionAuthority2, readPermission).Allowed
	}
	if orgCondition1 {
		return immediate(permissionDenied(r.ID, readPermission)), true
	}
	switch r.Method {
	case "storage.sources.list":
		if !organizationAdmin(user) {
			return immediate(permissionDenied(r.ID, managePermission)), true
		}
		items, storageReadErr4 := s.store.StorageSources(rc.Context, orgID)
		if storageReadErr4 != nil {
			return immediate(stateFailure(r.ID, storageReadErr4)), true
		}

		// Integration status is explicit: no disabled/unsupported provider is
		// advertised to clients as a working remote filesystem.
		result := make([]StorageSourceView, 0, len(items))
		for _, v := range items {
			available := v.Provider == "internal" || supportedRemoteProvider(v.Provider)
			result = append(result, StorageSourceView{ID: v.ID, OrganizationID: v.OrganizationID, Name: v.Name, Provider: v.Provider, Endpoint: v.Endpoint, Root: v.Root, CredentialSecretID: v.CredentialSecretID, ReadOnly: v.ReadOnly, Enabled: v.Enabled, Available: available, Status: map[bool]string{true: "Adapter vorhanden (nicht geprüft)", false: "Adapter fehlt"}[available], CanRemove: v.ID != store.InternalStorageSourceID})
		}
		return immediate(protocol.OK(r.ID, StorageSourceListView{Items: result})), true
	case "storage.sources.groupable":
		if !organizationAdmin(user) {
			return immediate(permissionDenied(r.ID, managePermission)), true
		}
		sources, storageReadErr5 := s.store.StorageSources(rc.Context, orgID)
		if storageReadErr5 != nil {
			return immediate(stateFailure(r.ID, storageReadErr5)), true
		}

		items := []GroupableSourceView{}
		for _, v := range sources {
			if v.ID != store.InternalStorageSourceID && v.Enabled {
				items = append(items, GroupableSourceView{ID: v.ID, Name: v.Name})
			}
		}
		return immediate(protocol.OK(r.ID, GroupableSourceListView{Items: items})), true
	case "storage.groups.list":
		if !organizationAdmin(user) {
			return immediate(permissionDenied(r.ID, managePermission)), true
		}
		groups, storageReadErr6 := s.store.StorageGroups(rc.Context, orgID)
		if storageReadErr6 != nil {
			return immediate(stateFailure(r.ID, storageReadErr6)), true
		}

		sourceNames := map[string]string{}
		storageRead7, storageReadErr7 := s.store.StorageSources(rc.Context, orgID)
		if storageReadErr7 != nil {
			return immediate(stateFailure(r.ID, storageReadErr7)), true
		}
		for _, src := range storageRead7 {
			sourceNames[src.ID] = src.Name
		}
		rows := make([]StorageGroupView, 0, len(groups))
		for _, g := range groups {
			names := make([]string, 0, len(g.SourceIDs))
			for _, id := range g.SourceIDs {
				names = append(names, sourceNames[id])
			}
			rows = append(rows, StorageGroupView{ID: g.ID, Name: g.Name, SourceIDs: g.SourceIDs, SourceNames: strings.Join(names, ", "), SourceCount: len(g.SourceIDs)})
		}
		return immediate(protocol.OK(r.ID, StorageGroupListView{Items: rows})), true
	case "storage.assignments.list":
		if !organizationAdmin(user) {
			return immediate(permissionDenied(r.ID, managePermission)), true
		}
		principals, targets, storageReadErr8 := s.store.StorageSelectionOptions(rc.Context, orgID)
		if storageReadErr8 != nil {
			return immediate(stateFailure(r.ID, storageReadErr8)), true
		}

		labels := map[string]string{}
		for _, v := range append(principals, targets...) {
			labels[v.ID] = v.Name
		}
		rows := []StorageAssignmentView{}
		storageRead9, storageReadErr9 := s.store.StorageAssignments(rc.Context, orgID)
		if storageReadErr9 != nil {
			return immediate(stateFailure(r.ID, storageReadErr9)), true
		}
		for _, a := range storageRead9 {
			rows = append(rows, StorageAssignmentView{ID: a.ID, PrincipalName: labels[a.PrincipalID], TargetName: labels[a.TargetID], Mode: a.Mode})
		}
		return immediate(protocol.OK(r.ID, StorageAssignmentListView{Items: rows})), true
	case "storage.assignments.options":
		if !organizationAdmin(user) {
			return immediate(permissionDenied(r.ID, managePermission)), true
		}
		principals, targets, storageReadErr10 := s.store.StorageSelectionOptions(rc.Context, orgID)
		if storageReadErr10 != nil {
			return immediate(stateFailure(r.ID, storageReadErr10)), true
		}

		return immediate(protocol.OK(r.ID, map[string]any{"principals": principals, "targets": targets})), true
	case "storage.primary.list":
		if !organizationAdmin(user) {
			return immediate(permissionDenied(r.ID, managePermission)), true
		}
		members, readErr := s.store.ListOrganizationAssignments(rc.Context, orgID)
		if readErr != nil {
			return immediate(stateFailure(r.ID, readErr)), true
		}
		principals, _, storageReadErr11 := s.store.StorageSelectionOptions(rc.Context, orgID)
		if storageReadErr11 != nil {
			return immediate(stateFailure(r.ID, storageReadErr11)), true
		}

		labels := map[string]string{}
		for _, p := range principals {
			labels[p.ID] = p.Name
		}
		items := make([]PrimaryStorageView, 0, len(members))
		for _, assignment := range members {
			if !assignment.Enabled {
				continue
			}
			p, storageReadErr12 := s.store.StoragePrimary(rc.Context, orgID, assignment.UserID)
			if storageReadErr12 != nil {
				return immediate(stateFailure(r.ID, storageReadErr12)), true
			}

			limit, storageReadErr13 := s.store.StorageQuota(rc.Context, "user", assignment.UserID)
			if storageReadErr13 != nil {
				return immediate(stateFailure(r.ID, storageReadErr13)), true
			}

			if limit == 0 {
				limit = s.cfg.FilesUserQuotaBytes
			}
			storageRead14, storageReadErr14 := s.store.StorageUsage(rc.Context, "user", assignment.UserID)
			if storageReadErr14 != nil {
				return immediate(stateFailure(r.ID, storageReadErr14)), true
			}
			items = append(items, PrimaryStorageView{UserID: assignment.UserID, UserName: labels[assignment.UserID], SourceID: p.SourceID, SourceName: "Nelvi Home", LimitBytes: limit, UsedBytes: storageRead14})
		}
		return immediate(protocol.OK(r.ID, PrimaryStorageListView{Items: items})), true
	}
	permissionAuthority3, permissionAuthorityErr3 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
	if permissionAuthorityErr3 != nil {
		return immediate(stateFailure(rc.request.ID, permissionAuthorityErr3)), true
	}
	if !permissionAuthority3.Found {
		return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
	}
	user = permissionAuthority3.User
	if !organizationAdmin(user) || !authz.DecideSnapshot(permissionAuthority3, managePermission).Allowed {
		return immediate(permissionDenied(r.ID, managePermission)), true
	}
	switch r.Method {
	case "storage.sources.save":
		var in store.StorageSource
		if err := decode(r.Params, &in); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		if in.OrganizationID != "" && in.OrganizationID != orgID {
			return immediate(permissionDenied(r.ID, managePermission)), true
		}
		in.OrganizationID = orgID
		if in.ID == "" {
			in.Enabled = true
		}
		if x, err := s.store.UpsertStorageSource(rc.Context, in); err == nil {
			return immediate(protocol.OK(r.ID, x)), true
		} else {
			return immediate(storageManagementError(r.ID, err)), true
		}
	case "storage.sources.test":
		var in struct {
			ID string `json:"id"`
		}
		if err := decode(r.Params, &in); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		var source store.StorageSource
		ok := false
		storageRead15, storageReadErr15 := s.store.StorageSources(rc.Context, orgID)
		if storageReadErr15 != nil {
			return immediate(stateFailure(r.ID, storageReadErr15)), true
		}
		for _, candidate := range storageRead15 {
			if candidate.ID == in.ID && candidate.ID != store.InternalStorageSourceID {
				source, ok = candidate, true
				break
			}
		}
		if !ok {
			return immediate(storageManagementError(r.ID, store.ErrStorageManagement)), true
		}
		backend, err := s.remoteAdapter(rc.Context, source, user.ID)
		if err == nil {
			ctx, cancel := context.WithTimeout(rc.Context, 10*time.Second)
			defer cancel()
			err = backend.Probe(ctx)
		}
		if err != nil {
			return immediate(remoteFailure(r.ID, err)), true
		}
		return immediate(protocol.OK(r.ID, map[string]any{"connected": true, "sourceId": source.ID})), true
	case "storage.sources.delete":
		var in struct {
			ID string `json:"id"`
		}
		if err := decode(r.Params, &in); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		if err := s.store.DeleteStorageSource(rc.Context, orgID, in.ID); err != nil {
			return immediate(storageManagementError(r.ID, err)), true
		}
		return immediate(protocol.OK(r.ID, map[string]any{"deleted": true})), true
	case "storage.groups.save":
		var in store.StorageGroup
		if err := decode(r.Params, &in); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		if in.OrganizationID != "" && in.OrganizationID != orgID {
			return immediate(permissionDenied(r.ID, managePermission)), true
		}
		in.OrganizationID = orgID
		if x, err := s.store.UpsertStorageGroup(rc.Context, in); err == nil {
			return immediate(protocol.OK(r.ID, x)), true
		} else {
			return immediate(storageManagementError(r.ID, err)), true
		}
	case "storage.groups.delete":
		var in struct {
			ID string `json:"id"`
		}
		if err := decode(r.Params, &in); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		if err := s.store.DeleteStorageGroup(rc.Context, orgID, in.ID); err != nil {
			return immediate(storageManagementError(r.ID, err)), true
		}
		return immediate(protocol.OK(r.ID, map[string]any{"deleted": true})), true
	case "storage.groups.source.add", "storage.groups.source.remove":
		var in struct {
			GroupID  string `json:"groupId"`
			SourceID string `json:"sourceId"`
		}
		if err := decode(r.Params, &in); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		if err := s.store.ChangeStorageGroupSource(rc.Context, orgID, in.GroupID, in.SourceID, r.Method == "storage.groups.source.add"); err != nil {
			return immediate(storageManagementError(r.ID, err)), true
		}
		return immediate(protocol.OK(r.ID, map[string]any{"updated": true})), true
	case "storage.assignments.create":
		var in store.StorageAssignment
		if err := decode(r.Params, &in); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		if in.OrganizationID != "" && in.OrganizationID != orgID {
			return immediate(permissionDenied(r.ID, managePermission)), true
		}
		in.OrganizationID = orgID
		principalKind, targetKind, err := s.store.ResolveStorageSelection(rc.Context, orgID, in.PrincipalID, in.TargetID)
		if err != nil {
			return immediate(storageManagementError(r.ID, err)), true
		}
		if in.PrincipalKind != "" && in.PrincipalKind != principalKind || in.TargetKind != "" && in.TargetKind != targetKind {
			return immediate(permissionDenied(r.ID, managePermission)), true
		}
		in.PrincipalKind = principalKind
		in.TargetKind = targetKind
		if a, err := s.store.AssignStorage(rc.Context, in); err == nil {
			return immediate(protocol.OK(r.ID, a)), true
		} else {
			return immediate(storageManagementError(r.ID, err)), true
		}
	case "storage.assignments.revoke":
		var in struct {
			ID string `json:"id"`
		}
		if err := decode(r.Params, &in); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		if err := s.store.RevokeStorageAssignment(rc.Context, orgID, in.ID); err != nil {
			return immediate(storageManagementError(r.ID, err)), true
		}
		return immediate(protocol.OK(r.ID, map[string]any{"revoked": true})), true
	case "storage.primary.set":
		var in struct {
			UserID   string `json:"userId"`
			SourceID string `json:"sourceId"`
		}
		if err := decode(r.Params, &in); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		if err := s.store.SetPrimaryStorage(rc.Context, orgID, in.UserID, in.SourceID); err != nil {
			return immediate(storageManagementError(r.ID, err)), true
		}
		return immediate(protocol.OK(r.ID, map[string]any{"userId": in.UserID, "sourceId": in.SourceID})), true
	}
	return dispatchResult{}, false
}
func storageManagementError(id string, err error) protocol.Response {
	if response, ok := persistenceResponse(id, err); ok {
		return response
	}
	code := "STORAGE_INVALID"
	if errors.Is(err, store.ErrStorageQuota) {
		code = "STORAGE_QUOTA_EXCEEDED"
	}
	return failureResponse(id, protocol.Error{Code: code, Message: err.Error(), Category: "validation", Retryable: false}, err)
}
