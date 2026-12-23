package server

import (
	"nelvi/internal/authz"

	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"nelvi/internal/nar"
	"nelvi/internal/protocol"
	secretservice "nelvi/internal/secrets"
	"nelvi/internal/serviceruntime"
	"nelvi/internal/store"
)

func (s *Server) serviceHostCall(ctx context.Context, instance serviceruntime.Instance, method string, params map[string]any) (any, error) {
	resolved, err := s.narStore.ServiceComponent(instance.ServiceID, true)
	if err != nil || resolved.Document == nil || resolved.Document.Service == nil {
		return nil, errors.New("service component is no longer available")
	}
	if instance.OrganizationID != "" && !resolved.Managed {
		allowed, err := s.store.OrganizationBundleAllowed(ctx, instance.OrganizationID, resolved.BundleID)
		if err != nil {
			return nil, err
		}
		if !allowed {
			return nil, errors.New("service is no longer assigned to its organization")
		}
	}
	delegated, hasDelegation := serviceruntime.DelegationFromContext(ctx)
	var delegatedUser store.PublicUser
	if hasDelegation {
		if instance.OrganizationID != delegated.OrganizationID {
			return nil, errors.New("service delegation organization mismatch")
		}
		delegatedUser, err = s.validateServiceWorkspace(ctx, delegated, resolved)
		if err != nil {
			return nil, err
		}
		ctx = adminWorkspaceContext(ctx, delegated.Kind == "admin")
	}
	permissions := map[string]bool{}
	for _, permission := range resolved.Document.Permissions {
		permissions[permission] = true
	}
	method = strings.TrimSpace(method)
	if strings.HasPrefix(method, "files.") {
		if !permissions["nelvi.files.use"] {
			return nil, errors.New("service did not declare nelvi.files.use")
		}
		return s.serviceFileHostCall(ctx, instance, method, params)
	}
	switch method {
	case "data.get":
		key, _ := params["key"].(string)
		key = strings.TrimSpace(key)
		if key == "" {
			return nil, errors.New("data.get requires key")
		}
		scope, owner, namespace := serviceDataIdentity(instance)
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
		scope, owner, namespace := serviceDataIdentity(instance)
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
		scope, owner, namespace := serviceDataIdentity(instance)
		if err := s.store.DeleteSetting(ctx, scope, owner, namespace, key); err != nil {
			return nil, err
		}
		return map[string]any{"deleted": true}, nil
	case "services.invoke":
		if !permissions["nelvi.services.invoke"] {
			return nil, errors.New("service did not declare nelvi.services.invoke")
		}
		return s.invokeDeclaredServiceFromService(ctx, instance, params)
	case "config.get":
		values, missing, invalid, err := s.serviceConfigValues(ctx, instance, *resolved.Document.Service, false)
		if err != nil {
			return nil, err
		}
		if len(missing) > 0 || len(invalid) > 0 {
			return nil, fmt.Errorf("service configuration is incomplete or invalid: missing=%s invalid=%s", strings.Join(missing, ","), strings.Join(invalid, ","))
		}
		return map[string]any{"values": values}, nil
	case "secrets.resolve":
		alias, _ := params["alias"].(string)
		alias = strings.TrimSpace(alias)
		if !nar.ValidIdentifier(alias) || !serviceSecretDeclared(*resolved.Document.Service, alias) {
			return nil, errors.New("service secret alias is not declared")
		}
		bindings, err := s.serviceSecretBindings(ctx, instance)
		if err != nil {
			return nil, err
		}
		secretID := bindings[alias]
		if secretID == "" {
			return nil, fmt.Errorf("service secret %q is not configured", alias)
		}
		encoding := "utf8"
		if rawEncoding, exists := params["encoding"]; exists && rawEncoding != nil {
			requestedEncoding, ok := rawEncoding.(string)
			if !ok {
				return nil, errors.New("secrets.resolve encoding must be a string")
			}
			encoding = strings.ToLower(strings.TrimSpace(requestedEncoding))
			if encoding == "" {
				encoding = "utf8"
			}
		}
		if encoding != "utf8" && encoding != "base64" {
			return nil, errors.New("secrets.resolve encoding must be utf8 or base64")
		}
		secret, ok, readErr := s.store.SecretByIDForOrganization(ctx, instance.OrganizationID, secretID)
		if readErr != nil {
			return nil, readErr
		}
		if !ok || secret.Scope != store.SecretScopeOrganization || secret.ScopeID != "" {
			return nil, errors.New("service secret binding is unavailable")
		}
		if s.secrets == nil {
			return nil, errors.New("Nelvi Secrets Service is unavailable")
		}
		plain, err := s.secrets.Resolve(ctx, secret.Reference, secretservice.ResolveContext{ConsumerKind: "service", ConsumerID: instance.ServiceID, Purpose: "secrets.resolve:" + alias}, store.SecretAuditContext{
			OrganizationID: instance.OrganizationID, UserID: instance.UserID, RequestID: instance.ID,
			ClientKind: "service", ClientName: "nservice/" + instance.ServiceID, ConsumerKind: "service", ConsumerID: instance.ServiceID,
			Purpose: "secrets.resolve:" + alias, Retention: s.cfg.SecretsAuditRetention,
		})
		if err != nil {
			return nil, err
		}
		if encoding == "utf8" {
			if !utf8.Valid(plain) {
				clear(plain)
				return nil, errors.New("service secret is not valid UTF-8; request base64 encoding")
			}
			value := string(plain)
			clear(plain)
			return map[string]any{"value": value, "encoding": "utf8"}, nil
		}
		value := base64.StdEncoding.EncodeToString(plain)
		clear(plain)
		return map[string]any{"value": value, "encoding": "base64"}, nil
	case "notification.create":
		if !permissions["nelvi.notifications.create"] {
			return nil, errors.New("service did not declare nelvi.notifications.create")
		}
		title, _ := params["title"].(string)
		body, _ := params["body"].(string)
		tone, _ := params["tone"].(string)
		items, err := s.createNotifications(ctx, notificationCreateContext{OrganizationID: instance.OrganizationID, UserID: instance.UserID, BundleID: instance.BundleID, ComponentID: instance.ServiceID, Title: title, Body: body, Tone: tone})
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
		if !(strings.HasPrefix(topic, instance.ServiceID+".") || strings.HasPrefix(topic, instance.BundleID+".")) {
			return nil, errors.New("service may only publish namespaced bundle/service events")
		}
		event, err := s.publishEvent("", topic, instance.OrganizationID, params["data"])
		if err != nil {
			return nil, err
		}
		return map[string]any{"eventId": event.ID, "cursor": event.Cursor}, nil
	case "worker.start":
		workerID, _ := params["workerId"].(string)
		definition, ok := findComponentWorker(resolved.Document, strings.TrimSpace(workerID))
		if !ok {
			return nil, fmt.Errorf("worker %q not found in service", workerID)
		}
		ownerID := instance.UserID
		ownerUsername := ""
		if ownerID != "" {
			principal, ok, readErr := s.store.UserByID(ctx, ownerID)
			if readErr != nil {
				return nil, readErr
			}
			if ok {
				ownerUsername = principal.Username
			}
		} else {
			ownerID = "nar-service:" + instance.ID
		}
		accessScope, appID := "", ""
		if hasDelegation {
			ownerID, ownerUsername = delegatedUser.ID, delegatedUser.Username
			accessScope, appID = delegated.AccessScope, delegated.AppID
		}
		job, _, err := s.enqueueNARWorker(ctx, resolved, definition, params["input"], narWorkerEnqueueContext{
			AccessScope: accessScope, AppID: appID, DelegatedPermissions: delegated.Permissions,
			OrganizationID: instance.OrganizationID, OwnerID: ownerID, OwnerUsername: ownerUsername, ContextScope: instance.Scope,
			RequestID: instance.ID, ClientKind: "service", ClientName: "nar-service/" + version,
		}, store.MutationMeta{})
		if err != nil {
			return nil, err
		}
		return map[string]any{"job": jobView(job, false)}, nil
	case "network.request":
		// NAR services are network-denied by policy. They may only use the
		// explicitly exposed Core host-call protocol; the Core must not become
		// a proxy to the Internet or to other containers on their behalf.
		return nil, errors.New("network access is disabled for nservice components")
	default:
		return nil, fmt.Errorf("service host method %q is not supported", method)
	}
}

func serviceDataIdentity(instance serviceruntime.Instance) (scope, owner, namespace string) {
	namespace = "nar.service." + strings.ToLower(instance.ServiceID)
	if instance.OrganizationID != "" {
		namespace += "." + strings.ToLower(instance.OrganizationID)
	}
	switch instance.Scope {
	case "user":
		return store.SettingScopeUser, instance.UserID, namespace
	case "organization":
		return store.SettingScopeOrganization, instance.OrganizationID, namespace
	default:
		return store.SettingScopeSystem, "", namespace
	}
}

func (s *Server) dispatchServices(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	request := rc.request
	switch request.Method {
	case "nar.services.config.get":
		permissionAuthority1, permissionAuthorityErr1 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr1 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr1)), true
		}
		if !permissionAuthority1.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority1.User
		if !authz.DecideSnapshot(permissionAuthority1, "nelvi.organizations.read").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.organizations.read")), true
		}
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		instance, found, scopeErr := s.serviceInstanceForUser(rc.Context, user, strings.TrimSpace(input.ID))
		if scopeErr != nil {
			return immediate(stateFailure(request.ID, scopeErr)), true
		}
		if !found {
			return immediate(notFound(request.ID, "SERVICE_NOT_FOUND", "Serviceinstanz nicht gefunden.")), true
		}
		if _, denied := s.serviceOrganizationTarget(rc.Context, user, instance.OrganizationID, false); denied != nil {
			return immediate(*withRequestID(denied, request.ID)), true
		}
		resolved, err := s.narStore.ServiceComponent(instance.ServiceID, true)
		if err != nil || resolved.Document == nil || resolved.Document.Service == nil {
			return immediate(notFound(request.ID, "SERVICE_NOT_FOUND", "Service wurde nicht gefunden.")), true
		}
		values, missing, invalid, err := s.serviceConfigValues(rc.Context, instance, *resolved.Document.Service, true)
		if err != nil {
			return immediate(applicationError(request.ID, "SERVICE_CONFIG_READ_FAILED", err)), true
		}
		return immediate(protocol.OK(request.ID, ServiceConfigView{ID: instance.ID, Schema: serviceConfigSchemaView(resolved.Document.Service.Configuration), Values: values, MissingRequired: missing, InvalidKeys: invalid})), true
	case "nar.services.config.set":
		permissionAuthority2, permissionAuthorityErr2 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr2 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr2)), true
		}
		if !permissionAuthority2.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority2.User
		if !authz.DecideSnapshot(permissionAuthority2, "nelvi.organizations.manage").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.organizations.manage")), true
		}
		var input struct {
			ID     string         `json:"id"`
			Values map[string]any `json:"values"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		instance, found, scopeErr := s.serviceInstanceForUser(rc.Context, user, strings.TrimSpace(input.ID))
		if scopeErr != nil {
			return immediate(stateFailure(request.ID, scopeErr)), true
		}
		if !found {
			return immediate(notFound(request.ID, "SERVICE_NOT_FOUND", "Serviceinstanz nicht gefunden.")), true
		}
		if _, denied := s.serviceOrganizationTarget(rc.Context, user, instance.OrganizationID, true); denied != nil {
			return immediate(*withRequestID(denied, request.ID)), true
		}
		resolved, err := s.narStore.ServiceComponent(instance.ServiceID, true)
		if err != nil || resolved.Document == nil || resolved.Document.Service == nil {
			return immediate(notFound(request.ID, "SERVICE_NOT_FOUND", "Service wurde nicht gefunden.")), true
		}
		values, err := s.saveServiceConfig(rc.Context, instance, *resolved.Document.Service, input.Values)
		if err != nil {
			return immediate(failureResponse(request.ID, protocol.Error{Code: "SERVICE_CONFIG_INVALID", Message: err.Error(), Category: "validation", Retryable: false}, err)), true
		}
		return immediate(protocol.OK(request.ID, ServiceConfigValuesView{ID: instance.ID, Values: values})), true
	case "nar.services.secrets.bindings":
		permissionAuthority3, permissionAuthorityErr3 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr3 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr3)), true
		}
		if !permissionAuthority3.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority3.User
		if !authz.DecideSnapshot(permissionAuthority3, "nelvi.organizations.read").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.organizations.read")), true
		}
		if !authz.DecideSnapshot(permissionAuthority3, "nelvi.secrets.read").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.secrets.read")), true
		}
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		instance, found, scopeErr := s.serviceInstanceForUser(rc.Context, user, strings.TrimSpace(input.ID))
		if scopeErr != nil {
			return immediate(stateFailure(request.ID, scopeErr)), true
		}
		if !found {
			return immediate(notFound(request.ID, "SERVICE_NOT_FOUND", "Serviceinstanz nicht gefunden.")), true
		}
		if _, denied := s.serviceOrganizationTarget(rc.Context, user, instance.OrganizationID, false); denied != nil {
			return immediate(*withRequestID(denied, request.ID)), true
		}
		resolved, err := s.narStore.ServiceComponent(instance.ServiceID, true)
		if err != nil || resolved.Document == nil || resolved.Document.Service == nil {
			return immediate(notFound(request.ID, "SERVICE_NOT_FOUND", "Service wurde nicht gefunden.")), true
		}
		bindings, err := s.serviceSecretBindings(rc.Context, instance)
		if err != nil {
			return immediate(applicationError(request.ID, "SERVICE_SECRET_BINDINGS_READ_FAILED", err)), true
		}
		view, readErr := serviceSecretBindingsView(rc.Context, *resolved.Document.Service, bindings, s.store, instance.OrganizationID)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		return immediate(protocol.OK(request.ID, ServiceSecretBindingsView{ID: instance.ID, Bindings: view, MissingRequired: serviceMissingRequiredSecrets(*resolved.Document.Service, bindings)})), true
	case "nar.services.secrets.bind":
		permissionAuthority5, permissionAuthorityErr5 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr5 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr5)), true
		}
		if !permissionAuthority5.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority5.User
		if !authz.DecideSnapshot(permissionAuthority5, "nelvi.organizations.manage").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.organizations.manage")), true
		}
		if !authz.DecideSnapshot(permissionAuthority5, "nelvi.secrets.manage").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.secrets.manage")), true
		}
		var input struct {
			ID       string `json:"id"`
			Alias    string `json:"alias"`
			SecretID string `json:"secretId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		instance, found, scopeErr := s.serviceInstanceForUser(rc.Context, user, strings.TrimSpace(input.ID))
		if scopeErr != nil {
			return immediate(stateFailure(request.ID, scopeErr)), true
		}
		if !found {
			return immediate(notFound(request.ID, "SERVICE_NOT_FOUND", "Serviceinstanz nicht gefunden.")), true
		}
		if _, denied := s.serviceOrganizationTarget(rc.Context, user, instance.OrganizationID, true); denied != nil {
			return immediate(*withRequestID(denied, request.ID)), true
		}
		resolved, err := s.narStore.ServiceComponent(instance.ServiceID, true)
		if err != nil || resolved.Document == nil || resolved.Document.Service == nil {
			return immediate(notFound(request.ID, "SERVICE_NOT_FOUND", "Service wurde nicht gefunden.")), true
		}
		input.Alias, input.SecretID = strings.TrimSpace(input.Alias), strings.TrimSpace(input.SecretID)
		bindings, secretFound, err := s.bindServiceSecret(rc.Context, instance, *resolved.Document.Service, input.Alias, input.SecretID)
		if err != nil {
			if strings.Contains(err.Error(), "not declared") {
				return immediate(invalidParams(request.ID, err)), true
			}
			return immediate(applicationError(request.ID, "SERVICE_SECRET_BIND_FAILED", err)), true
		}
		if !secretFound {
			return immediate(notFound(request.ID, "SECRET_NOT_FOUND", "Organisations-Secret wurde nicht gefunden.")), true
		}
		view, readErr := serviceSecretBindingsView(rc.Context, *resolved.Document.Service, bindings, s.store, instance.OrganizationID)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		return immediate(protocol.OK(request.ID, ServiceSecretBindingsView{ID: instance.ID, Bindings: view, MissingRequired: serviceMissingRequiredSecrets(*resolved.Document.Service, bindings)})), true
	case "nar.services.list":
		permissionAuthority7, permissionAuthorityErr7 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr7 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr7)), true
		}
		if !permissionAuthority7.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority7.User
		if !authz.DecideSnapshot(permissionAuthority7, "nelvi.background.read").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.background.read")), true
		}
		// Read through the existing NService reconciler. Package installation
		// wakes it asynchronously, so a refresh immediately after install must
		// not return an older cached set of definitions or instances.
		// Reconcile only schedules Docker activation; it never waits for a build.
		if err := s.services.Reconcile(rc.Context); err != nil {
			return immediate(applicationError(request.ID, "SERVICE_RECONCILE_FAILED", err)), true
		}
		status, scopeErr := s.serviceStatusForUser(rc.Context, user)
		if scopeErr != nil {
			return immediate(stateFailure(request.ID, scopeErr)), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"runtime": status, "php": s.servicePHP.Status()})), true
	case "nar.services.inspect":
		permissionAuthority8, permissionAuthorityErr8 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr8 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr8)), true
		}
		if !permissionAuthority8.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority8.User
		if !authz.DecideSnapshot(permissionAuthority8, "nelvi.background.read").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.background.read")), true
		}
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		instance, allowed, scopeErr := s.serviceInstanceForUser(rc.Context, user, strings.TrimSpace(input.ID))
		if scopeErr != nil {
			return immediate(stateFailure(request.ID, scopeErr)), true
		}
		if !allowed {
			return immediate(notFound(request.ID, "SERVICE_NOT_FOUND", "Serviceinstanz nicht gefunden.")), true
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		details, err := s.services.ContainerDiagnostics(ctx, instance.ID)
		if err != nil {
			return immediate(applicationError(request.ID, "SERVICE_INSPECT_FAILED", err)), true
		}
		return immediate(protocol.OK(request.ID, details)), true
	case "nar.services.logs":
		if denied := s.refreshActor(rc.Context, &user, request.ID); denied != nil {
			return immediate(*denied), true
		}
		if !technicalAdmin(user) {
			return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
		}
		var input struct {
			ID   string `json:"id"`
			Tail int    `json:"tail"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		instance, allowed, scopeErr := s.serviceInstanceForUser(rc.Context, user, strings.TrimSpace(input.ID))
		if scopeErr != nil {
			return immediate(stateFailure(request.ID, scopeErr)), true
		}
		if !allowed {
			return immediate(notFound(request.ID, "SERVICE_NOT_FOUND", "Serviceinstanz nicht gefunden.")), true
		}
		if input.Tail == 0 {
			input.Tail = 100
		}
		if input.Tail < 1 || input.Tail > 2000 {
			return immediate(invalidParams(request.ID, errors.New("tail must be between 1 and 2000"))), true
		}
		if instance.State == serviceruntime.StateFailed && instance.ContainerID == "" && instance.LastError != "" {
			return immediate(protocol.OK(request.ID, map[string]any{
				"id": instance.ID, "logs": "", "tail": input.Tail,
				"containerObserved": false, "lastError": instance.LastError,
			})), true
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		logs, err := s.services.ContainerLogs(ctx, instance.ID, input.Tail)
		if err != nil {
			return immediate(applicationError(request.ID, "SERVICE_LOGS_FAILED", err)), true
		}
		if len(logs) > 65536 {
			logs = logs[len(logs)-65536:]
		}
		return immediate(protocol.OK(request.ID, map[string]any{"id": instance.ID, "logs": logs, "tail": input.Tail})), true
	case "nar.services.start":
		if denied := s.refreshActor(rc.Context, &user, request.ID); denied != nil {
			return immediate(*denied), true
		}
		if !technicalAdmin(user) {
			return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
		}
		var input struct {
			ServiceID      string `json:"serviceId"`
			OrganizationID string `json:"organizationId"`
			UserID         string `json:"userId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		resolved, err := s.narStore.ServiceComponent(strings.TrimSpace(input.ServiceID), true)
		if err != nil || resolved.Document == nil || resolved.Document.Service == nil {
			return immediate(notFound(request.ID, "SERVICE_NOT_FOUND", "Service wurde nicht gefunden.")), true
		}
		organizationID := strings.TrimSpace(input.OrganizationID)
		userID := strings.TrimSpace(input.UserID)
		switch resolved.Document.Service.Scope {
		case "installation":
			organizationID, userID = "", ""
		case "organization":
			if organizationID == "" {
				organizationID = user.OrganizationID
			}
			var orgCondition1 bool
			var orgReadErr1 error
			orgCondition1, orgReadErr1 = s.organizationScopeAllowed(rc.Context, user, organizationID)
			if orgReadErr1 != nil {
				return immediate(stateFailure(request.ID, orgReadErr1)), true
			}
			orgCondition1 = !orgCondition1
			if orgCondition1 {
				orgCondition1 = !platformRootAdmin(user)
			}
			if orgCondition1 {
				return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
			}
			_, ok, readErr := s.store.OrganizationByID(rc.Context, organizationID)
			if readErr != nil {
				return immediate(stateFailure(request.ID, readErr)), true
			}
			if !ok {
				return immediate(notFound(request.ID, "ORGANIZATION_NOT_FOUND", "Organisation wurde nicht gefunden.")), true
			}
			userID = ""
		case "user":
			if organizationID == "" {
				organizationID = user.OrganizationID
			}
			if userID == "" {
				userID = user.ID
			}
			var orgCondition2 bool
			var orgReadErr2 error
			orgCondition2, orgReadErr2 = s.organizationScopeAllowed(rc.Context, user, organizationID)
			if orgReadErr2 != nil {
				return immediate(stateFailure(request.ID, orgReadErr2)), true
			}
			orgCondition2 = !orgCondition2
			if !orgCondition2 {
				orgCondition2, orgReadErr2 = s.principalScopeAllowed(rc.Context, user, userID)
				if orgReadErr2 != nil {
					return immediate(stateFailure(request.ID, orgReadErr2)), true
				}
				orgCondition2 = !orgCondition2
			}
			if orgCondition2 {
				return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
			}
		default:
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "SERVICE_SCOPE_INVALID", Message: "Service-Scope ist ungültig.", Category: "validation", Retryable: false})), true
		}
		item, err := s.services.Start(rc.Context, input.ServiceID, organizationID, userID)
		if err != nil {
			return immediate(applicationError(request.ID, "SERVICE_START_FAILED", err)), true
		}
		return immediate(protocol.OK(request.ID, item)), true
	case "nar.services.stop":
		if denied := s.refreshActor(rc.Context, &user, request.ID); denied != nil {
			return immediate(*denied), true
		}
		if !technicalAdmin(user) {
			return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
		}
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		instance, found, scopeErr := s.serviceInstanceForUser(rc.Context, user, strings.TrimSpace(input.ID))
		if scopeErr != nil {
			return immediate(stateFailure(request.ID, scopeErr)), true
		}
		if !found {
			return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
		}
		for _, candidate := range s.services.Status().Instances {
			if candidate.ID != instance.ID || !candidate.Automatic {
				continue
			}
			if resolved, resolveErr := s.narStore.ServiceComponent(instance.ServiceID, true); resolveErr == nil && resolved.Managed {
				return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "NAR_MANAGED_SERVICE_LOCKED", Message: "Automatischer Service wird durch System/Deployment verwaltet und kann nicht angehalten werden.", Category: "conflict", Retryable: false})), true
			}
		}
		s.revokeSystemSurfacesForInstance(instance.ID)
		item, err := s.services.Stop(rc.Context, input.ID)
		if err != nil {
			return immediate(applicationError(request.ID, "SERVICE_STOP_FAILED", err)), true
		}
		return immediate(protocol.OK(request.ID, item)), true
	case "nar.services.restart":
		if denied := s.refreshActor(rc.Context, &user, request.ID); denied != nil {
			return immediate(*denied), true
		}
		if !technicalAdmin(user) {
			return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
		}
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		_, found, scopeErr := s.serviceInstanceForUser(rc.Context, user, strings.TrimSpace(input.ID))
		if scopeErr != nil {
			return immediate(stateFailure(request.ID, scopeErr)), true
		}
		if !found {
			return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
		}
		s.revokeSystemSurfacesForInstance(strings.TrimSpace(input.ID))
		item, err := s.services.Restart(rc.Context, input.ID)
		if err != nil {
			return immediate(applicationError(request.ID, "SERVICE_RESTART_FAILED", err)), true
		}
		return immediate(protocol.OK(request.ID, item)), true
	default:
		return dispatchResult{}, false
	}
}

// serviceOrganizationTarget keeps ordinary organization admins inside their
// assigned organization tree while allowing the platform-root administrator
// to administer service instances across organizations from the Admin Center.
func (s *Server) serviceOrganizationTarget(ctx context.Context, user store.PublicUser, requested string, manage bool) (string, *protocol.Response) {
	if denied := s.refreshActor(ctx, &user, ""); denied != nil {
		return "", denied
	}
	id := strings.TrimSpace(requested)
	if platformRootAdmin(user) && id != "" {
		_, ok, readErr := s.store.OrganizationByID(ctx, id)
		if readErr != nil {
			r := stateFailure("", readErr)
			return "", &r
		}
		if !ok {
			r := notFound("", "ORGANIZATION_NOT_FOUND", "Organisation wurde nicht gefunden.")
			return "", &r
		}
		return id, nil
	}
	return s.organizationTarget(ctx, user, id, manage)
}

func (s *Server) serviceStatusForUser(ctx context.Context, user store.PublicUser) (serviceruntime.Status, error) {
	authority, err := s.actorAuthority(ctx, user)
	if err != nil {
		return serviceruntime.Status{}, err
	}
	if !authority.Found {
		return serviceruntime.Status{}, nil
	}
	user = authority.User
	status := s.services.Status()
	instances := make([]serviceruntime.Instance, 0, len(status.Instances))
	counts := map[string]int{}
	for _, instance := range status.Instances {
		if instance.OrganizationID != "" && !platformRootAdmin(user) && !authority.AccessibleOrganizations[instance.OrganizationID] {
			continue
		}
		instances = append(instances, instance)
		counts[instance.State]++
	}
	status.Instances = instances
	status.Counts = counts
	return status, nil
}

func (s *Server) serviceInstanceForUser(ctx context.Context, user store.PublicUser, id string) (serviceruntime.Instance, bool, error) {
	authority, err := s.actorAuthority(ctx, user)
	if err != nil || !authority.Found {
		return serviceruntime.Instance{}, false, err
	}
	user = authority.User
	id = strings.TrimSpace(id)
	for _, instance := range s.services.Status().Instances {
		if instance.ID != id {
			continue
		}
		if instance.OrganizationID != "" && !platformRootAdmin(user) && !authority.AccessibleOrganizations[instance.OrganizationID] {
			return serviceruntime.Instance{}, false, nil
		}
		return instance, true, nil
	}
	return serviceruntime.Instance{}, false, nil
}
