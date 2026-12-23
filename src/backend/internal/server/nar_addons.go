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

	"nelvi/internal/naddonruntime"
	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/networkgateway"
	"nelvi/internal/protocol"
	secretservice "nelvi/internal/secrets"
	"nelvi/internal/store"
)

func (s *Server) dispatchNARAddons(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	request := rc.request
	switch request.Method {
	case "nar.addons.list":
		permissionAuthority1, permissionAuthorityErr1 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr1 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr1)), true
		}
		if !permissionAuthority1.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority1.User
		if !authz.DecideSnapshot(permissionAuthority1, "nelvi.addons.read").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.addons.read")), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"runtime": s.narAddons.Status(), "php": s.narAddonPHP.Status()})), true
	case "nar.addons.command.execute", "nar.addons.api.call":
		var input struct {
			AddonID string         `json:"addonId"`
			ID      string         `json:"id"`
			Input   map[string]any `json:"input"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		kind := "command"
		if request.Method == "nar.addons.api.call" {
			kind = "api"
		}
		resolved, handler, permission, err := s.narAddons.ResolveOperation(input.AddonID, kind, input.ID)
		if err != nil {
			return immediate(notFound(request.ID, "NAR_ADDON_OPERATION_NOT_FOUND", err.Error())), true
		}
		var orgCondition1 bool
		var orgReadErr1 error
		orgCondition1 = user.OrganizationID != ""
		if orgCondition1 {
			orgCondition1, orgReadErr1 = s.store.OrganizationBundleAllowed(rc.Context, user.OrganizationID, resolved.BundleID)
			if orgReadErr1 != nil {
				return immediate(stateFailure(request.ID, orgReadErr1)), true
			}
			orgCondition1 = !orgCondition1
		}
		if orgCondition1 {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "NAR_ADDON_ORGANIZATION_DENIED", Message: "Das NAR-Addon ist der aktiven Organisation nicht zugeordnet.", Category: "permission", Retryable: false})), true
		}
		permissionAuthority2, permissionAuthorityErr2 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr2 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr2)), true
		}
		if !permissionAuthority2.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority2.User
		if permission != "" && !authz.DecideSnapshot(permissionAuthority2, permission).Allowed {
			return immediate(permissionDenied(request.ID, permission)), true
		}
		scope, err := s.requestWorkspaceAccessScope(rc, user)
		if err != nil {
			return immediate(permissionDenied(request.ID, "workspace access")), true
		}
		appID := ""
		if request.Context != nil {
			appID = strings.TrimSpace(request.Context.AppID)
		}
		value, err := s.narAddons.Invoke(rc.Context, naddonruntime.Invocation{
			AccessScope: scope, AppID: appID,
			Addon: resolved, Kind: kind, OperationID: strings.TrimSpace(input.ID), Handler: handler,
			RequestID: request.ID, OrganizationID: user.OrganizationID, UserID: user.ID, Input: input.Input,
		})
		if err != nil {
			return immediate(applicationError(request.ID, "NAR_ADDON_INVOKE_FAILED", err)), true
		}
		return immediate(protocol.OK(request.ID, value)), true
	default:
		return dispatchResult{}, false
	}
}

func (s *Server) narAddonEventAllowed(resolved narstore.ResolvedComponent, event protocol.Event) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if event.OrganizationID == "" {
		return true, nil
	}
	return s.store.OrganizationBundleAllowed(ctx, event.OrganizationID, resolved.BundleID)
}

func (s *Server) narAddonHostCall(ctx context.Context, inv naddonruntime.Invocation, method string, params map[string]any) (any, error) {
	if inv.Addon.Document == nil {
		return nil, errors.New("NAR addon document is unavailable")
	}
	if inv.AccessScope != "" {
		allowed, err := s.workerWorkspaceAuthority(ctx, store.WorkerJob{OwnerID: inv.UserID, OrganizationID: inv.OrganizationID, AccessScope: inv.AccessScope, AppID: inv.AppID})
		if err != nil {
			return nil, err
		}
		if !allowed {
			return nil, errors.New("original Workspace access is no longer authorized")
		}
	}
	permissions := map[string]bool{}
	for _, permission := range inv.Addon.Document.Permissions {
		permissions[permission] = true
	}
	switch strings.TrimSpace(method) {
	case "data.get":
		key, _ := params["key"].(string)
		key = strings.TrimSpace(key)
		if key == "" {
			return nil, errors.New("data.get requires key")
		}
		scope, owner, namespace := narAddonDataIdentity(inv)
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
		scope, owner, namespace := narAddonDataIdentity(inv)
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
		scope, owner, namespace := narAddonDataIdentity(inv)
		if err := s.store.DeleteSetting(ctx, scope, owner, namespace, key); err != nil {
			return nil, err
		}
		return map[string]any{"deleted": true}, nil
	case "notification.create":
		if !permissions["nelvi.notifications.create"] {
			return nil, errors.New("addon did not declare nelvi.notifications.create")
		}
		title, _ := params["title"].(string)
		body, _ := params["body"].(string)
		tone, _ := params["tone"].(string)
		items, err := s.createNotifications(ctx, notificationCreateContext{OrganizationID: inv.OrganizationID, UserID: inv.UserID, BundleID: inv.Addon.BundleID, ComponentID: inv.Addon.Component.ID, Title: title, Body: body, Tone: tone})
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
		if !(strings.HasPrefix(topic, inv.Addon.Component.ID+".") || strings.HasPrefix(topic, inv.Addon.BundleID+".")) {
			return nil, errors.New("addon may only publish namespaced bundle/addon events")
		}
		event, err := s.publishEvent("", topic, inv.OrganizationID, params["data"])
		if err != nil {
			return nil, err
		}
		return map[string]any{"eventId": event.ID, "cursor": event.Cursor}, nil
	case "worker.start":
		workerID, _ := params["workerId"].(string)
		definition, ok := findComponentWorker(inv.Addon.Document, strings.TrimSpace(workerID))
		if !ok {
			return nil, fmt.Errorf("worker %q not found in addon", workerID)
		}
		ownerID := inv.UserID
		ownerUsername := ""
		scope := "organization"
		if ownerID != "" {
			scope = "user"
			principal, ok, readErr := s.store.UserByID(ctx, ownerID)
			if readErr != nil {
				return nil, readErr
			}
			if ok {
				ownerUsername = principal.Username
			}
		} else {
			ownerID = "nar-addon:" + inv.Addon.Component.ID
		}
		job, _, err := s.enqueueNARWorker(ctx, inv.Addon, definition, params["input"], narWorkerEnqueueContext{
			OrganizationID: inv.OrganizationID, OwnerID: ownerID, OwnerUsername: ownerUsername, ContextScope: scope, AccessScope: inv.AccessScope, AppID: inv.AppID,
			RequestID: inv.RequestID, ClientKind: "addon", ClientName: "nar-addon/" + version,
		}, store.MutationMeta{})
		if err != nil {
			return nil, err
		}
		return map[string]any{"job": jobView(job, false)}, nil
	case "network.request":
		if !permissions["nelvi.network.request"] {
			return nil, errors.New("addon did not declare nelvi.network.request")
		}
		return s.narAddonNetworkRequest(ctx, inv, params)
	default:
		return nil, fmt.Errorf("addon host method %q is not supported", method)
	}
}

func narAddonDataIdentity(inv naddonruntime.Invocation) (scope, owner, namespace string) {
	namespace = "nar.addon." + strings.ToLower(inv.Addon.Component.ID)
	if inv.OrganizationID != "" {
		namespace += "." + strings.ToLower(inv.OrganizationID)
	}
	if inv.UserID != "" {
		return store.SettingScopeUser, inv.UserID, namespace
	}
	if inv.OrganizationID != "" {
		return store.SettingScopeOrganization, inv.OrganizationID, namespace
	}
	return store.SettingScopeSystem, "", namespace
}

func (s *Server) narAddonNetworkRequest(ctx context.Context, inv naddonruntime.Invocation, params map[string]any) (any, error) {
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
	policy.ConsumerKind, policy.ConsumerID, policy.BundleID = "addon", inv.Addon.Component.ID, inv.Addon.BundleID
	started := time.Now()
	response, auditInfo, callErr := s.network.Do(ctx, policy, networkgateway.Request{Method: input.Method, URL: input.URL, Headers: input.Headers, Body: body, SecretHeaders: input.SecretHeaders}, func(callCtx context.Context, binding networkgateway.SecretHeader) ([]byte, error) {
		meta, ok, readErr := s.secrets.MetadataByReference(ctx, binding.Reference)
		if readErr != nil {
			return nil, readErr
		}
		if !ok {
			return nil, &networkgateway.Error{Code: "NETWORK_SECRET_NOT_FOUND", Message: "referenced secret was not found", Retryable: false}
		}
		if !narAddonSecretAllowed(meta, inv) {
			return nil, &networkgateway.Error{Code: "NETWORK_SECRET_SCOPE_DENIED", Message: "secret scope does not match addon context", Retryable: false}
		}
		value, err := s.secrets.Resolve(ctx, binding.Reference, secretservice.ResolveContext{ConsumerKind: "addon", ConsumerID: inv.Addon.Component.ID, Purpose: "network.request"}, store.SecretAuditContext{OrganizationID: inv.OrganizationID, UserID: inv.UserID, RequestID: inv.RequestID, ClientKind: "addon", ClientName: "nar-addon/" + version, ConsumerKind: "addon", ConsumerID: inv.Addon.Component.ID, Purpose: "network.request", Retention: s.cfg.SecretsAuditRetention})
		if err != nil {
			return nil, &networkgateway.Error{Code: "NETWORK_SECRET_RESOLVE_FAILED", Message: "secret could not be resolved", Retryable: false, Cause: err}
		}
		return value, nil
	})
	entry := store.NetworkAuditEntry{Method: auditInfo.Method, Scheme: auditInfo.Scheme, Host: auditInfo.Host, Port: auditInfo.Port, Path: auditInfo.Path, DurationMs: time.Since(started).Milliseconds(), SecretCount: auditInfo.SecretCount}
	auditCtx := store.NetworkAuditContext{OrganizationID: inv.OrganizationID, UserID: inv.UserID, RequestID: inv.RequestID, ClientKind: "addon", ClientName: "nar-addon/" + version, ConsumerKind: "addon", ConsumerID: inv.Addon.Component.ID, BundleID: inv.Addon.BundleID, Retention: s.cfg.NetworkAuditRetention}
	if callErr != nil {
		entry.Outcome, entry.ErrorCode = "error", networkgateway.ErrorCode(callErr)
		_ = s.appendNetworkAuditAndBroadcast(entry, auditCtx)
		return nil, callErr
	}
	entry.Outcome, entry.StatusCode, entry.ResponseBytes, entry.DurationMs = "success", response.Status, response.Bytes, response.DurationMs
	_ = s.appendNetworkAuditAndBroadcast(entry, auditCtx)
	return response, nil
}

func narAddonSecretAllowed(secret store.PublicSecret, inv naddonruntime.Invocation) bool {
	sameOrg := inv.OrganizationID != "" && secret.OrganizationID == inv.OrganizationID
	switch secret.Scope {
	case store.SecretScopeSystem:
		return inv.OrganizationID == "" && inv.UserID == ""
	case store.SecretScopeOrganization:
		return sameOrg
	case store.SecretScopeBundle:
		return sameOrg && secret.ScopeID == inv.Addon.BundleID
	case store.SecretScopeAddon:
		return sameOrg && secret.ScopeID == inv.Addon.Component.ID
	default:
		return false
	}
}
