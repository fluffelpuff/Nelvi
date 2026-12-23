package server

import (
	"nelvi/internal/authz"
	"nelvi/internal/lockservice"

	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"nelvi/internal/addonruntime"
	"nelvi/internal/coremodel"
	"nelvi/internal/networkgateway"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

func (s *Server) dispatchAddons(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	switch rc.request.Method {
	case "addons.status":
		permissionAuthority1, permissionAuthorityErr1 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr1 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr1)), true
		}
		if !permissionAuthority1.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority1.User
		if !authz.DecideSnapshot(permissionAuthority1, "nelvi.addons.read").Allowed {
			return immediate(permissionDenied(rc.request.ID, "nelvi.addons.read")), true
		}
		snapshot := s.currentRegistry().Snapshot()
		auditCount, err := s.store.AddonAuditCountForOrganization(rc, user.OrganizationID)
		if err != nil {
			return immediate(stateFailure(rc.request.ID, err)), true
		}
		return immediate(protocol.OK(rc.request.ID, map[string]any{"runtime": s.addons.Status(), "addons": snapshot.Addons, "auditRecords": auditCount})), true
	case "addons.health":
		permissionAuthority2, permissionAuthorityErr2 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr2 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr2)), true
		}
		if !permissionAuthority2.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority2.User
		if !authz.DecideSnapshot(permissionAuthority2, "nelvi.addons.read").Allowed {
			return immediate(permissionDenied(rc.request.ID, "nelvi.addons.read")), true
		}
		ctx, cancel := context.WithTimeout(rc.Context, 3*time.Second)
		defer cancel()
		if err := s.addons.Health(ctx); err != nil {
			return immediate(failureResponse(rc.request.ID, protocol.Error{Code: "ADDON_RUNTIME_UNHEALTHY", Message: err.Error(), Category: "application", Retryable: true}, err)), true
		}
		return immediate(protocol.OK(rc.request.ID, map[string]any{"status": "ok", "runtime": s.addons.Status()})), true
	case "addons.audit.list":
		permissionAuthority3, permissionAuthorityErr3 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr3 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr3)), true
		}
		if !permissionAuthority3.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority3.User
		if !authz.DecideSnapshot(permissionAuthority3, "nelvi.addons.read").Allowed {
			return immediate(permissionDenied(rc.request.ID, "nelvi.addons.read")), true
		}
		permissionAuthority4, permissionAuthorityErr4 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr4 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr4)), true
		}
		if !permissionAuthority4.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority4.User
		if !authz.DecideSnapshot(permissionAuthority4, "nelvi.audit.read").Allowed {
			return immediate(permissionDenied(rc.request.ID, "nelvi.audit.read")), true
		}
		var input struct {
			Limit int `json:"limit"`
		}
		if len(rc.request.Params) > 0 {
			if err := decode(rc.request.Params, &input); err != nil {
				return immediate(invalidParams(rc.request.ID, err)), true
			}
		}
		if input.Limit < 0 || input.Limit > 1000 {
			return immediate(invalidParams(rc.request.ID, fmt.Errorf("limit muss zwischen 0 und 1000 liegen"))), true
		}
		items, err := s.store.ListAddonAuditForOrganization(rc, user.OrganizationID, input.Limit)
		if err != nil {
			return immediate(stateFailure(rc.request.ID, err)), true
		}
		auditCount, err := s.store.AddonAuditCountForOrganization(rc, user.OrganizationID)
		if err != nil {
			return immediate(stateFailure(rc.request.ID, err)), true
		}
		return immediate(protocol.OK(rc.request.ID, map[string]any{"items": items, "total": auditCount})), true
	default:
		return dispatchResult{}, false
	}
}

func (s *Server) executeAddonRegisteredCommand(rc *requestContext, user store.PublicUser, registeredAddonID string, command coremodel.CommandDefinition, input map[string]any, meta store.MutationMeta) protocol.Response {
	requestID := rc.request.ID
	reg := s.currentRegistry()
	addon, ok := reg.Addon(registeredAddonID)
	if !ok {
		return protocol.FailWith(requestID, protocol.Error{Code: "ADDON_NOT_FOUND", Message: "Registriertes Addon wurde nicht gefunden.", Category: "internal", Retryable: false})
	}
	bundleInfo, ok := reg.Bundle(addon.Source.ID)
	if !ok || strings.TrimSpace(bundleInfo.Path) == "" {
		return protocol.FailWith(requestID, protocol.Error{Code: "ADDON_BUNDLE_UNAVAILABLE", Message: "Bundle-Pfad des Addons ist nicht verfügbar.", Category: "internal", Retryable: false})
	}

	ctx, unlock, lockErr := s.lockAddonIdempotency(rc.Context, meta)
	if lockErr != nil {
		return lockFailure(requestID, lockErr)
	}
	defer unlock()
	if raw, replay, err := s.store.IdempotencyReplay(ctx, meta); replay || err != nil {
		if errors.Is(err, store.ErrIdempotencyConflict) {
			return idempotencyConflictResponse(requestID)
		}
		if err != nil {
			return applicationError(requestID, "ADDON_IDEMPOTENCY_FAILED", err)
		}
		var result any
		if err := json.Unmarshal(raw, &result); err != nil {
			return applicationError(requestID, "ADDON_REPLAY_DECODE_FAILED", err)
		}
		return protocol.OK(requestID, result)
	}

	started := time.Now()
	invocation := addonruntime.Invocation{
		BundleRoot: bundleInfo.Path,
		Addon:      addon.Definition,
		CommandID:  command.ID,
		RequestID:  requestID,
		Input:      input,
		Context: map[string]any{
			"user":     map[string]any{"id": user.ID, "username": user.Username, "kind": user.Kind},
			"client":   map[string]any{"kind": rc.client.clientInfo.Kind, "name": rc.client.clientName},
			"bundleId": addon.Source.ID,
			"addonId":  addon.Definition.ID,
			"traceId":  rc.traceID,
		},
	}
	result, invokeErr := s.addons.Invoke(ctx, invocation, func(ctx context.Context, method string, params map[string]any) (any, error) {
		switch method {
		case "network.request":
			return s.executeAddonNetworkHostCall(ctx, rc, user, addon.Definition, addon.Source.ID, params)
		default:
			return nil, fmt.Errorf("host method %s is not allowed", method)
		}
	})
	if invokeErr != nil {
		code := addonErrorCode(invokeErr)
		_ = s.appendAddonAuditAndBroadcast("error", time.Since(started).Milliseconds(), code, s.addonAuditContext(rc, user, command.ID, addon.Definition.ID, addon.Source.ID))
		return failureResponse(requestID, protocol.Error{Code: code, Message: invokeErr.Error(), Category: "application", Retryable: code == "ADDON_TIMEOUT" || code == "ADDON_RUNTIME_UNAVAILABLE"}, invokeErr)
	}

	if ctx.Err() != nil {
		return guardFailure(requestID, lockservice.ContextError(ctx))
	}
	audit := store.CommandAuditContext{OrganizationID: user.OrganizationID, UserID: user.ID, Username: user.Username, CommandID: command.ID, RequestID: requestID, TraceID: rc.traceID, ClientKind: rc.client.clientInfo.Kind, ClientName: rc.client.clientName, Retention: s.cfg.CommandAuditRetention}
	raw, _, err := s.store.RunCommandTransaction(ctx, meta, audit, func(tx store.CommandTx) (any, error) {
		value := result.Value
		if len(command.Output.Fields) > 0 {
			if err := coremodel.ValidateObject(command.Output, toMap(value)); err != nil {
				return nil, &commandBoundaryError{response: protocol.FailWith(requestID, protocol.Error{Code: "COMMAND_OUTPUT_INVALID", Message: "Addon-Ergebnis verletzt sein registriertes Output-Schema.", Category: "internal", Retryable: false, Details: validationDetails(err)})}
			}
		}
		for _, eventID := range command.Emits {
			event, found := reg.Event(eventID)
			if !found {
				return nil, &commandBoundaryError{response: protocol.FailWith(requestID, protocol.Error{Code: "COMMAND_EVENT_NOT_FOUND", Message: "Addon-Command referenziert ein nicht verfügbares Event.", Category: "internal", Retryable: false, Details: map[string]any{"event": eventID}})}
			}
			if err := coremodel.ValidateObject(event.Definition.Payload, toMap(value)); err != nil {
				return nil, &commandBoundaryError{response: protocol.FailWith(requestID, protocol.Error{Code: "EVENT_PAYLOAD_INVALID", Message: "Addon-Ergebnis verletzt das Event-Schema.", Category: "internal", Retryable: false, Details: validationDetails(err)})}
			}
			if err := tx.Emit(eventID, value); err != nil {
				return nil, err
			}
		}
		return value, nil
	})
	if err != nil {
		code := "ADDON_COMMIT_FAILED"
		var boundaryErr *commandBoundaryError
		if errors.As(err, &boundaryErr) {
			_ = s.appendAddonAuditAndBroadcast("error", result.Duration.Milliseconds(), boundaryErr.response.Error.Code, s.addonAuditContext(rc, user, command.ID, addon.Definition.ID, addon.Source.ID))
			return boundaryErr.response
		}
		if errors.Is(err, store.ErrIdempotencyConflict) {
			return idempotencyConflictResponse(requestID)
		}
		_ = s.appendAddonAuditAndBroadcast("error", result.Duration.Milliseconds(), code, s.addonAuditContext(rc, user, command.ID, addon.Definition.ID, addon.Source.ID))
		return applicationError(requestID, code, err)
	}
	var stored any
	if err := json.Unmarshal(raw, &stored); err != nil {
		return applicationError(requestID, "ADDON_RESULT_DECODE_FAILED", err)
	}
	_ = s.appendAddonAuditAndBroadcast("success", result.Duration.Milliseconds(), "", s.addonAuditContext(rc, user, command.ID, addon.Definition.ID, addon.Source.ID))
	s.flushOutbox()
	return protocol.OK(requestID, stored)
}

func (s *Server) executeAddonNetworkHostCall(ctx context.Context, rc *requestContext, user store.PublicUser, addon coremodel.AddonDefinition, bundleID string, params map[string]any) (any, error) {
	registered, ok := s.currentRegistry().NetworkPolicy(bundleID)
	if !ok {
		return nil, errors.New("bundle has no network policy")
	}
	if !containsString(addon.Permissions, registered.Definition.Permission) {
		return nil, errors.New("addon did not declare the bundle network permission")
	}
	var input struct {
		Method        string                        `json:"method"`
		URL           string                        `json:"url"`
		Headers       map[string]string             `json:"headers"`
		Body          string                        `json:"body"`
		BodyBase64    string                        `json:"bodyBase64"`
		SecretHeaders []networkgateway.SecretHeader `json:"secretHeaders"`
	}
	raw, _ := json.Marshal(params)
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, err
	}
	if input.Body != "" && input.BodyBase64 != "" {
		return nil, errors.New("body and bodyBase64 are mutually exclusive")
	}
	body := []byte(input.Body)
	if input.BodyBase64 != "" {
		decoded, err := base64.StdEncoding.DecodeString(input.BodyBase64)
		if err != nil {
			return nil, err
		}
		body = decoded
	}
	consumer := networkConsumer{Kind: "addon", ID: addon.ID, BundleID: bundleID, InstallationID: s.bundleInstallationID(bundleID)}
	response, auditInfo, callErr := s.network.Do(ctx, gatewayPolicy(consumer, registered.Definition), networkgateway.Request{Method: input.Method, URL: input.URL, Headers: input.Headers, Body: body, SecretHeaders: input.SecretHeaders}, func(callCtx context.Context, binding networkgateway.SecretHeader) ([]byte, error) {
		meta, ok, readErr := s.secrets.MetadataByReference(ctx, binding.Reference)
		if readErr != nil {
			return nil, readErr
		}
		if !ok {
			return nil, &networkgateway.Error{Code: "NETWORK_SECRET_NOT_FOUND", Message: "referenziertes Secret wurde nicht gefunden", Retryable: false}
		}
		if !secretAllowedForConsumer(meta, consumer) {
			return nil, &networkgateway.Error{Code: "NETWORK_SECRET_SCOPE_DENIED", Message: "Secret-Scope passt nicht zum Addon", Retryable: false}
		}
		value, err := s.secrets.Resolve(ctx, binding.Reference, secretResolveContext(consumer, ""), s.secretAuditContext(rc, user))
		if err != nil {
			return nil, &networkgateway.Error{Code: "NETWORK_SECRET_RESOLVE_FAILED", Message: "Secret konnte nicht serverseitig aufgelöst werden", Retryable: false, Cause: err}
		}
		return value, nil
	})
	entry := store.NetworkAuditEntry{Method: auditInfo.Method, Scheme: auditInfo.Scheme, Host: auditInfo.Host, Port: auditInfo.Port, Path: auditInfo.Path, SecretCount: auditInfo.SecretCount}
	if callErr != nil {
		entry.Outcome = "error"
		entry.ErrorCode = networkgateway.ErrorCode(callErr)
		_ = s.appendNetworkAuditAndBroadcast(entry, s.networkAuditContext(rc, user, consumer))
		return nil, callErr
	}
	entry.Outcome = "success"
	entry.StatusCode = response.Status
	entry.ResponseBytes = response.Bytes
	entry.DurationMs = response.DurationMs
	_ = s.appendNetworkAuditAndBroadcast(entry, s.networkAuditContext(rc, user, consumer))
	return response, nil
}

func (s *Server) addonAuditContext(rc *requestContext, user store.PublicUser, commandID, addonID, bundleID string) store.AddonAuditContext {
	return store.AddonAuditContext{OrganizationID: user.OrganizationID, UserID: user.ID, Username: user.Username, RequestID: rc.request.ID, CommandID: commandID, AddonID: addonID, BundleID: bundleID, Retention: s.cfg.AddonAuditRetention}
}

func (s *Server) lockAddonIdempotency(ctx context.Context, meta store.MutationMeta) (context.Context, func(), error) {
	if strings.TrimSpace(meta.Key) == "" || strings.TrimSpace(meta.Scope) == "" {
		return ctx, func() {}, nil
	}
	key := "addon-idempotency\x00" + meta.Scope + "\x00" + meta.Key
	guard, err := s.locks.Acquire(ctx, key)
	if err != nil {
		return nil, nil, err
	}
	return guard.Context(), guard.Release, nil
}

func containsString(values []string, value string) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}
func addonErrorCode(err error) string {
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "php runtime unavailable"):
		return "ADDON_RUNTIME_UNAVAILABLE"
	case strings.Contains(text, "timeout"), strings.Contains(text, "deadline exceeded"), strings.Contains(text, "cancelled"):
		return "ADDON_TIMEOUT"
	case strings.Contains(text, "protocol"), strings.Contains(text, "invalid jsonl"), strings.Contains(text, "message type"):
		return "ADDON_PROTOCOL_ERROR"
	default:
		return "ADDON_EXECUTION_FAILED"
	}
}
