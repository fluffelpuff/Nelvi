package server

import (
	"nelvi/internal/authz"

	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"nelvi/internal/coremodel"
	"nelvi/internal/networkgateway"
	"nelvi/internal/protocol"
	"nelvi/internal/servicecontroller"
	"nelvi/internal/store"
	"nelvi/internal/worker"
	"nelvi/internal/workerruntime"
)

func (s *Server) enqueueWorkerCommand(rc *requestContext, user store.PublicUser, command coremodel.CommandDefinition, input map[string]any, meta store.MutationMeta) protocol.Response {
	maxAttempts := command.Retry.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 1
	}
	strategy := strings.TrimSpace(command.Retry.Strategy)
	if strategy == "" {
		strategy = "fixed"
	}
	timeoutMs := command.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = int(s.cfg.WorkerDefaultTimeout.Milliseconds())
	}
	appID := ""
	if rc.request.Context != nil {
		appID = strings.TrimSpace(rc.request.Context.AppID)
	}
	scope, err := s.requestWorkspaceAccessScope(rc, user)
	if err != nil {
		return permissionDenied(rc.request.ID, "workspace access")
	}
	job, _, err := s.jobs.Enqueue(rc.Context, store.EnqueueJobInput{
		AccessScope:    scope,
		OrganizationID: user.OrganizationID,
		Type:           "command",
		Priority:       command.Priority,
		OwnerID:        user.ID,
		OwnerUsername:  user.Username,
		CommandID:      command.ID,
		Payload:        input,
		MaxAttempts:    maxAttempts,
		RetryStrategy:  strategy,
		TimeoutMs:      timeoutMs,
		RequestID:      rc.request.ID,
		TraceID:        rc.traceID,
		ClientKind:     rc.client.clientInfo.Kind,
		ClientName:     rc.client.clientName,
		AppID:          appID,
	}, meta)
	s.observeDependency("jobQueue", err)
	if err != nil {
		if errors.Is(err, store.ErrIdempotencyConflict) {
			return idempotencyConflictResponse(rc.request.ID)
		}
		return applicationError(rc.request.ID, "JOB_ENQUEUE_FAILED", err)
	}
	s.workerJobUpdated(job)
	s.workers.Wake()
	return protocol.OK(rc.request.ID, map[string]any{"job": jobView(job, false)})
}

func (s *Server) dispatchWorkers(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	request := rc.request
	switch request.Method {
	case "jobs.status":
		permissionAuthority1, permissionAuthorityErr1 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr1 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr1)), true
		}
		if !permissionAuthority1.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority1.User
		if !authz.DecideSnapshot(permissionAuthority1, "nelvi.jobs.read").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.jobs.read")), true
		}
		counts, err := s.jobs.CountsForOrganization(rc, user.OrganizationID)
		if err != nil {
			return immediate(stateFailure(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"engine": s.workers.Status(), "counts": counts})), true
	case "jobs.list":
		permissionAuthority2, permissionAuthorityErr2 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr2 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr2)), true
		}
		if !permissionAuthority2.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority2.User
		if !authz.DecideSnapshot(permissionAuthority2, "nelvi.jobs.read").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.jobs.read")), true
		}
		var input struct {
			Limit int    `json:"limit"`
			State string `json:"state"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		if input.Limit == 0 {
			input.Limit = 100
		}
		if input.Limit < 1 || input.Limit > 1000 {
			return immediate(invalidParams(request.ID, fmt.Errorf("limit muss zwischen 1 und 1000 liegen"))), true
		}
		input.State = strings.TrimSpace(input.State)
		if input.State != "" && !validJobState(input.State) {
			return immediate(invalidParams(request.ID, fmt.Errorf("ungültiger Job-State"))), true
		}
		items, readErr := s.jobs.ListForOrganization(rc, user.OrganizationID, input.Limit, input.State)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		counts, readErr := s.jobs.CountsForOrganization(rc, user.OrganizationID)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		views := make([]JobView, 0, len(items))
		for _, item := range items {
			views = append(views, jobView(item, false))
		}
		canManage, err := s.canRemoveJobs(rc, user)
		if err != nil {
			return immediate(stateFailure(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, JobListView{Items: views, Counts: counts, CanManage: canManage})), true
	case "jobs.get":
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		job, ok, readErr := s.jobs.GetForOrganization(rc, user.OrganizationID, strings.TrimSpace(input.ID))
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		if !ok {
			return immediate(notFound(request.ID, "JOB_NOT_FOUND", "Worker-Job wurde nicht gefunden.")), true
		}
		allowed, permissionErr := s.canAccessJob(rc, user, job, false)
		if permissionErr != nil {
			return immediate(stateFailure(request.ID, permissionErr)), true
		}
		if !allowed {
			return immediate(permissionDenied(request.ID, "nelvi.jobs.read")), true
		}
		view := jobView(job, true)
		s.addNativeJobDiagnostics(rc.Context, job, &view)
		return immediate(protocol.OK(request.ID, view)), true
	case "jobs.cancel":
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		job, ok, readErr := s.jobs.GetForOrganization(rc, user.OrganizationID, strings.TrimSpace(input.ID))
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		if !ok {
			return immediate(notFound(request.ID, "JOB_NOT_FOUND", "Worker-Job wurde nicht gefunden.")), true
		}
		allowed, permissionErr := s.canAccessJob(rc, user, job, true)
		if permissionErr != nil {
			return immediate(stateFailure(request.ID, permissionErr)), true
		}
		if !allowed {
			return immediate(permissionDenied(request.ID, "nelvi.jobs.manage")), true
		}
		updated, err := s.workers.Cancel(rc.Context, job.ID)
		if errors.Is(err, store.ErrJobStateConflict) {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "JOB_STATE_CONFLICT", Message: "Job kann in seinem aktuellen Zustand nicht abgebrochen werden.", Category: "conflict", Retryable: false, Details: map[string]any{"state": updated.State}})), true
		}
		if err != nil {
			return immediate(applicationError(request.ID, "JOB_CANCEL_FAILED", err)), true
		}
		s.workerJobUpdated(updated)
		return immediate(protocol.OK(request.ID, jobView(updated, false))), true
	case "jobs.retry":
		permissionAuthority3, permissionAuthorityErr3 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr3 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr3)), true
		}
		if !permissionAuthority3.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority3.User
		if !authz.DecideSnapshot(permissionAuthority3, "nelvi.jobs.manage").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.jobs.manage")), true
		}
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		job, ok, readErr := s.jobs.GetForOrganization(rc, user.OrganizationID, strings.TrimSpace(input.ID))
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		if !ok {
			return immediate(notFound(request.ID, "JOB_NOT_FOUND", "Worker-Job wurde nicht gefunden.")), true
		}
		updated, err := s.jobs.Retry(rc.Context, job.ID)
		s.observeDependency("jobQueue", err)
		if errors.Is(err, store.ErrJobNotFound) {
			return immediate(notFound(request.ID, "JOB_NOT_FOUND", "Worker-Job wurde nicht gefunden.")), true
		}
		if errors.Is(err, store.ErrJobStateConflict) {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "JOB_STATE_CONFLICT", Message: "Nur fehlgeschlagene, tote oder abgebrochene Jobs können manuell neu gestartet werden.", Category: "conflict", Retryable: false})), true
		}
		if err != nil {
			return immediate(applicationError(request.ID, "JOB_RETRY_FAILED", err)), true
		}
		s.workerJobUpdated(updated)
		s.workers.Wake()
		return immediate(protocol.OK(request.ID, jobView(updated, false))), true
	case "jobs.remove", "jobs.clear-terminal":
		allowed, permissionErr := s.canRemoveJobs(rc, user)
		if permissionErr != nil {
			return immediate(stateFailure(request.ID, permissionErr)), true
		}
		if !allowed {
			return immediate(permissionDenied(request.ID, "nelvi.jobs.manage")), true
		}
		all := request.Method == "jobs.clear-terminal"
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		input.ID = strings.TrimSpace(input.ID)
		if all == (input.ID != "") {
			return immediate(invalidParams(request.ID, errors.New("invalid job removal selector"))), true
		}
		// Serialize native intent removal against stage/enqueue and reconciliation.
		guard, lockErr := s.locks.Acquire(rc.Context, "nar.component-store")
		if lockErr != nil {
			return immediate(lockFailure(request.ID, lockErr)), true
		}
		parentContext := rc.Context
		rc.Context = guard.Context()
		unlock := func() { guard.Release(); rc.Context = parentContext }
		defer unlock()
		removed, err := s.store.RemoveTerminalWorkerJobs(rc.Context, user.OrganizationID, input.ID, all)
		cleanupPending := false
		if err == nil && len(removed) > 0 {
			for _, job := range removed {
				if job.Type == nativeInstallJobType {
					cleanupErr := errors.New("native install reference authority unavailable")
					if s.narStore != nil {
						cleanupErr = s.cleanupNativeInstallStagesLocked(rc.Context)
					}
					s.observeDependency("jobQueue", cleanupErr)
					cleanupPending = cleanupErr != nil
					break
				}
			}
		}
		unlock()
		s.observeDependency("jobQueue", err)
		if errors.Is(err, store.ErrJobNotFound) {
			return immediate(notFound(request.ID, "JOB_NOT_FOUND", "Worker-Job wurde nicht gefunden.")), true
		}
		if errors.Is(err, store.ErrJobStateConflict) {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "JOB_STATE_CONFLICT", Message: "Nur beendete Jobs können entfernt werden.", Category: "conflict"})), true
		}
		if err != nil {
			return immediate(applicationError(request.ID, "JOB_REMOVE_FAILED", err)), true
		}
		for _, job := range removed {
			view := jobView(job, false)
			view.Removed = true
			_, _ = s.publishEvent("", "nelvi.job.updated", job.OrganizationID, view)
		}
		return immediate(protocol.OK(request.ID, map[string]any{"removed": len(removed), "cleanupPending": cleanupPending})), true
	default:
		return dispatchResult{}, false
	}
}

// Only the trusted administration context (or a directly authorized client)
// may remove organization-wide history. Ordinary apps cannot purge other jobs.
func (s *Server) canRemoveJobs(rc *requestContext, user store.PublicUser) (bool, error) {
	authority, authorityErr := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
	if authorityErr != nil {
		return false, authorityErr
	}
	if !authority.Found {
		return false, nil
	}
	user = authority.User

	if strings.TrimSpace(user.OrganizationID) == "" || !authz.DecideSnapshot(authority, "nelvi.jobs.manage").Allowed || user.Kind == store.PrincipalComposeVisitor {
		return false, nil
	}
	if rc.request.Context != nil && strings.TrimSpace(rc.request.Context.AppID) != "" {
		info, ok := s.appAuthorization(strings.TrimSpace(rc.request.Context.AppID))
		return ok && (info.SourceKind == "core" || info.SourceKind == "nar-system") && rc.request.Context.ComposeGrant == "", nil
	}
	return true, nil
}

func (s *Server) consumerJobAllowed(kind, appID string) bool {
	// Only app/registered command jobs are part of ordinary consumer operation.
	// Native installation/image preparation and host finalization are administrative.
	return (kind == "command" || kind == workerruntime.JobType) && strings.TrimSpace(appID) != "nelvi.admin-center"
}

func (s *Server) canAccessJob(rc *requestContext, user store.PublicUser, job store.WorkerJob, manage bool) (bool, error) {
	authority, authorityErr := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
	if authorityErr != nil {
		return false, authorityErr
	}
	if !authority.Found {
		return false, nil
	}
	user = authority.User
	if s.isConsumerWorkspace(rc.Context) {
		scope, err := s.requestWorkspaceAccessScope(rc, user)
		if err != nil {
			return false, err
		}
		if scope == "" || job.AccessScope != scope || job.OwnerID != user.ID || job.OrganizationID != user.OrganizationID || !s.consumerJobAllowed(job.Type, job.AppID) {
			return false, nil
		}
	}

	if user.Role != "admin" && job.OrganizationID != user.OrganizationID {
		return false, nil
	}
	if rc.request.Context != nil && strings.TrimSpace(rc.request.Context.AppID) != "" {
		appID := strings.TrimSpace(rc.request.Context.AppID)
		info, registered := s.appAuthorization(appID)
		if !registered || (info.SourceKind != "core" && info.SourceKind != "nar-system") {
			if strings.TrimSpace(job.AppID) == "" || job.AppID != appID {
				return false, nil
			}
		}
	}
	if job.OwnerID == user.ID {
		return true, nil
	}
	permission := "nelvi.jobs.read"
	if manage {
		permission = "nelvi.jobs.manage"
	}
	return authz.DecideSnapshot(authority, permission).Allowed, nil
}

func validJobState(value string) bool {
	switch value {
	case store.JobQueued, store.JobRunning, store.JobRetry, store.JobSuccess, store.JobFailed, store.JobDead, store.JobCancelled:
		return true
	default:
		return false
	}
}

func jobView(job store.WorkerJob, includeResult bool) JobView {
	view := JobView{
		ID: job.ID, OrganizationID: job.OrganizationID, Type: job.Type, State: string(job.State), Priority: job.Priority,
		OwnerID: job.OwnerID, OwnerUsername: job.OwnerUsername, CommandID: job.CommandID,
		Attempts: job.Attempts, MaxAttempts: job.MaxAttempts, RetryStrategy: job.RetryStrategy,
		TimeoutMs: job.TimeoutMs, NextRunAt: job.NextRunAt, CreatedAt: job.CreatedAt, UpdatedAt: job.UpdatedAt,
		StartedAt: job.StartedAt, FinishedAt: job.FinishedAt, Progress: job.Progress,
		ErrorCode: job.ErrorCode, ErrorMessage: job.ErrorMessage, CancelRequested: job.CancelRequested,
		RequestID: job.RequestID, TraceID: job.TraceID, ClientKind: job.ClientKind, ClientName: job.ClientName, AppID: job.AppID,
		BundleID: job.BundleID, ComponentID: job.ComponentID, ComponentKind: job.ComponentKind, ComponentSHA256: job.ComponentSHA256, WorkerID: job.WorkerID, ContextScope: job.ContextScope, AccessScope: job.AccessScope,
		CanCancel: store.JobCanCancel(job), CanRetry: store.JobCanRetry(job), CanRemove: store.JobCanRemove(job),
	}
	if job.Type == nativeInstallJobType {
		var p nativeInstallIntent
		if json.Unmarshal(job.Payload, &p) == nil {
			view.InstallationID = &p.InstallationID
			view.Operation = &p.Method
		}
	}
	if includeResult && len(job.Result) > 0 {
		var result any
		if json.Unmarshal(job.Result, &result) == nil {
			view.Result = result
		}
	}
	return view
}

// Invoked exclusively after the canonical jobs.get ownership and app checks.
// No extra user-supplied job, endpoint, provider or diagnostics path.
func (s *Server) addNativeJobDiagnostics(ctx context.Context, job store.WorkerJob, view *JobView) {
	if job.Type != nativeInstallJobType {
		return
	}
	var intent nativeInstallIntent
	if json.Unmarshal(job.Payload, &intent) != nil || !intent.NativeAPK {
		return
	}
	out := networkgateway.NativeGatewayDiagnostic{GatewayStatus: "unavailable"}
	defer func() {
		view.GatewayStatus = out.GatewayStatus
		view.Gateway = out.Gateway
	}()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	p, err := s.nativeAPKProvider(ctx)
	if err != nil || p.ID != intent.ProviderID {
		return
	}
	c, err := servicecontroller.NewClient(s.cfg.ServiceControllerURL, s.cfg.ServiceControllerToken, &http.Client{Timeout: 5 * time.Second})
	if err != nil {
		return
	}
	evidence, err := c.NativeAPKDiagnostics(ctx, job.ID, p.ID)
	if err == nil {
		out = evidence
	}
}

func (s *Server) workerJobUpdated(job store.WorkerJob) {
	if job.Type == nativeInstallJobType && job.State == store.JobSuccess {
		// Recheck all current durable intents before releasing any staged reference.
		// Periodic cleanup retries if the reference authority is unavailable.
		s.observeDependency("jobQueue", s.cleanupNativeInstallStages())
	}
	s.metrics.AddCounter("nelvi_job_updates_total", "Durable worker job state updates", map[string]string{"state": string(job.State)}, 1)
	if _, err := s.publishEvent("", "nelvi.job.updated", job.OrganizationID, jobView(job, false)); err != nil {
		// Worker state is already durable; event delivery will recover on the next state read.
	}
}

func (s *Server) executeWorkerJob(ctx context.Context, job store.WorkerJob, report func(store.JobProgress)) (any, *worker.ExecutionError) {
	if job.AccessScope != "" || len(job.DelegatedPermissions) > 0 || s.unboundInteractiveJob(job) {
		allowed, err := s.workerWorkspaceAuthority(ctx, job)
		if err != nil {
			return nil, &worker.ExecutionError{Code: "SERVICE_UNAVAILABLE", Message: "Workspace authority unavailable", Retryable: true}
		}
		if !allowed {
			return nil, &worker.ExecutionError{Code: "WORKSPACE_ACCESS_REVOKED", Message: "Original Workspace access is no longer authorized", Retryable: false}
		}
		ctx = context.WithValue(adminWorkspaceContext(ctx, job.AccessScope == "admin"), workspaceAccessScopeKey{}, job.AccessScope)
	}
	if job.Type == finalizingJobType {
		return s.executeFinalizingJob(ctx, job, report)
	}
	if job.Type == nativeInstallJobType {
		return s.executeNativeInstallJob(ctx, job, report)
	}
	if job.Type == nativeImageJobType {
		return s.executeNativeImageJob(ctx, job, report)
	}
	if job.Type == workerruntime.JobType {
		result, execErr := s.executeNARWorkerJob(ctx, job, report)
		if execErr != nil {
			return nil, &worker.ExecutionError{Code: execErr.Code, Message: execErr.Message, Retryable: execErr.Retryable}
		}
		return result, nil
	}
	if job.Type != "command" {
		return nil, &worker.ExecutionError{Code: "WORKER_JOB_TYPE_UNSUPPORTED", Message: "Unbekannter Worker-Job-Typ.", Retryable: false}
	}
	user, ok, readErr := s.store.ContextualUser(ctx, job.OwnerID, job.OrganizationID)
	if readErr != nil {
		return nil, &worker.ExecutionError{Code: "SERVICE_UNAVAILABLE", Message: "State unavailable; retry.", Retryable: true}
	}
	if !ok {
		return nil, &worker.ExecutionError{Code: "WORKER_PRINCIPAL_UNAVAILABLE", Message: "Job-Principal ist nicht mehr aktiv.", Retryable: false}
	}
	var input map[string]any
	if err := json.Unmarshal(job.Payload, &input); err != nil {
		return nil, &worker.ExecutionError{Code: "WORKER_PAYLOAD_INVALID", Message: "Persistierter Job-Payload ist ungültig.", Retryable: false}
	}
	report(store.JobProgress{Current: 1, Total: 3, Percent: 15, Phase: "validation", Message: "Command und Berechtigungen werden geprüft"})
	params, _ := json.Marshal(map[string]any{"command": job.CommandID, "input": input})
	request := protocol.Request{Protocol: protocol.Name, Type: "request", ID: job.ID, Method: "commands.execute", Params: params, IdempotencyKey: job.ID}
	if job.AppID != "" {
		request.Context = &protocol.ClientContext{AppID: job.AppID}
	}
	fingerprint, err := requestFingerprint(request)
	if err != nil {
		return nil, &worker.ExecutionError{Code: "WORKER_FINGERPRINT_FAILED", Message: err.Error(), Retryable: false}
	}
	ttl := s.cfg.IdempotencyTTL
	if s.cfg.WorkerJobRetention > ttl {
		ttl = s.cfg.WorkerJobRetention
	}
	meta := store.MutationMeta{OrganizationID: job.OrganizationID, Scope: user.ID + ":" + job.OrganizationID, Key: job.ID, Operation: "worker.command.execute", Fingerprint: fingerprint, IdempotencyTTL: ttl}
	fakeClient := &client{clientName: "nelvi-worker/" + version, clientInfo: protocol.ClientInfo{Name: "nelvi-worker", Version: version, Kind: "service"}}
	rc := &requestContext{Context: ctx, server: s, client: fakeClient, request: request, traceID: job.TraceID, startedAt: time.Now().UTC()}
	if denied := s.authorizeAppContext(rc.Context, request, user); denied != nil {
		return nil, &worker.ExecutionError{Code: "WORKER_APP_ACCESS_DENIED", Message: "Original app access is no longer authorized", Retryable: false}
	}
	report(store.JobProgress{Current: 2, Total: 3, Percent: 35, Phase: "execute", Message: "Worker-Command wird ausgeführt"})
	response := s.executeWorkerCommandNow(rc, user, job.CommandID, input, meta)
	if !response.OK {
		if response.Error == nil {
			return nil, &worker.ExecutionError{Code: "WORKER_COMMAND_FAILED", Message: "Worker-Command ist fehlgeschlagen.", Retryable: false}
		}
		return nil, &worker.ExecutionError{Code: response.Error.Code, Message: response.Error.Message, Retryable: response.Error.Retryable}
	}
	report(store.JobProgress{Current: 3, Total: 3, Percent: 95, Phase: "commit", Message: "Ergebnis wird persistiert"})
	return response.Result, nil
}

// Durable user jobs carry the authority of their original ingress, not the
// worker process's internal connection. Autonomous services and schedules
// retain their existing non-Workspace authority.
func (s *Server) workerWorkspaceAuthority(ctx context.Context, job store.WorkerJob) (bool, error) {
	if s.unboundInteractiveJob(job) {
		return false, nil
	}
	if job.AccessScope == "" && len(job.DelegatedPermissions) == 0 {
		return true, nil
	}
	user, ok, err := s.store.ContextualUser(ctx, job.OwnerID, job.OrganizationID)
	if err != nil || !ok {
		return false, err
	}
	allowed, err := s.persistedWorkspaceAccessAllowed(ctx, user, job.AccessScope)
	if err != nil || !allowed {
		return false, err
	}
	if len(job.DelegatedPermissions) > 0 {
		snapshot, err := s.store.AuthorizationSnapshot(ctx, job.OwnerID, job.OrganizationID, "")
		if err != nil {
			return false, err
		}
		if !snapshot.Found || !snapshot.User.Enabled {
			return false, nil
		}
		for _, p := range job.DelegatedPermissions {
			if !authz.DecideSnapshot(snapshot, p).Allowed {
				return false, nil
			}
		}
		if job.BundleID != "" {
			component, err := s.narStore.ResolvedComponent(job.ComponentID, true)
			if err != nil || component.BundleID != job.BundleID || (!component.Managed && !snapshot.VisibleBundles[job.BundleID]) {
				return false, nil
			}
		}
	}
	if job.AppID != "" {
		return s.appResourceAuthorizedForUser(adminWorkspaceContext(ctx, job.AccessScope == "admin"), user, job.AppID)
	}
	return true, nil
}

// Legacy interactive jobs have no trustworthy split-ingress attribution. Do
// not run them after a split is activated; autonomous service/schedule jobs
// have their own authority and deliberately remain unscoped.
func (s *Server) unboundInteractiveJob(job store.WorkerJob) bool {
	return job.AccessScope == "" && s.cfg.Edition == store.EditionEnterprise && s.cfg.WorkspaceAdminAddr != "" && (job.Type == "command" || (job.Type == workerruntime.JobType && (job.AppID != "" || job.ClientKind == "addon" && job.ContextScope == "user")))
}
