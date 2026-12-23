package server

import (
	"nelvi/internal/authz"

	"context"
	"errors"
	"math"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
	"strings"
)

func (s *Server) personalQuotaSummary(ctx context.Context, user store.PublicUser) (QuotaSummaryView, error) {
	limit, storageReadErr1 := s.store.StorageQuota(ctx, "user", user.ID)
	if storageReadErr1 != nil {
		return QuotaSummaryView{}, storageReadErr1
	}

	if limit == 0 {
		limit = s.cfg.FilesUserQuotaBytes
	}
	used, storageReadErr2 := s.store.StorageUsage(ctx, "user", user.ID)
	if storageReadErr2 != nil {
		return QuotaSummaryView{}, storageReadErr2
	}

	available := max(int64(0), limit-used)
	orgs := make([]QuotaOrganizationView, 0)
	ancestors, err := s.store.QuotaAncestors(ctx, user.OrganizationID)
	if err != nil {
		return QuotaSummaryView{}, err
	}
	for _, o := range ancestors {
		// Effective remaining space includes even hidden ancestor ceilings.
		orgLimit, storageReadErr3 := s.store.StorageQuota(ctx, "organization", o.ID)
		if storageReadErr3 != nil {
			return QuotaSummaryView{}, storageReadErr3
		}

		if orgLimit > 0 {
			storageRead4, storageReadErr4 := s.store.StorageUsage(ctx, "organization", o.ID)
			if storageReadErr4 != nil {
				return QuotaSummaryView{}, storageReadErr4
			}
			available = min(available, max(int64(0), orgLimit-storageRead4))
		}
		// Never reveal a parent tenant's aggregate usage to a child tenant.
		var orgCondition1 bool
		var orgReadErr1 error
		orgCondition1, orgReadErr1 = s.organizationScopeAllowed(ctx, user, o.ID)
		if orgReadErr1 != nil {
			return QuotaSummaryView{}, orgReadErr1
		}
		orgCondition1 = !orgCondition1
		if orgCondition1 {
			continue
		}
		quota, storageReadErr5 := s.store.StorageQuota(ctx, "organization", o.ID)
		if storageReadErr5 != nil {
			return QuotaSummaryView{}, storageReadErr5
		}

		storageRead6, storageReadErr6 := s.store.StorageUsage(ctx, "organization", o.ID)
		if storageReadErr6 != nil {
			return QuotaSummaryView{}, storageReadErr6
		}
		orgs = append(orgs, QuotaOrganizationView{ID: o.ID, Name: o.Name, UsedBytes: storageRead6, LimitBytes: quota})
	}
	return QuotaSummaryView{UsedBytes: used, LimitBytes: limit, AvailableBytes: available, Organizations: orgs, CountsVersions: true, SharedChargedToOwner: true}, nil
}

func (s *Server) dispatchStorageQuotas(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	r := rc.request
	if result, handled := s.dispatchStorageManagement(rc, user); handled {
		return result, true
	}
	switch r.Method {
	case "files.quota":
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
		summary, err := s.personalQuotaSummary(rc.Context, user)
		if err != nil {
			return immediate(stateFailure(r.ID, err)), true
		}
		return immediate(protocol.OK(r.ID, summary)), true
	case "organizations.storage.list":
		var in struct {
			OrganizationID string `json:"organizationId"`
		}
		if err := decode(r.Params, &in); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		orgID, denied := s.organizationTarget(rc.Context, user, in.OrganizationID, false)
		if denied != nil {
			return immediate(*withRequestID(denied, r.ID)), true
		}
		authority, err := s.store.AuthorizationSnapshot(rc.Context, user.ID, orgID, "")
		if err != nil {
			return immediate(stateFailure(r.ID, err)), true
		}
		if !authority.Found {
			return immediate(permissionDenied(r.ID, "nelvi.organizations.read")), true
		}
		user = authority.User
		// Current organization and its descendant only, never sibling/parent data.
		items := []OrganizationStorageView{}
		organizations, readErr := s.store.ListOrganizations(rc.Context)
		if readErr != nil {
			return immediate(stateFailure(r.ID, readErr)), true
		}
		for _, o := range organizations {
			inTree := authority.ActiveOrganizationSubtree[o.ID]
			if !inTree {
				continue
			}
			homeTree := authority.OrganizationSubtree[o.ID]
			storageRead1, storageReadErr1 := s.store.StorageUsage(rc.Context, "organization", o.ID)
			if storageReadErr1 != nil {
				return immediate(stateFailure(r.ID, storageReadErr1)), true
			}
			storageRead2, storageReadErr2 := s.store.StorageQuota(rc.Context, "organization", o.ID)
			if storageReadErr2 != nil {
				return immediate(stateFailure(r.ID, storageReadErr2)), true
			}
			items = append(items, OrganizationStorageView{ID: o.ID, Name: o.Name, ParentOrganizationID: o.ParentOrganizationID, UsedBytes: storageRead1, LimitBytes: storageRead2, CanManage: platformRootAdmin(user) || (user.OrganizationRole == "admin" && o.ID != user.HomeOrganizationID && homeTree)})
		}
		users := []UserStorageView{}
		if organizationAdmin(user) {
			assignments, readErr := s.store.ListOrganizationAssignments(rc.Context, orgID)
			if readErr != nil {
				return immediate(stateFailure(r.ID, readErr)), true
			}
			for _, a := range assignments {
				u, ok, identityErr := s.userByIDAny(rc.Context, a.UserID)
				if identityErr != nil {
					return immediate(stateFailure(r.ID, identityErr)), true
				}
				if !ok {
					continue
				}
				limit, storageReadErr3 := s.store.StorageQuota(rc.Context, "user", a.UserID)
				if storageReadErr3 != nil {
					return immediate(stateFailure(r.ID, storageReadErr3)), true
				}

				effective := limit
				if effective == 0 {
					effective = s.cfg.FilesUserQuotaBytes
				}
				storageRead4, storageReadErr4 := s.store.StorageUsage(rc.Context, "user", u.ID)
				if storageReadErr4 != nil {
					return immediate(stateFailure(r.ID, storageReadErr4)), true
				}
				users = append(users, UserStorageView{ID: u.ID, Username: u.Username, LimitBytes: limit, EffectiveLimitBytes: effective, UsedBytes: storageRead4})
			}
		}
		return immediate(protocol.OK(r.ID, OrganizationStorageListView{OrganizationID: orgID, Items: items, Users: users, DefaultUserLimitBytes: s.cfg.FilesUserQuotaBytes, QuotaAccounting: "logical-retained-versions", SharedBilling: "owner"})), true
	case "organizations.storage.set":
		permissionAuthority2, permissionAuthorityErr2 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr2 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr2)), true
		}
		if !permissionAuthority2.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority2.User
		if !organizationAdmin(user) || !authz.DecideSnapshot(permissionAuthority2, "nelvi.organizations.manage").Allowed {
			return immediate(permissionDenied(r.ID, "nelvi.organizations.manage")), true
		}
		var in struct {
			Kind       string `json:"kind"`
			ID         string `json:"id"`
			LimitBytes int64  `json:"limitBytes"`
			LimitGiB   *int64 `json:"limitGiB"`
		}
		if err := decode(r.Params, &in); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		if in.LimitGiB != nil {
			if *in.LimitGiB < 0 || *in.LimitGiB > math.MaxInt64/(1<<30) {
				return immediate(protocol.FailWith(r.ID, protocol.Error{Code: "STORAGE_QUOTA_INVALID", Message: "Kontingent außerhalb des Wertebereichs.", Category: "validation"})), true
			}
			in.LimitBytes = *in.LimitGiB * (1 << 30)
		}
		in.Kind = strings.TrimSpace(in.Kind)
		in.ID = strings.TrimSpace(in.ID)
		if in.LimitBytes < 0 || in.ID == "" {
			return immediate(protocol.FailWith(r.ID, protocol.Error{Code: "STORAGE_QUOTA_INVALID", Message: "Ungültiges Kontingent.", Category: "validation"})), true
		}
		switch in.Kind {
		case "organization":
			inTree := permissionAuthority2.OrganizationSubtree[in.ID]
			if !platformRootAdmin(user) && (in.ID == user.HomeOrganizationID || !inTree) {
				return immediate(permissionDenied(r.ID, "nelvi.organizations.manage")), true
			}
			_, ok, err := s.store.OrganizationByID(rc.Context, in.ID)
			if err != nil {
				return immediate(stateFailure(r.ID, err)), true
			}
			if !ok {
				return immediate(notFound(r.ID, "ORGANIZATION_NOT_FOUND", "Organisation wurde nicht gefunden")), true
			}
		case "user":
			assignment, ok, assignmentErr := s.store.OrganizationAssignment(rc.Context, in.ID)
			if assignmentErr != nil {
				return immediate(stateFailure(r.ID, assignmentErr)), true
			}
			if !ok || !assignment.Enabled {
				return immediate(permissionDenied(r.ID, "nelvi.organizations.manage")), true
			}
			inTree := permissionAuthority2.OrganizationSubtree[assignment.OrganizationID]
			if !platformRootAdmin(user) && !inTree {
				return immediate(permissionDenied(r.ID, "nelvi.organizations.manage")), true
			}
		default:
			return immediate(protocol.FailWith(r.ID, protocol.Error{Code: "STORAGE_QUOTA_INVALID", Message: "Ungültiger Kontingenttyp.", Category: "validation"})), true
		}
		if err := s.store.SetStorageQuota(rc.Context, in.Kind, in.ID, in.LimitBytes); err != nil {
			if response, ok := persistenceResponse(r.ID, err); ok {
				return immediate(response), true
			}
			code := "STORAGE_QUOTA_INVALID"
			if errors.Is(err, store.ErrStorageQuota) {
				code = "STORAGE_QUOTA_EXCEEDED"
			}
			return immediate(failureResponse(r.ID, protocol.Error{Code: code, Message: err.Error(), Category: "validation"}, err)), true
		}
		return immediate(protocol.OK(r.ID, map[string]any{"kind": in.Kind, "id": in.ID, "limitBytes": in.LimitBytes})), true
	}
	return dispatchResult{}, false
}
