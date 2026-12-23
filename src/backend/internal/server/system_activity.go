package server

import (
	"context"
	"errors"
	"nelvi/internal/authz"

	"nelvi/internal/runtimeprovider"
	"nelvi/internal/store"
)

func (s *Server) systemActivitySnapshot(ctx context.Context, user store.PublicUser) (map[string]any, error) {
	authority, err := s.actorAuthority(ctx, user)
	if err != nil {
		return nil, err
	}
	if !authority.Found || !technicalAdmin(authority.User) || !authz.DecideSnapshot(authority, "nelvi.system.read").Allowed {
		return nil, errors.New("system activity authority revoked")
	}
	user = authority.User
	jobs, err := s.jobs.ListForOrganization(ctx, user.OrganizationID, 100, "")
	if err != nil {
		return nil, err
	}
	jobCounts, err := s.jobs.CountsForOrganization(ctx, user.OrganizationID)
	if err != nil {
		return nil, err
	}
	jobViews := make([]JobView, 0, len(jobs))
	for _, job := range jobs {
		jobViews = append(jobViews, jobView(job, false))
	}
	providers, _ := s.activeRuntimeProviders(context.Background())
	sessions, _ := s.runtime.ListSessions(context.Background(), "", "")
	nativeSessions, err := s.nativeAdminSessionSummaries(ctx, user, sessions, providers...)
	if err != nil {
		return nil, err
	}
	policy, policyErr := runtimeprovider.ParseNativeQuotaPolicy(s.cfg.NativeQuotaPolicy)
	sessions, err = s.runtimeSessionsInScope(ctx, user, sessions)
	if err != nil {
		return nil, err
	}
	visible := sessions[:0]
	for _, session := range sessions {
		if session.Native == nil {
			visible = append(visible, session)
		}
	}
	sessions = visible
	execution := map[string]any{"available": false}
	if platformRootAdmin(user) && authz.DecideSnapshot(authority, "nelvi.platform.manage").Allowed {
		execution = s.executionCounters()
	}
	runtimeStatus, err := s.runtimeStatusFor(ctx, user)
	if err != nil {
		return nil, err
	}
	systemInfo, err := s.systemInfo(ctx)
	if err != nil {
		return nil, err
	}
	networkAuditCount, err := s.store.NetworkAuditCountForOrganization(ctx, user.OrganizationID)
	if err != nil {
		return nil, err
	}
	networkAuditItems, err := s.store.ListNetworkAuditForOrganization(ctx, user.OrganizationID, 100)
	if err != nil {
		return nil, err
	}
	addonAuditCount, err := s.store.AddonAuditCountForOrganization(ctx, user.OrganizationID)
	if err != nil {
		return nil, err
	}
	addonAuditItems, err := s.store.ListAddonAuditForOrganization(ctx, user.OrganizationID, 100)
	if err != nil {
		return nil, err
	}
	commandAuditCount, err := s.store.CommandAuditCountForOrganization(ctx, user.OrganizationID)
	if err != nil {
		return nil, err
	}
	commandAuditItems, err := s.store.ListCommandAuditForOrganization(ctx, user.OrganizationID, 100)
	if err != nil {
		return nil, err
	}
	observability, err := s.observabilityStatus(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"execution":     execution,
		"system":        systemInfo,
		"runtime":       runtimeStatus,
		"cluster":       map[string]any{"node": s.node, "backend": s.cluster.Backend(), "nodes": s.clusterNodes(), "heartbeatIntervalMs": s.cfg.ClusterHeartbeatInterval.Milliseconds(), "nodeTimeoutMs": s.cfg.ClusterNodeTimeout.Milliseconds()},
		"jobs":          map[string]any{"items": jobViews, "counts": jobCounts, "engine": s.workers.Status()},
		"providers":     map[string]any{"providers": providerViews(providers, sessions, true), "timeoutMs": s.cfg.RuntimeProviderTimeout.Milliseconds()},
		"sessions":      map[string]any{"sessions": sessions},
		"native":        map[string]any{"sessions": nativeSessions, "quotaPolicy": policy, "quotaPolicyAvailable": policyErr == nil},
		"network":       map[string]any{"gateway": s.network.Status(), "auditRecords": networkAuditCount},
		"networkAudit":  map[string]any{"items": networkAuditItems, "total": networkAuditCount},
		"addons":        map[string]any{"runtime": s.addons.Status(), "definitions": s.currentRegistry().Snapshot().Addons, "auditRecords": addonAuditCount},
		"addonAudit":    map[string]any{"items": addonAuditItems, "total": addonAuditCount},
		"commandAudit":  map[string]any{"items": commandAuditItems, "total": commandAuditCount},
		"observability": observability,
		"recovery":      map[string]any{"safeMode": s.cfg.SafeMode, "recoveryMode": s.cfg.RecoveryMode, "backupDir": s.cfg.BackupDir, "restore": "offline-cli", "command": "nelvi backup restore <file>"},
	}, nil
}

func (s *Server) nativeAdminSessionSummaries(ctx context.Context, user store.PublicUser, sessions []runtimeprovider.Session, providers ...runtimeprovider.Provider) ([]map[string]any, error) {
	// Administrative views must not expose another login's native binding or stream attachment.
	authority, authorityErr := s.store.AuthorizationSnapshot(ctx, user.ID, user.OrganizationID, "")
	if authorityErr != nil {
		return nil, authorityErr
	}
	if !authority.Found {
		return nil, nil
	}
	user = authority.User
	nativeSessions := make([]map[string]any, 0)
	v2Providers := map[string]bool{}
	for _, p := range providers {
		if p.State == runtimeprovider.ProviderOnline && p.Metadata["nativeRuntimeContract"] == runtimeprovider.NativeRuntimeV2Contract && runtimeprovider.NativeProviderLifecycle(p).Known() && s.installedProviderEnabled(p) {
			v2Providers[p.ID] = true
		}
	}
	for _, session := range sessions {
		var orgCondition1 bool
		var orgReadErr1 error
		orgCondition1 = session.Native == nil
		if !orgCondition1 {
			orgCondition1, orgReadErr1 = s.organizationScopeAllowed(ctx, user, session.OrganizationID)
			if orgReadErr1 != nil {
				return nil, orgReadErr1
			}
			orgCondition1 = !orgCondition1
		}
		if !orgCondition1 {
			orgCondition1 = !authz.DecideSnapshot(authority, "nelvi.runtime.manage").Allowed
		}
		if orgCondition1 {
			continue
		}
		if session.State == runtimeprovider.SessionTerminated && !runtimeprovider.ValidNativeDiagnosticCode(session.LastError) {
			continue
		}
		row := map[string]any{"id": session.ID, "appId": session.AppID, "state": session.State, "providerId": session.ProviderID, "organizationId": session.OrganizationID, "userId": session.UserID, "pids": session.Native.Spec.PIDs}
		if runtimeprovider.ValidNativeDiagnosticCode(session.LastError) {
			row["diagnosticCode"] = session.LastError
			row["diagnosticId"] = session.ID
		}
		row["canReadDiagnostics"] = v2Providers[session.ProviderID]
		row["canReadRaw"] = v2Providers[session.ProviderID] && platformRootAdmin(user) && authz.DecideSnapshot(authority, "nelvi.platform.manage").Allowed && (session.State == runtimeprovider.SessionTerminated || session.State == runtimeprovider.SessionFailed)
		nativeSessions = append(nativeSessions, row)
	}
	return nativeSessions, nil
}
