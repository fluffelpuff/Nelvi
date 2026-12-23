package server

import (
	"nelvi/internal/authz"

	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/networkgateway"
	"nelvi/internal/protocol"
	secretservice "nelvi/internal/secrets"
	"nelvi/internal/store"
	"nelvi/internal/workerruntime"
)

type narWorkerEnqueueContext struct {
	OrganizationID       string
	OwnerID              string
	OwnerUsername        string
	AppID                string
	ContextScope         string
	AccessScope          string
	DelegatedPermissions []string
	RequestID            string
	TraceID              string
	ClientKind           string
	ClientName           string
}

func componentWorkers(doc *nar.Document) []nar.WorkerDefinition {
	if doc == nil {
		return nil
	}
	switch doc.Format {
	case nar.FormatApp:
		if doc.App != nil {
			return doc.App.Workers
		}
	case nar.FormatService:
		if doc.Service != nil {
			return doc.Service.Workers
		}
	case nar.FormatAddon:
		if doc.Addon != nil {
			return doc.Addon.Workers
		}
	}
	return nil
}

func findComponentWorker(doc *nar.Document, id string) (nar.WorkerDefinition, bool) {
	id = strings.TrimSpace(id)
	for _, definition := range componentWorkers(doc) {
		if definition.ID == id {
			return definition, true
		}
	}
	return nar.WorkerDefinition{}, false
}

func (s *Server) enqueueNARWorker(parent context.Context, resolved narstore.ResolvedComponent, definition nar.WorkerDefinition, input any, ctx narWorkerEnqueueContext, meta store.MutationMeta) (store.WorkerJob, bool, error) {
	maxAttempts := int(definition.Retry.MaxAttempts)
	if maxAttempts <= 0 {
		maxAttempts = 1
	}
	strategy := strings.TrimSpace(definition.Retry.Strategy)
	if strategy == "" {
		strategy = "fixed"
	}
	timeoutMs := int(definition.TimeoutMs)
	if timeoutMs <= 0 {
		timeoutMs = int(s.cfg.WorkerDefaultTimeout.Milliseconds())
	}
	ownerID := strings.TrimSpace(ctx.OwnerID)
	if ownerID == "" {
		ownerID = "system:nar-worker"
	}
	job, replay, err := s.jobs.Enqueue(parent, store.EnqueueJobInput{
		OrganizationID:       strings.TrimSpace(ctx.OrganizationID),
		Type:                 workerruntime.JobType,
		Priority:             int(definition.Priority),
		OwnerID:              ownerID,
		OwnerUsername:        strings.TrimSpace(ctx.OwnerUsername),
		Payload:              input,
		MaxAttempts:          maxAttempts,
		RetryStrategy:        strategy,
		TimeoutMs:            timeoutMs,
		RequestID:            strings.TrimSpace(ctx.RequestID),
		TraceID:              strings.TrimSpace(ctx.TraceID),
		ClientKind:           strings.TrimSpace(ctx.ClientKind),
		ClientName:           strings.TrimSpace(ctx.ClientName),
		AppID:                strings.TrimSpace(ctx.AppID),
		BundleID:             resolved.BundleID,
		ComponentID:          resolved.Component.ID,
		ComponentKind:        resolved.Component.Kind,
		ComponentSHA256:      resolved.Component.SHA256,
		WorkerID:             definition.ID,
		ContextScope:         strings.TrimSpace(ctx.ContextScope),
		AccessScope:          strings.TrimSpace(ctx.AccessScope),
		DelegatedPermissions: ctx.DelegatedPermissions,
	}, meta)
	s.observeDependency("jobQueue", err)
	if err != nil {
		return store.WorkerJob{}, false, err
	}
	s.workerJobUpdated(job)
	s.workers.Wake()
	return job, replay, nil
}

func (s *Server) dispatchNARWorkers(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	request := rc.request
	switch request.Method {
	case "nar.workers.list":
		permissionAuthority1, permissionAuthorityErr1 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr1 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr1)), true
		}
		if !permissionAuthority1.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority1.User
		if !authz.DecideSnapshot(permissionAuthority1, "nelvi.background.read").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.background.read")), true
		}
		components, err := s.narStore.Components(true)
		if err != nil {
			return immediate(applicationError(request.ID, "NAR_WORKER_LIST_FAILED", err)), true
		}
		items := make([]WorkerDefinitionView, 0)
		for _, component := range components {
			resolved, err := s.narStore.ResolvedComponent(component.ID, true)
			if err != nil || resolved.Document == nil {
				continue
			}
			for _, definition := range componentWorkers(resolved.Document) {
				items = append(items, WorkerDefinitionView{
					BundleID: resolved.BundleID, ComponentID: component.ID, ComponentKind: component.Kind,
					WorkerID: definition.ID, Runtime: definition.Runtime, Entry: definition.Entry,
					Idempotent: definition.Idempotent, TimeoutMs: definition.TimeoutMs, Priority: definition.Priority,
					Retry: definition.Retry, Supported: s.workerPHP.Supports(definition.Runtime),
				})
			}
		}
		return immediate(protocol.OK(request.ID, WorkerListView{Workers: items, PHP: s.workerPHP.Status()})), true

	case "nar.workers.start":
		var input struct {
			ComponentID string         `json:"componentId"`
			WorkerID    string         `json:"workerId"`
			Input       map[string]any `json:"input"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		componentID := strings.TrimSpace(input.ComponentID)
		appID := ""
		if request.Context != nil {
			appID = strings.TrimSpace(request.Context.AppID)
		}
		if s.isConsumerWorkspace(rc.Context) && appID == "" {
			return immediate(consumerWorkspaceDenied(request.ID)), true
		}
		permissionAuthority2, permissionAuthorityErr2 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr2 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr2)), true
		}
		if !permissionAuthority2.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority2.User
		if appID != "" {
			if componentID == "" {
				componentID = appID
			}
			if componentID != appID {
				return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "APP_WORKER_COMPONENT_DENIED", Message: "Eine App darf nur eigene NAR-Worker starten.", Category: "permission", Retryable: false})), true
			}
		} else if !authz.DecideSnapshot(permissionAuthority2, "nelvi.jobs.manage").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.jobs.manage")), true
		}
		if componentID == "" || strings.TrimSpace(input.WorkerID) == "" {
			return immediate(invalidParams(request.ID, errors.New("componentId and workerId are required"))), true
		}
		resolved, err := s.narStore.ResolvedComponent(componentID, true)
		if err != nil {
			return immediate(notFound(request.ID, "NAR_COMPONENT_NOT_FOUND", "NAR-Komponente wurde nicht gefunden oder ist deaktiviert.")), true
		}
		if appID != "" && resolved.Component.Kind != "app" {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "APP_WORKER_COMPONENT_DENIED", Message: "App-Kontexte dürfen nur Worker ihrer .napp-Komponente starten.", Category: "permission", Retryable: false})), true
		}
		definition, ok := findComponentWorker(resolved.Document, input.WorkerID)
		if !ok {
			return immediate(notFound(request.ID, "NAR_WORKER_NOT_FOUND", "NAR-Worker wurde nicht gefunden.")), true
		}
		meta, denied := s.mutationMeta(request, user)
		if denied != nil {
			return immediate(*denied), true
		}
		scope, err := s.requestWorkspaceAccessScope(rc, user)
		if err != nil {
			return immediate(permissionDenied(request.ID, "workspace access")), true
		}
		job, _, err := s.enqueueNARWorker(rc.Context, resolved, definition, input.Input, narWorkerEnqueueContext{
			AccessScope:    scope,
			OrganizationID: user.OrganizationID, OwnerID: user.ID, OwnerUsername: user.Username, AppID: appID,
			ContextScope: "user", RequestID: request.ID, TraceID: rc.traceID, ClientKind: rc.client.clientInfo.Kind, ClientName: rc.client.clientName,
		}, meta)
		if errors.Is(err, store.ErrIdempotencyConflict) {
			return immediate(idempotencyConflictResponse(request.ID)), true
		}
		if err != nil {
			return immediate(applicationError(request.ID, "NAR_WORKER_ENQUEUE_FAILED", err)), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"job": jobView(job, false)})), true
	}
	return dispatchResult{}, false
}

func (s *Server) executeNARWorkerJob(ctx context.Context, job store.WorkerJob, report func(store.JobProgress)) (any, *workerruntime.ExecutionError) {
	if strings.TrimSpace(job.ComponentID) == "" || strings.TrimSpace(job.WorkerID) == "" {
		return nil, &workerruntime.ExecutionError{Code: "NAR_WORKER_JOB_INVALID", Message: "persisted NAR worker job is missing component or worker id", Retryable: false}
	}
	resolved, err := s.narStore.ResolvedComponent(job.ComponentID, true)
	if err != nil {
		return nil, &workerruntime.ExecutionError{Code: "NAR_WORKER_COMPONENT_UNAVAILABLE", Message: "NAR worker component is disabled, uninstalled or unavailable", Retryable: false}
	}
	if resolved.BundleID != job.BundleID || resolved.Component.Kind != job.ComponentKind || resolved.Component.SHA256 != job.ComponentSHA256 {
		return nil, &workerruntime.ExecutionError{Code: "NAR_WORKER_COMPONENT_CHANGED", Message: "NAR worker component changed after the job was queued", Retryable: false}
	}
	definition, ok := findComponentWorker(resolved.Document, job.WorkerID)
	if !ok {
		return nil, &workerruntime.ExecutionError{Code: "NAR_WORKER_NOT_FOUND", Message: "NAR worker definition no longer exists", Retryable: false}
	}
	if !s.workerPHP.Supports(definition.Runtime) {
		return nil, &workerruntime.ExecutionError{Code: "NAR_WORKER_RUNTIME_UNSUPPORTED", Message: fmt.Sprintf("NAR worker runtime %q is not executable yet", definition.Runtime), Retryable: false}
	}
	var input any
	if len(job.Payload) > 0 {
		if err := json.Unmarshal(job.Payload, &input); err != nil {
			return nil, &workerruntime.ExecutionError{Code: "NAR_WORKER_PAYLOAD_INVALID", Message: "persisted NAR worker payload is invalid", Retryable: false}
		}
	}
	report(store.JobProgress{Percent: 5, Phase: "validation", Message: "NAR worker component and pinned artifact validated"})
	return s.workerPHP.Invoke(ctx, workerruntime.Invocation{Job: job, Component: resolved, Worker: definition, Input: input}, s.narWorkerHostCall, report)
}

func (s *Server) narWorkerHostCall(ctx context.Context, inv workerruntime.Invocation, method string, params map[string]any) (any, error) {
	allowed, err := s.workerWorkspaceAuthority(ctx, inv.Job)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, errors.New("original Workspace access is no longer authorized")
	}
	permissions := map[string]bool{}
	for _, permission := range inv.Component.Document.Permissions {
		permissions[permission] = true
	}
	method = strings.TrimSpace(method)
	switch method {
	case "data.get":
		key, _ := params["key"].(string)
		key = strings.TrimSpace(key)
		if key == "" {
			return nil, errors.New("data.get requires key")
		}
		scope, owner, namespace := narWorkerDataIdentity(inv)
		item, ok, readErr := s.store.Setting(ctx, scope, owner, namespace, key)
		if readErr != nil {
			return nil, readErr
		}
		if !ok {
			return map[string]any{"found": false}, nil
		}
		return map[string]any{"found": true, "value": item.Value, "revision": item.Revision, "updatedAt": item.UpdatedAt}, nil
	case "data.set":
		key, _ := params["key"].(string)
		key = strings.TrimSpace(key)
		if key == "" {
			return nil, errors.New("data.set requires key")
		}
		scope, owner, namespace := narWorkerDataIdentity(inv)
		item, err := s.store.SetSetting(ctx, scope, owner, namespace, key, params["value"])
		if err != nil {
			return nil, err
		}
		return map[string]any{"revision": item.Revision, "updatedAt": item.UpdatedAt}, nil
	case "data.delete":
		key, _ := params["key"].(string)
		key = strings.TrimSpace(key)
		if key == "" {
			return nil, errors.New("data.delete requires key")
		}
		scope, owner, namespace := narWorkerDataIdentity(inv)
		if err := s.store.DeleteSetting(ctx, scope, owner, namespace, key); err != nil {
			return nil, err
		}
		return map[string]any{"deleted": true}, nil
	case "notification.create":
		if !permissions["nelvi.notifications.create"] {
			return nil, errors.New("worker component did not declare nelvi.notifications.create")
		}
		title, _ := params["title"].(string)
		body, _ := params["body"].(string)
		tone, _ := params["tone"].(string)
		items, err := s.createNotifications(ctx, notificationCreateContext{OrganizationID: inv.Job.OrganizationID, UserID: narWorkerUserID(inv.Job), BundleID: inv.Component.BundleID, ComponentID: inv.Component.Component.ID, Title: title, Body: body, Tone: tone})
		if err != nil {
			return nil, err
		}
		return map[string]any{"created": len(items), "notifications": items}, nil
	case "events.publish":
		topic, _ := params["topic"].(string)
		topic = strings.TrimSpace(topic)
		if !nar.ValidIdentifier(topic) {
			return nil, errors.New("invalid event topic")
		}
		componentID := inv.Component.Component.ID
		if !(strings.HasPrefix(topic, componentID+".") || strings.HasPrefix(topic, inv.Component.BundleID+".")) {
			return nil, errors.New("worker may only publish namespaced bundle/component events")
		}
		event, err := s.publishEvent("", topic, inv.Job.OrganizationID, params["data"])
		if err != nil {
			return nil, err
		}
		return map[string]any{"eventId": event.ID, "cursor": event.Cursor}, nil
	case "network.request":
		if inv.Component.Component.Kind == "service" {
			return nil, errors.New("network access is disabled for nservice components and their workers")
		}
		if !permissions["nelvi.network.request"] {
			return nil, errors.New("worker component did not declare nelvi.network.request")
		}
		return s.narWorkerNetworkRequest(ctx, inv, params)
	case "worker.start":
		workerID, _ := params["workerId"].(string)
		definition, ok := findComponentWorker(inv.Component.Document, strings.TrimSpace(workerID))
		if !ok {
			return nil, fmt.Errorf("worker %q not found in component", workerID)
		}
		job, _, err := s.enqueueNARWorker(ctx, inv.Component, definition, params["input"], narWorkerEnqueueContext{
			OrganizationID: inv.Job.OrganizationID, OwnerID: inv.Job.OwnerID, OwnerUsername: inv.Job.OwnerUsername, AppID: inv.Job.AppID,
			ContextScope: inv.Job.ContextScope, AccessScope: inv.Job.AccessScope, DelegatedPermissions: inv.Job.DelegatedPermissions, RequestID: inv.Job.ID, TraceID: inv.Job.TraceID, ClientKind: "worker", ClientName: "nar-worker/" + version,
		}, store.MutationMeta{})
		if err != nil {
			return nil, err
		}
		return map[string]any{"job": jobView(job, false)}, nil
	default:
		return nil, fmt.Errorf("worker host method %q is not supported", method)
	}
}

func narWorkerUserID(job store.WorkerJob) string {
	if job.ContextScope != "user" {
		return ""
	}
	if strings.HasPrefix(job.OwnerID, "nar-service:") || strings.HasPrefix(job.OwnerID, "system:") {
		return ""
	}
	return job.OwnerID
}

func narWorkerDataIdentity(inv workerruntime.Invocation) (scope, owner, namespace string) {
	prefix := "nar." + inv.Component.Component.Kind + "." + strings.ToLower(inv.Component.Component.ID)
	if inv.Job.OrganizationID != "" {
		prefix += "." + strings.ToLower(inv.Job.OrganizationID)
	}
	switch inv.Job.ContextScope {
	case "user":
		return store.SettingScopeUser, narWorkerUserID(inv.Job), prefix
	case "organization":
		return store.SettingScopeOrganization, inv.Job.OrganizationID, prefix
	default:
		return store.SettingScopeSystem, "", prefix
	}
}

func (s *Server) narWorkerNetworkRequest(ctx context.Context, inv workerruntime.Invocation, params map[string]any) (any, error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	var input struct {
		Method        string                        `json:"method"`
		URL           string                        `json:"url"`
		Headers       map[string]string             `json:"headers"`
		Body          string                        `json:"body"`
		BodyBase64    string                        `json:"bodyBase64"`
		SecretHeaders []networkgateway.SecretHeader `json:"secretHeaders"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, err
	}
	if input.Body != "" && input.BodyBase64 != "" {
		return nil, errors.New("body and bodyBase64 are mutually exclusive")
	}
	var body []byte
	if input.BodyBase64 != "" {
		body, err = base64.StdEncoding.DecodeString(input.BodyBase64)
		if err != nil {
			return nil, err
		}
	} else {
		body = []byte(input.Body)
	}
	policy := s.systemNetworkPolicy()
	policy.ConsumerKind = "worker"
	policy.ConsumerID = inv.Component.Component.ID + ":" + inv.Worker.ID
	policy.BundleID = inv.Component.BundleID
	started := time.Now()
	response, auditInfo, callErr := s.network.Do(ctx, policy, networkgateway.Request{Method: input.Method, URL: input.URL, Headers: input.Headers, Body: body, SecretHeaders: input.SecretHeaders}, func(callCtx context.Context, binding networkgateway.SecretHeader) ([]byte, error) {
		meta, ok, readErr := s.secrets.MetadataByReference(ctx, binding.Reference)
		if readErr != nil {
			return nil, readErr
		}
		if !ok {
			return nil, &networkgateway.Error{Code: "NETWORK_SECRET_NOT_FOUND", Message: "referenced secret was not found", Retryable: false}
		}
		if !workerSecretAllowed(meta, inv) {
			return nil, &networkgateway.Error{Code: "NETWORK_SECRET_SCOPE_DENIED", Message: "secret scope does not match worker context", Retryable: false}
		}
		value, err := s.secrets.Resolve(ctx, binding.Reference, secretservice.ResolveContext{ConsumerKind: "worker", ConsumerID: policy.ConsumerID, Purpose: "network.request"}, store.SecretAuditContext{OrganizationID: inv.Job.OrganizationID, UserID: narWorkerUserID(inv.Job), RequestID: inv.Job.ID, ClientKind: "worker", ClientName: "nar-worker/" + version, ConsumerKind: "worker", ConsumerID: policy.ConsumerID, Purpose: "network.request", Retention: s.cfg.SecretsAuditRetention})
		if err != nil {
			return nil, &networkgateway.Error{Code: "NETWORK_SECRET_RESOLVE_FAILED", Message: "secret could not be resolved", Retryable: false, Cause: err}
		}
		return value, nil
	})
	entry := store.NetworkAuditEntry{Method: auditInfo.Method, Scheme: auditInfo.Scheme, Host: auditInfo.Host, Port: auditInfo.Port, Path: auditInfo.Path, DurationMs: time.Since(started).Milliseconds(), SecretCount: auditInfo.SecretCount}
	auditCtx := store.NetworkAuditContext{OrganizationID: inv.Job.OrganizationID, UserID: narWorkerUserID(inv.Job), RequestID: inv.Job.ID, ClientKind: "worker", ClientName: "nar-worker/" + version, ConsumerKind: "worker", ConsumerID: policy.ConsumerID, BundleID: inv.Component.BundleID, Retention: s.cfg.NetworkAuditRetention}
	if callErr != nil {
		entry.Outcome, entry.ErrorCode = "error", networkgateway.ErrorCode(callErr)
		_ = s.appendNetworkAuditAndBroadcast(entry, auditCtx)
		return nil, callErr
	}
	entry.Outcome, entry.StatusCode, entry.ResponseBytes, entry.DurationMs = "success", response.Status, response.Bytes, response.DurationMs
	_ = s.appendNetworkAuditAndBroadcast(entry, auditCtx)
	return response, nil
}

func workerSecretAllowed(secret store.PublicSecret, inv workerruntime.Invocation) bool {
	sameOrg := inv.Job.OrganizationID != "" && secret.OrganizationID == inv.Job.OrganizationID
	switch secret.Scope {
	case store.SecretScopeSystem:
		return inv.Job.ContextScope == "installation"
	case store.SecretScopeOrganization:
		return sameOrg
	case store.SecretScopeBundle:
		return sameOrg && secret.ScopeID == inv.Component.BundleID
	case store.SecretScopeAddon:
		return sameOrg && inv.Component.Component.Kind == "addon" && secret.ScopeID == inv.Component.Component.ID
	default:
		return false
	}
}
