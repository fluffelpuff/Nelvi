package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"nelvi/internal/authz"
	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/protocol"
	"nelvi/internal/serviceruntime"
	"nelvi/internal/store"
)

const (
	maxAppServiceRequestBytes  = 1 << 20
	maxAppServiceResponseBytes = 1 << 20
)

var serviceContainerDNSName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

type appServicePrepareInput struct {
	AppID             string   `json:"appId"`
	AttemptedServices []string `json:"attemptedServices,omitempty"`
}

type appServiceInvokeInput struct {
	ServiceID string         `json:"serviceId"`
	Method    string         `json:"method"`
	Params    map[string]any `json:"params"`
}

type serviceInvokeEnvelope struct {
	Protocol string         `json:"protocol"`
	Type     string         `json:"type"`
	ID       string         `json:"id"`
	Method   string         `json:"method"`
	Context  map[string]any `json:"context"`
	Params   map[string]any `json:"params"`
}

type serviceInvokeResponse struct {
	Protocol string          `json:"protocol"`
	Type     string          `json:"type"`
	ID       string          `json:"id"`
	Result   json.RawMessage `json:"result"`
	Error    *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// resolveDeclaredServiceAPIMethodFor resolves a declared service dependency for
// either an app or a container service. Both caller types share the same NAR
// dependency contract, target API declaration and bilateral permission rules.
func (s *Server) resolveDeclaredServiceAPIMethodFor(caller *nar.Document, dependencies []nar.ServiceDependency, serviceID, methodID string) (narstore.ResolvedComponent, nar.ServiceAPIMethod, error) {
	var empty narstore.ResolvedComponent
	serviceID, methodID = strings.TrimSpace(serviceID), strings.TrimSpace(methodID)
	if caller == nil || !nar.ValidIdentifier(caller.ID) || !nar.ValidIdentifier(serviceID) || !nar.ValidIdentifier(methodID) {
		return empty, nar.ServiceAPIMethod{}, errors.New("invalid caller, service or method identifier")
	}
	if caller.ID == serviceID {
		return empty, nar.ServiceAPIMethod{}, errors.New("a service cannot invoke its own API")
	}
	var dependency *nar.ServiceDependency
	for i := range dependencies {
		if strings.TrimSpace(dependencies[i].ServiceID) == serviceID {
			dependency = &dependencies[i]
			break
		}
	}
	if dependency == nil {
		return empty, nar.ServiceAPIMethod{}, errors.New("service is not declared as a dependency")
	}
	methodAllowed := false
	for _, declared := range dependency.Methods {
		if strings.TrimSpace(declared) == methodID {
			methodAllowed = true
			break
		}
	}
	if !methodAllowed {
		return empty, nar.ServiceAPIMethod{}, errors.New("method is not declared by the service dependency")
	}
	target, err := s.narStore.ServiceComponent(serviceID, true)
	if err != nil || target.Document == nil || target.Document.Service == nil {
		return empty, nar.ServiceAPIMethod{}, errors.New("dependent service is not installed or enabled")
	}
	if dependency.Version != "" && dependency.Version != target.Document.Version {
		return empty, nar.ServiceAPIMethod{}, errors.New("dependent service version does not match the exact declared version")
	}
	if target.Document.Service.Execution != "container" || target.Document.Service.Container == nil || target.Document.Service.Container.APIPort == 0 {
		return empty, nar.ServiceAPIMethod{}, errors.New("dependent service does not expose a container API")
	}
	var exposed *nar.ServiceAPIMethod
	for i := range target.Document.Service.APIMethods {
		if target.Document.Service.APIMethods[i].ID == methodID {
			exposed = &target.Document.Service.APIMethods[i]
			break
		}
	}
	if exposed == nil || exposed.Permission == "" {
		return empty, nar.ServiceAPIMethod{}, errors.New("service API method is not exposed")
	}
	if !containsString(caller.Permissions, exposed.Permission) || !containsString(target.Document.Permissions, exposed.Permission) {
		return empty, nar.ServiceAPIMethod{}, errors.New("caller and target service must both declare the API permission")
	}
	return target, *exposed, nil
}

// resolveDeclaredServiceAPIMethod keeps the existing App-Service-RPC entry
// point and delegates its dependency contract to the shared resolver above.
func (s *Server) resolveDeclaredServiceAPIMethod(appID, serviceID, methodID string) (narstore.ResolvedComponent, narstore.ResolvedComponent, nar.ServiceAPIMethod, error) {
	var empty narstore.ResolvedComponent
	appID = strings.TrimSpace(appID)
	if !nar.ValidIdentifier(appID) {
		return empty, empty, nar.ServiceAPIMethod{}, errors.New("invalid app identifier")
	}
	app, err := s.narStore.AppComponent(appID, true)
	if err != nil || app.Document == nil || app.Document.App == nil {
		return empty, empty, nar.ServiceAPIMethod{}, errors.New("calling app is not an enabled NAR app")
	}
	service, method, err := s.resolveDeclaredServiceAPIMethodFor(app.Document, app.Document.App.ServiceDependencies, serviceID, methodID)
	if err != nil {
		return empty, empty, nar.ServiceAPIMethod{}, err
	}
	return app, service, method, nil
}

func (s *Server) dispatchAppServices(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	if rc.request.Method == "apps.services.prepare" {
		return s.dispatchAppServicePrepare(rc, user)
	}
	if rc.request.Method != "apps.services.invoke" {
		return dispatchResult{}, false
	}
	if user.Kind == store.PrincipalComposeVisitor || rc.request.Context == nil || strings.TrimSpace(rc.request.Context.ComposeGrant) != "" {
		return immediate(protocol.FailWith(rc.request.ID, protocol.Error{Code: "APP_SERVICE_GUEST_DENIED", Message: "Öffentliche Gast-Apps dürfen keine nservice-Container aufrufen.", Category: "permission", Retryable: false})), true
	}
	var input appServiceInvokeInput
	if err := decode(rc.request.Params, &input); err != nil {
		return immediate(invalidParams(rc.request.ID, err)), true
	}
	input.ServiceID, input.Method = strings.TrimSpace(input.ServiceID), strings.TrimSpace(input.Method)
	if input.Params == nil {
		input.Params = map[string]any{}
	}
	if !s.workspaceAppAllowed(rc.Context, rc.request.Context.AppID) {
		return immediate(consumerWorkspaceDenied(rc.request.ID)), true
	}
	app, service, apiMethod, err := s.resolveDeclaredServiceAPIMethod(rc.request.Context.AppID, input.ServiceID, input.Method)
	if err != nil {
		return immediate(protocol.FailWith(rc.request.ID, protocol.Error{Code: "APP_SERVICE_DEPENDENCY_DENIED", Message: "Service oder API-Methode ist nicht als ausführbare App-Abhängigkeit deklariert.", Category: "permission", Retryable: false})), true
	}
	authority, err := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
	if err != nil {
		return immediate(stateFailure(rc.request.ID, err)), true
	}
	if !authority.Found || !authz.DecideSnapshot(authority, apiMethod.Permission).Allowed {
		return immediate(permissionDenied(rc.request.ID, apiMethod.Permission)), true
	}
	if permission := strings.TrimSpace(app.Document.App.LaunchPermission); permission != "" && !authz.DecideSnapshot(authority, permission).Allowed {
		return immediate(permissionDenied(rc.request.ID, permission)), true
	}
	if !app.Managed && !authority.VisibleBundles[app.BundleID] {
		return immediate(protocol.FailWith(rc.request.ID, protocol.Error{Code: "APP_ORGANIZATION_DENIED", Message: "Die App ist der aktiven Organisation nicht zugeordnet.", Category: "permission"})), true
	}
	if !service.Managed && !authority.VisibleBundles[service.BundleID] {
		return immediate(protocol.FailWith(rc.request.ID, protocol.Error{Code: "SERVICE_ORGANIZATION_DENIED", Message: "Der Dienst ist der aktiven Organisation nicht zugeordnet.", Category: "permission"})), true
	}
	user = authority.User
	// Service instances belong to the organization and are managed by the
	// Core reconciliation loop, even with zero active user sessions. An app
	// cannot create, start or revive a service container by invoking it.
	instance, ok := s.serviceInstanceForScope(service, user)
	if !ok {
		return immediate(protocol.FailWith(rc.request.ID, protocol.Error{Code: "SERVICE_UNAVAILABLE", Message: "Der Organisationsdienst ist noch nicht bereit. Der Servicecontroller verwaltet den Neustart unabhängig von Apps.", Category: "unavailable", Retryable: true})), true
	}
	if rc.client == nil {
		return immediate(consumerWorkspaceDenied(rc.request.ID)), true
	}
	_, _, session, logged := rc.client.authSnapshot()
	if !logged || session.UserID != user.ID || session.OrganizationID != user.OrganizationID {
		return immediate(permissionDenied(rc.request.ID, "workspace session")), true
	}
	scope, err := s.requestWorkspaceAccessScope(rc, user)
	if err != nil {
		return immediate(permissionDenied(rc.request.ID, "workspace access")), true
	}
	delegated := serviceruntime.WorkspaceDelegation{UserID: user.ID, OrganizationID: user.OrganizationID, AppID: app.Document.ID, SessionID: session.ID, Host: rc.client.workspaceHost, Kind: s.workspaceAccessKind(rc.Context), AccessScope: scope, Permissions: []string{apiMethod.Permission}}
	if permission := strings.TrimSpace(app.Document.App.LaunchPermission); permission != "" {
		delegated.Permissions = append(delegated.Permissions, permission)
	}
	result, err := s.invokeWorkspaceService(rc.Context, instance, service, input.Method, input.Params, map[string]any{
		"appId": app.Document.ID, "organizationId": user.OrganizationID, "userId": user.ID,
		"requestId": rc.request.ID,
	}, delegated)
	if err != nil {
		return immediate(failureResponse(rc.request.ID, protocol.Error{Code: "SERVICE_CALL_FAILED", Message: err.Error(), Category: "unavailable", Retryable: true}, err)), true
	}
	return immediate(protocol.OK(rc.request.ID, result)), true
}

type preparedServiceDependency struct {
	dependency nar.ServiceDependency
	service    narstore.ResolvedComponent
}

func safeServiceError(err error) string {
	if err == nil {
		return "unbekannter Fehler"
	}
	message := strings.TrimSpace(err.Error())
	if len(message) > 512 {
		message = message[:512]
	}
	return message
}

func serviceDependencyScope(scope string, user store.PublicUser) (organizationID, userID string) {
	switch strings.TrimSpace(scope) {
	case "installation":
		return "", ""
	case "organization":
		return strings.TrimSpace(user.OrganizationID), ""
	case "user":
		return strings.TrimSpace(user.OrganizationID), strings.TrimSpace(user.ID)
	default:
		return "", ""
	}
}

// prepareAppServiceDependencies resolves every declared dependency before it
// starts any service, then starts them sequentially in a stable order. This
// keeps partially-started app windows out of the Workspace when a dependency
// is missing, disabled, incompatible or not authorized.
func (s *Server) prepareAppServiceDependencies(ctx context.Context, user store.PublicUser, appID string, attemptedServices []string) ([]map[string]any, string, error) {
	appID = strings.TrimSpace(appID)
	if !s.workspaceAppAllowed(ctx, appID) {
		return nil, "", errors.New("app is not available in this Workspace")
	}
	app, err := s.narStore.AppComponent(appID, true)
	if err != nil || app.Document == nil || app.Document.App == nil {
		return nil, "", fmt.Errorf("app %s is not installed and enabled as a NAR app", appID)
	}
	if !appAllowsTarget(app.Document.App.Targets, "workspace") {
		return nil, "", fmt.Errorf("app %s is not enabled for Workspace", appID)
	}
	authority, err := s.store.AuthorizationSnapshot(ctx, user.ID, user.OrganizationID, "")
	if err != nil {
		return nil, "", err
	}
	if !authority.Found {
		return nil, "", errors.New("invalid app service principal")
	}
	user = authority.User
	if !app.Managed && !authority.VisibleBundles[app.BundleID] {
		return nil, "", fmt.Errorf("app %s is not available to the active organization", appID)
	}
	if permission := strings.TrimSpace(app.Document.App.LaunchPermission); permission != "" && !authz.DecideSnapshot(authority, permission).Allowed {
		return nil, "", fmt.Errorf("app launch permission %s is not granted", permission)
	}
	if len(app.Document.App.ServiceDependencies) == 0 {
		return []map[string]any{}, "", nil
	}
	if s.services == nil {
		return nil, "", errors.New("service runtime is unavailable")
	}

	dependencies := append([]nar.ServiceDependency(nil), app.Document.App.ServiceDependencies...)
	sort.Slice(dependencies, func(i, j int) bool { return dependencies[i].ServiceID < dependencies[j].ServiceID })
	if len(attemptedServices) > 128 {
		return nil, "", errors.New("attemptedServices exceeds 128 entries")
	}
	attempted := make(map[string]bool, len(attemptedServices))
	for _, serviceID := range attemptedServices {
		serviceID = strings.TrimSpace(serviceID)
		if !nar.ValidIdentifier(serviceID) {
			return nil, "", fmt.Errorf("invalid attempted service identifier %q", serviceID)
		}
		attempted[serviceID] = true
	}
	resolved := make([]preparedServiceDependency, 0, len(dependencies))
	for _, dependency := range dependencies {
		select {
		case <-ctx.Done():
			return nil, "", ctx.Err()
		default:
		}
		service, serviceErr := s.narStore.ServiceComponent(dependency.ServiceID, true)
		if serviceErr != nil || service.Document == nil || service.Document.Service == nil {
			if disabled, disabledErr := s.narStore.ServiceComponent(dependency.ServiceID, false); disabledErr == nil && disabled.Document != nil {
				return nil, "", fmt.Errorf("required service %s is installed but disabled", dependency.ServiceID)
			}
			return nil, "", fmt.Errorf("required service %s is not installed; install its .nservice package or include it in the app's .nbundle", dependency.ServiceID)
		}
		if dependency.Version != "" && dependency.Version != service.Document.Version {
			return nil, "", fmt.Errorf("required service %s has version %s, but the app requires exact version %s", dependency.ServiceID, service.Document.Version, dependency.Version)
		}
		if service.Document.Service.Execution != "container" || service.Document.Service.Container == nil || service.Document.Service.Container.APIPort == 0 {
			return nil, "", fmt.Errorf("required service %s does not expose a supported container API", dependency.ServiceID)
		}
		if !service.Managed && !authority.VisibleBundles[service.BundleID] {
			return nil, "", fmt.Errorf("required service %s is not available to the active organization", dependency.ServiceID)
		}
		for _, methodID := range dependency.Methods {
			_, _, method, methodErr := s.resolveDeclaredServiceAPIMethod(appID, dependency.ServiceID, methodID)
			if methodErr != nil {
				return nil, "", fmt.Errorf("required service API %s.%s is invalid: %w", dependency.ServiceID, methodID, methodErr)
			}
			if !authz.DecideSnapshot(authority, method.Permission).Allowed {
				return nil, "", fmt.Errorf("required service permission %s is not granted", method.Permission)
			}
		}
		resolved = append(resolved, preparedServiceDependency{dependency: dependency, service: service})
	}

	// App preparation observes service health only. Installation, creation,
	// restart and retries are owned by the organization service reconciler.
	results := make([]map[string]any, 0, len(resolved))
	status := s.services.Status()
	for _, dependency := range resolved {
		select {
		case <-ctx.Done():
			return results, "", ctx.Err()
		default:
		}
		spec := dependency.service.Document.Service
		organizationID, _ := serviceDependencyScope(spec.Scope, user)
		var instance *serviceruntime.Instance
		for i := range status.Instances {
			candidate := &status.Instances[i]
			if candidate.ServiceID == dependency.dependency.ServiceID && candidate.OrganizationID == organizationID && candidate.UserID == "" && candidate.Scope == "organization" {
				instance = candidate
				break
			}
		}
		if instance == nil {
			return results, dependency.dependency.ServiceID, nil
		}
		if instance.ServiceVersion != dependency.service.Document.Version {
			return nil, "", fmt.Errorf("required service %s is not running at the required version", dependency.dependency.ServiceID)
		}
		results = append(results, map[string]any{
			"serviceId": instance.ServiceID, "version": instance.ServiceVersion,
			"instanceId": instance.ID, "state": instance.State, "scope": instance.Scope,
		})
		switch instance.State {
		case serviceruntime.StateRunning:
			continue
		case serviceruntime.StateStarting, serviceruntime.StateFailed:
			// Report pending while the independent manager recovers a failed
			// container, without allowing an App to restart it directly.
			return results, dependency.dependency.ServiceID, nil
		case serviceruntime.StateUnsupported, serviceruntime.StateStopped:
			return nil, "", fmt.Errorf("required organization service %s is not active: %s", dependency.dependency.ServiceID, instance.State)
		default:
			return nil, "", fmt.Errorf("required service %s reported unknown state %q", dependency.dependency.ServiceID, instance.State)
		}
	}
	return results, "", nil
}

func (s *Server) dispatchAppServicePrepare(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	request := rc.request
	if user.Kind == store.PrincipalComposeVisitor || (request.Context != nil && strings.TrimSpace(request.Context.ComposeGrant) != "") {
		return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "APP_SERVICE_GUEST_DENIED", Message: "Öffentliche Gast-Apps dürfen keine nservice-Container starten.", Category: "permission", Retryable: false})), true
	}
	var input appServicePrepareInput
	if err := decode(request.Params, &input); err != nil {
		return immediate(invalidParams(request.ID, err)), true
	}
	if !nar.ValidIdentifier(strings.TrimSpace(input.AppID)) {
		return immediate(invalidParams(request.ID, errors.New("appId is required and must be a valid app identifier"))), true
	}
	ctx, cancel := context.WithTimeout(rc.Context, 2*time.Minute)
	defer cancel()
	dependencies, waitingFor, err := s.prepareAppServiceDependencies(ctx, user, input.AppID, input.AttemptedServices)
	if err != nil {
		return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "APP_SERVICE_DEPENDENCY_NOT_READY", Message: safeServiceError(err), Category: "unavailable", Retryable: true})), true
	}
	return immediate(protocol.OK(request.ID, map[string]any{
		"ready": waitingFor == "", "pending": waitingFor != "", "waitingFor": waitingFor,
		"appId": strings.TrimSpace(input.AppID), "services": dependencies,
	})), true
}

const (
	maxServiceDependencyDepth = 32
	maxServiceDependencyNodes = 512
)

func (s *Server) serviceDependencyReaches(startServiceID, soughtServiceID string) (bool, error) {
	startServiceID, soughtServiceID = strings.TrimSpace(startServiceID), strings.TrimSpace(soughtServiceID)
	visited := map[string]bool{}
	nodes := 0
	var visit func(string, int) (bool, error)
	visit = func(serviceID string, depth int) (bool, error) {
		if serviceID == soughtServiceID {
			return true, nil
		}
		if depth > maxServiceDependencyDepth {
			return false, errors.New("service dependency graph exceeds the maximum depth")
		}
		if visited[serviceID] {
			return false, nil
		}
		visited[serviceID] = true
		nodes++
		if nodes > maxServiceDependencyNodes {
			return false, errors.New("service dependency graph exceeds the maximum size")
		}
		resolved, err := s.narStore.ServiceComponent(serviceID, false)
		if err != nil || resolved.Document == nil || resolved.Document.Service == nil {
			return false, nil // An absent optional dependency cannot complete a call path.
		}
		for _, dependency := range resolved.Document.Service.ServiceDependencies {
			found, err := visit(dependency.ServiceID, depth+1)
			if err != nil || found {
				return found, err
			}
		}
		return false, nil
	}
	return visit(startServiceID, 0)
}

func (s *Server) serviceInstanceForServiceCaller(service narstore.ResolvedComponent, caller serviceruntime.Instance) (serviceruntime.Instance, bool) {
	if service.Document == nil || service.Document.Service == nil || service.Document.Service.Scope != "organization" || s.services == nil || strings.TrimSpace(caller.OrganizationID) == "" {
		return serviceruntime.Instance{}, false
	}
	for _, instance := range s.services.Status().Instances {
		if instance.ServiceID == service.Document.ID && instance.ServiceVersion == service.Document.Version && instance.Execution == "container" && instance.State == serviceruntime.StateRunning && instance.Scope == "organization" && instance.OrganizationID == caller.OrganizationID && instance.UserID == "" && strings.TrimSpace(instance.ContainerName) != "" {
			return instance, true
		}
	}
	return serviceruntime.Instance{}, false
}

func (s *Server) invokeDeclaredServiceFromService(ctx context.Context, callerInstance serviceruntime.Instance, params map[string]any) (any, error) {
	if s.services == nil {
		return nil, errors.New("service runtime is unavailable")
	}
	caller, err := s.narStore.ServiceComponent(callerInstance.ServiceID, true)
	if err != nil || caller.Document == nil || caller.Document.Service == nil || caller.Document.Version != callerInstance.ServiceVersion || caller.Document.Service.Execution != "container" {
		return nil, errors.New("calling service instance no longer matches its enabled NAR component")
	}
	if caller.Document.Service.Scope != "organization" || callerInstance.Scope != "organization" || strings.TrimSpace(callerInstance.OrganizationID) == "" || strings.TrimSpace(callerInstance.UserID) != "" {
		return nil, errors.New("service-to-service invocation requires an organization-scoped service instance")
	}
	var orgCondition1 bool
	var orgReadErr1 error
	orgCondition1 = !caller.Managed
	if orgCondition1 {
		orgCondition1, orgReadErr1 = s.store.OrganizationBundleAllowed(ctx, callerInstance.OrganizationID, caller.BundleID)
		if orgReadErr1 != nil {
			return nil, orgReadErr1
		}
		orgCondition1 = !orgCondition1
	}
	if orgCondition1 {
		return nil, errors.New("calling service is no longer assigned to its organization")
	}
	serviceID, _ := params["serviceId"].(string)
	methodID, _ := params["method"].(string)
	callParams, _ := params["params"].(map[string]any)
	if callParams == nil {
		callParams = map[string]any{}
	}
	serviceID, methodID = strings.TrimSpace(serviceID), strings.TrimSpace(methodID)
	if !nar.ValidIdentifier(serviceID) || !nar.ValidIdentifier(methodID) {
		return nil, errors.New("services.invoke requires valid serviceId and method")
	}
	target, apiMethod, err := s.resolveDeclaredServiceAPIMethodFor(caller.Document, caller.Document.Service.ServiceDependencies, serviceID, methodID)
	if err != nil {
		return nil, err
	}
	var orgCondition2 bool
	var orgReadErr2 error
	orgCondition2 = callerInstance.OrganizationID != "" && !target.Managed
	if orgCondition2 {
		orgCondition2, orgReadErr2 = s.store.OrganizationBundleAllowed(ctx, callerInstance.OrganizationID, target.BundleID)
		if orgReadErr2 != nil {
			return nil, orgReadErr2
		}
		orgCondition2 = !orgCondition2
	}
	if orgCondition2 {
		return nil, errors.New("dependent service is not assigned to the caller organization")
	}
	if callerInstance.OrganizationID == "" && target.Document.Service.Scope != "installation" {
		return nil, errors.New("installation service cannot invoke an organization- or user-scoped service")
	}
	if reachable, graphErr := s.serviceDependencyReaches(serviceID, callerInstance.ServiceID); graphErr != nil {
		return nil, graphErr
	} else if reachable {
		return nil, errors.New("service-to-service invocation would create a dependency cycle")
	}
	targetInstance, ok := s.serviceInstanceForServiceCaller(target, callerInstance)
	if !ok {
		return nil, fmt.Errorf("dependent service %s is not running in the caller's permitted scope", serviceID)
	}
	callContext := map[string]any{
		"callerServiceId":  callerInstance.ServiceID,
		"callerInstanceId": callerInstance.ID,
		"organizationId":   callerInstance.OrganizationID,
		"userId":           callerInstance.UserID,
		"permission":       apiMethod.Permission,
		"requestId":        randomID("svc", 12),
	}
	if delegated, ok := serviceruntime.DelegationFromContext(ctx); ok {
		delegated.Permissions = append(append([]string(nil), delegated.Permissions...), apiMethod.Permission)
		callContext["userId"] = delegated.UserID
		callContext["appId"] = delegated.AppID
		return s.invokeWorkspaceService(ctx, targetInstance, target, methodID, callParams, callContext, delegated)
	}
	return invokeContainerService(ctx, targetInstance, target.Document.Service.Container.APIPort, methodID, callParams, callContext)
}

func (s *Server) serviceInstanceForScope(service narstore.ResolvedComponent, user store.PublicUser) (serviceruntime.Instance, bool) {
	if service.Document == nil || service.Document.Service == nil || s.services == nil {
		return serviceruntime.Instance{}, false
	}
	spec := service.Document.Service
	for _, instance := range s.services.Status().Instances {
		if instance.ServiceID != service.Document.ID || instance.ServiceVersion != service.Document.Version || instance.Execution != "container" || instance.State != serviceruntime.StateRunning || strings.TrimSpace(instance.ContainerName) == "" {
			continue
		}
		switch spec.Scope {
		case "installation":
			if instance.Scope == "installation" && instance.OrganizationID == "" && instance.UserID == "" {
				return instance, true
			}
		case "organization":
			if user.OrganizationID != "" && instance.Scope == "organization" && instance.OrganizationID == user.OrganizationID && instance.UserID == "" {
				return instance, true
			}
		case "user":
			if user.OrganizationID != "" && instance.Scope == "user" && instance.OrganizationID == user.OrganizationID && instance.UserID == user.ID {
				return instance, true
			}
		}
	}
	return serviceruntime.Instance{}, false
}

func invokeContainerService(ctx context.Context, instance serviceruntime.Instance, port uint64, method string, params, callContext map[string]any) (any, error) {
	return invokeContainerServiceWithToken(ctx, instance, port, method, params, callContext, "")
}

func invokeContainerServiceWithToken(ctx context.Context, instance serviceruntime.Instance, port uint64, method string, params, callContext map[string]any, token string) (any, error) {
	containerName := strings.TrimSpace(instance.ContainerName)
	if !serviceContainerDNSName.MatchString(containerName) || port < 1024 || port > 65535 {
		return nil, errors.New("service container endpoint is invalid")
	}
	requestID := randomID("svc", 12)
	envelope := serviceInvokeEnvelope{Protocol: "nelvi.service/1", Type: "invoke", ID: requestID, Method: method, Context: callContext, Params: params}
	body, err := json.Marshal(envelope)
	if err != nil {
		return nil, fmt.Errorf("encode service invocation: %w", err)
	}
	if len(body) > maxAppServiceRequestBytes {
		return nil, errors.New("service invocation request exceeds 1 MiB")
	}
	endpoint := "http://" + net.JoinHostPort(containerName, strconv.FormatUint(port, 10)) + "/v1/invoke"
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Host == "" || parsed.Scheme != "http" {
		return nil, errors.New("service endpoint is invalid")
	}
	requestCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("X-Nelvi-Service-Invocation", token)
	}
	client := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			Proxy:             nil, // Never use an environment proxy for internal service calls.
			DialContext:       (&net.Dialer{Timeout: 2 * time.Second, KeepAlive: 15 * time.Second}).DialContext,
			DisableKeepAlives: true,
		},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("service %s is not reachable on its private Core network", instance.ServiceID)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("service %s returned HTTP %d", instance.ServiceID, response.StatusCode)
	}
	if contentType := strings.ToLower(strings.TrimSpace(strings.Split(response.Header.Get("Content-Type"), ";")[0])); contentType != "application/json" {
		return nil, errors.New("service returned a non-JSON response")
	}
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, maxAppServiceResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read service response: %w", err)
	}
	if len(responseBody) > maxAppServiceResponseBytes {
		return nil, errors.New("service response exceeds 1 MiB")
	}
	var decoded serviceInvokeResponse
	decoder := json.NewDecoder(bytes.NewReader(responseBody))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&decoded); err != nil {
		return nil, fmt.Errorf("invalid service response: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("service response must contain exactly one JSON value")
	}
	if decoded.Protocol != "nelvi.service/1" || decoded.ID != requestID {
		return nil, errors.New("service response protocol or request id does not match")
	}
	if decoded.Type == "error" {
		message := "service reported an error"
		if decoded.Error != nil && strings.TrimSpace(decoded.Error.Message) != "" {
			message = strings.TrimSpace(decoded.Error.Message)
			if len(message) > 512 {
				message = message[:512]
			}
		}
		return nil, fmt.Errorf("service invocation failed: %s", message)
	}
	if decoded.Type != "result" || len(decoded.Result) == 0 {
		return nil, errors.New("service response must contain a result")
	}
	var result any
	if err := json.Unmarshal(decoded.Result, &result); err != nil {
		return nil, fmt.Errorf("decode service result: %w", err)
	}
	return result, nil
}
