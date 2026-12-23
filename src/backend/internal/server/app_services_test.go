package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/protocol"
	"nelvi/internal/servicecontroller"
	"nelvi/internal/serviceruntime"
	"nelvi/internal/store"
)

func TestInvokeContainerServiceUsesStandardProtocol(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/invoke" {
			t.Fatalf("unexpected service request: %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
			t.Fatalf("content type=%q", got)
		}
		var request serviceInvokeEnvelope
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		if request.Protocol != "nelvi.service/1" || request.Type != "invoke" || request.Method != "echo" || request.Params["message"] != "hello" {
			t.Fatalf("unexpected request envelope: %#v", request)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(serviceInvokeResponse{Protocol: "nelvi.service/1", Type: "result", ID: request.ID, Result: json.RawMessage(`{"message":"hello"}`)})
	}))
	defer server.Close()

	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.ParseUint(parsed.Port(), 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	result, err := invokeContainerService(context.Background(), serviceruntime.Instance{ServiceID: "com.example.echo", ContainerName: "127.0.0.1"}, port, "echo", map[string]any{"message": "hello"}, map[string]any{"appId": "com.example.client"})
	if err != nil {
		t.Fatal(err)
	}
	decoded, ok := result.(map[string]any)
	if !ok || decoded["message"] != "hello" {
		t.Fatalf("unexpected result: %#v", result)
	}
}

func TestInvokeContainerServiceDoesNotFollowRedirects(t *testing.T) {
	redirectTargetCalled := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectTargetCalled = true
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/v1/invoke", http.StatusFound)
	}))
	defer server.Close()
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.ParseUint(parsed.Port(), 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	_, err = invokeContainerService(context.Background(), serviceruntime.Instance{ServiceID: "com.example.echo", ContainerName: "127.0.0.1"}, port, "echo", map[string]any{}, map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "HTTP 302") {
		t.Fatalf("expected redirect to be rejected, got %v", err)
	}
	if redirectTargetCalled {
		t.Fatalf("service redirect was followed to %s", target.URL)
	}
}

func TestAppContextRequiresDeclaredServiceDependencyAndMethod(t *testing.T) {
	data := testStore(t)
	s, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), EventReplayCapacity: 32}, data)
	if err != nil {
		t.Fatal(err)
	}
	admin, ok := mustContextualUserRead(t, data, mustListUsers(t, data)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("admin context missing")
	}
	const appID = "com.example.service-client"
	const serviceID = "com.example.echo"
	permission := "com.example.echo.invoke"
	app := nar.NewDocument(nar.FormatApp, appID, "1.0.0", "Service Client")
	app.Permissions = []string{permission}
	app.Resources = []nar.Resource{nar.NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	app.App = &nar.AppSpec{Windows: []nar.WindowDefinition{{ID: "main", Title: "Main", UI: "ui.main", Initial: true}}, ServiceDependencies: []nar.ServiceDependency{{ServiceID: serviceID, Methods: []string{"echo"}}}}
	appRaw, err := nar.Encode(app)
	if err != nil {
		t.Fatal(err)
	}
	service := nar.NewDocument(nar.FormatService, serviceID, "1.0.0", "Echo")
	service.Permissions = []string{permission}
	service.Resources = []nar.Resource{nar.NewResource("service.main", "binary", "application/octet-stream", []byte("test-binary"))}
	service.Service = &nar.ServiceSpec{Execution: "container", Runtime: "binary", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always",
		Container:  &nar.ServiceContainerSpec{Protocol: "nelvi.service/1", NetworkPolicy: "core-only", APIPort: 7070, Files: []nar.ServiceContainerFile{{Resource: "service.main", Path: "service", Executable: true}}, Healthcheck: &nar.ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3}},
		APIMethods: []nar.ServiceAPIMethod{{ID: "echo", Permission: permission}}}
	serviceRaw, err := nar.Encode(service)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.narStore.InstallArtifact(appID+nar.ExtensionApp, appRaw); err != nil {
		t.Fatal(err)
	}
	if _, err := s.narStore.InstallArtifact(serviceID+nar.ExtensionService, serviceRaw); err != nil {
		t.Fatal(err)
	}
	if _, err := data.AssignOrganizationBundle(context.Background(), admin.OrganizationID, appID, appID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := data.AssignOrganizationBundle(context.Background(), admin.OrganizationID, serviceID, serviceID, true); err != nil {
		t.Fatal(err)
	}

	request := protocol.Request{ID: "service-call", Method: "apps.services.prepare", Params: json.RawMessage(`{"appId":"com.example.service-client"}`), Context: &protocol.ClientContext{AppID: appID}}
	if denied := s.authorizeAppContext(context.Background(), request, admin); denied != nil {
		t.Fatalf("app could not prepare its own declared dependencies: %#v", denied)
	}
	request.Params = json.RawMessage(`{"appId":"com.example.other-app"}`)
	if denied := s.authorizeAppContext(context.Background(), request, admin); denied == nil || denied.Error == nil || denied.Error.Code != "APP_SERVICE_PREPARE_DENIED" {
		t.Fatalf("app must not prepare another app's dependencies, got %#v", denied)
	}
	request.Method = "apps.services.invoke"
	request.Params = json.RawMessage(`{"serviceId":"com.example.echo","method":"echo","params":{"message":"hi"}}`)
	if denied := s.authorizeAppContext(context.Background(), request, admin); denied != nil {
		t.Fatalf("declared service dependency was denied: %#v", denied)
	}
	request.Params = json.RawMessage(`{"serviceId":"com.example.echo","method":"delete-all","params":{}}`)
	if denied := s.authorizeAppContext(context.Background(), request, admin); denied == nil || denied.Error == nil || denied.Error.Code != "APP_SERVICE_DEPENDENCY_DENIED" {
		t.Fatalf("undeclared service API method should be denied, got %#v", denied)
	}
}

type appDependencyController struct {
	mu       sync.Mutex
	statuses map[string]servicecontroller.ServiceStatus
	deploys  int
}

func (c *appDependencyController) Deploy(_ context.Context, artifact []byte, deploymentContext servicecontroller.DeploymentContext) (servicecontroller.Deployment, error) {
	doc, err := nar.Decode(artifact)
	if err != nil || doc.Service == nil {
		return servicecontroller.Deployment{}, errors.New("invalid service artifact")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deploys++
	status := servicecontroller.ServiceStatus{
		ID: doc.ID, Version: doc.Version, InstanceID: deploymentContext.InstanceID,
		Scope: doc.Service.Scope, OrganizationID: deploymentContext.OrganizationID, UserID: deploymentContext.UserID,
		ContainerID: "container-" + doc.ID, ContainerName: "service-" + strings.ReplaceAll(doc.ID, ".", "-"),
		Image: "nelvi-service:" + doc.Version, Status: "Up 1 second (healthy)", Health: "healthy", NetworkIsolation: "verified", NetworkName: "nelvi-service-test",
	}
	if c.statuses == nil {
		c.statuses = map[string]servicecontroller.ServiceStatus{}
	}
	c.statuses[status.InstanceID] = status
	return servicecontroller.Deployment{Service: status, Image: status.Image}, nil
}

func (c *appDependencyController) List(context.Context) ([]servicecontroller.ServiceStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]servicecontroller.ServiceStatus, 0, len(c.statuses))
	for _, item := range c.statuses {
		out = append(out, item)
	}
	return out, nil
}

func (c *appDependencyController) Get(_ context.Context, serviceID, instanceID string) (servicecontroller.ServiceStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	item, ok := c.statuses[instanceID]
	if !ok || item.ID != serviceID {
		return servicecontroller.ServiceStatus{}, errors.New("service instance not found")
	}
	return item, nil
}

func (c *appDependencyController) Action(_ context.Context, serviceID, instanceID, action string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	item, ok := c.statuses[instanceID]
	if !ok || item.ID != serviceID {
		return errors.New("service instance not found")
	}
	if action == "stop" {
		item.Status = "Exited (0)"
		item.Health = "stopped"
	} else {
		item.Status = "Up 1 second (healthy)"
		item.Health = "healthy"
	}
	c.statuses[instanceID] = item
	return nil
}

func (c *appDependencyController) Logs(context.Context, string, string, int) (string, error) {
	return "", nil
}

func TestPrepareAppServiceDependenciesObservesIndependentOrganizationService(t *testing.T) {
	data := testStore(t)
	srv, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), EventReplayCapacity: 32}, data)
	if err != nil {
		t.Fatal(err)
	}
	admin, ok := mustContextualUserRead(t, data, mustListUsers(t, data)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("admin context missing")
	}
	const appID = "com.example.dependency-client"
	const serviceID = "com.example.echo"
	const permission = "com.example.echo.invoke"

	app := nar.NewDocument(nar.FormatApp, appID, "1.0.0", "Dependency Client")
	app.Permissions = []string{permission}
	app.Resources = []nar.Resource{nar.NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	app.App = &nar.AppSpec{
		Windows:             []nar.WindowDefinition{{ID: "main", Title: "Main", UI: "ui.main", Initial: true}},
		ServiceDependencies: []nar.ServiceDependency{{ServiceID: serviceID, Methods: []string{"echo"}}},
	}
	appRaw, err := nar.Encode(app)
	if err != nil {
		t.Fatal(err)
	}
	service := nar.NewDocument(nar.FormatService, serviceID, "1.0.0", "Echo")
	service.Permissions = []string{permission}
	service.Resources = []nar.Resource{nar.NewResource("service.main", "binary", "application/octet-stream", []byte("service-binary"))}
	service.Service = &nar.ServiceSpec{
		Execution: "container", Runtime: "binary", Entry: "service.main", Scope: "organization",
		Start: "automatic", Restart: "always",
		Container: &nar.ServiceContainerSpec{
			Protocol: "nelvi.service/1", NetworkPolicy: "core-only", APIPort: 7070,
			Files:       []nar.ServiceContainerFile{{Resource: "service.main", Path: "service", Executable: true}},
			Healthcheck: &nar.ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3},
		},
		APIMethods: []nar.ServiceAPIMethod{{ID: "echo", Permission: permission}},
	}
	serviceRaw, err := nar.Encode(service)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.narStore.InstallArtifact(appID+nar.ExtensionApp, appRaw); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.narStore.InstallArtifact(serviceID+nar.ExtensionService, serviceRaw); err != nil {
		t.Fatal(err)
	}
	if _, err := data.AssignOrganizationBundle(context.Background(), admin.OrganizationID, appID, appID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := data.AssignOrganizationBundle(context.Background(), admin.OrganizationID, serviceID, serviceID, true); err != nil {
		t.Fatal(err)
	}
	controller := &appDependencyController{}
	srv.services = serviceruntime.New(serviceruntime.Config{Controller: controller}, srv.narStore, data, nil, srv.serviceHostCall)
	// No user App may start the service; the independent Core reconciler owns it.
	if err := srv.services.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}

	attempted := []string{}
	var payload map[string]any
	for attempt := 0; attempt < 40; attempt++ {
		params, _ := json.Marshal(appServicePrepareInput{AppID: appID, AttemptedServices: attempted})
		rc := &requestContext{
			Context: context.Background(), server: srv,
			request: protocol.Request{ID: "prepare-dependencies", Method: "apps.services.prepare", Params: params},
		}
		result, handled := srv.dispatchAppServicePrepare(rc, admin)
		if !handled {
			t.Fatal("apps.services.prepare was not handled")
		}
		if !result.response.OK || result.response.Error != nil {
			t.Fatalf("dependency preparation failed: %#v", result.response.Error)
		}
		var ok bool
		payload, ok = result.response.Result.(map[string]any)
		if !ok {
			t.Fatalf("dependency readiness was not returned: %#v", result.response.Result)
		}
		if payload["ready"] == true {
			break
		}
		waitingFor, _ := payload["waitingFor"].(string)
		if waitingFor == "" {
			t.Fatalf("pending dependency response lacks waitingFor: %#v", payload)
		}
		attempted = append(attempted, waitingFor)
		time.Sleep(10 * time.Millisecond)
	}
	if payload == nil || payload["ready"] != true {
		t.Fatalf("dependencies did not become ready: %#v", payload)
	}
	services, ok := payload["services"].([]map[string]any)
	if !ok || len(services) != 1 || services[0]["serviceId"] != serviceID || services[0]["state"] != serviceruntime.StateRunning {
		t.Fatalf("unexpected prepared services: %#v", payload["services"])
	}
	controller.mu.Lock()
	deploys := controller.deploys
	controller.mu.Unlock()
	if deploys != 1 {
		t.Fatalf("expected exactly one dependency deployment, got %d", deploys)
	}
}

func TestServiceToServiceInvocationUsesDeclaredDependencyAndPermissions(t *testing.T) {
	data := testStore(t)
	srv, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), EventReplayCapacity: 32}, data)
	if err != nil {
		t.Fatal(err)
	}
	const callerID = "com.example.worker"
	const targetID = "com.example.store"
	const permission = "com.example.store.invoke"
	caller := nar.NewDocument(nar.FormatService, callerID, "1.0.0", "Worker")
	caller.Permissions = []string{"nelvi.services.invoke", permission}
	caller.Resources = []nar.Resource{nar.NewResource("service.main", "binary", "application/octet-stream", []byte("worker"))}
	caller.Service = &nar.ServiceSpec{Execution: "container", Runtime: "binary", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always",
		Container:           &nar.ServiceContainerSpec{Protocol: "nelvi.service/1", NetworkPolicy: "core-only", APIPort: 7071, Files: []nar.ServiceContainerFile{{Resource: "service.main", Path: "service", Executable: true}}, Healthcheck: &nar.ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3}},
		APIMethods:          []nar.ServiceAPIMethod{{ID: "callback", Permission: permission}},
		ServiceDependencies: []nar.ServiceDependency{{ServiceID: targetID, Version: "1.0.0", Methods: []string{"put"}}}}
	target := nar.NewDocument(nar.FormatService, targetID, "1.0.0", "Store")
	target.Permissions = []string{permission}
	target.Resources = []nar.Resource{nar.NewResource("service.main", "binary", "application/octet-stream", []byte("store"))}
	target.Service = &nar.ServiceSpec{Execution: "container", Runtime: "binary", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always",
		Container:  &nar.ServiceContainerSpec{Protocol: "nelvi.service/1", NetworkPolicy: "core-only", APIPort: 7072, Files: []nar.ServiceContainerFile{{Resource: "service.main", Path: "service", Executable: true}}, Healthcheck: &nar.ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3}},
		APIMethods: []nar.ServiceAPIMethod{{ID: "put", Permission: permission}}}
	for _, doc := range []*nar.Document{caller, target} {
		raw, encodeErr := nar.Encode(doc)
		if encodeErr != nil {
			t.Fatal(encodeErr)
		}
		if _, installErr := srv.narStore.InstallArtifact(doc.ID+nar.ExtensionService, raw); installErr != nil {
			t.Fatal(installErr)
		}
	}
	admin, ok := mustContextualUserRead(t, data, mustListUsers(t, data)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("admin context missing")
	}
	if _, err := data.AssignOrganizationBundle(context.Background(), admin.OrganizationID, callerID, callerID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := data.AssignOrganizationBundle(context.Background(), admin.OrganizationID, targetID, targetID, true); err != nil {
		t.Fatal(err)
	}
	srv.services = serviceruntime.New(serviceruntime.Config{}, srv.narStore, data, nil, srv.serviceHostCall)
	instance := serviceruntime.Instance{ID: "instance-worker", ServiceID: callerID, ServiceVersion: "1.0.0", Execution: "container", Scope: "organization", OrganizationID: admin.OrganizationID}

	if _, err := srv.serviceHostCall(context.Background(), instance, "services.invoke", map[string]any{"serviceId": targetID, "method": "missing", "params": map[string]any{}}); err == nil || !strings.Contains(err.Error(), "method is not declared") {
		t.Fatalf("undeclared target method must be rejected before lookup, got %v", err)
	}
	if _, err := srv.serviceHostCall(context.Background(), instance, "services.invoke", map[string]any{"serviceId": targetID, "method": "put", "params": map[string]any{"key": "value"}}); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("declared service dependency should resolve then report unavailable target, got %v", err)
	}

	// A reverse dependency would make this call part of a service cycle.
	targetWithCycle := *target
	targetWithCycle.Permissions = []string{permission, "nelvi.services.invoke"}
	targetServiceSpec := *target.Service
	targetServiceSpec.ServiceDependencies = []nar.ServiceDependency{{ServiceID: callerID, Version: "1.0.0", Methods: []string{"callback"}}}
	targetWithCycle.Service = &targetServiceSpec
	targetWithCycleRaw, err := nar.Encode(&targetWithCycle)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.narStore.InstallArtifact(targetID+nar.ExtensionService, targetWithCycleRaw); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.serviceHostCall(context.Background(), instance, "services.invoke", map[string]any{"serviceId": targetID, "method": "put", "params": map[string]any{}}); err == nil || !strings.Contains(err.Error(), "dependency cycle") {
		t.Fatalf("cyclic service dependency must be rejected, got %v", err)
	}

	callerWithoutPermission := *caller
	callerWithoutPermission.Permissions = []string{"nelvi.services.invoke"}
	callerWithoutPermissionSpec := *caller.Service
	callerWithoutPermissionSpec.APIMethods = nil
	callerWithoutPermission.Service = &callerWithoutPermissionSpec
	callerWithoutPermissionRaw, err := nar.Encode(&callerWithoutPermission)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.narStore.InstallArtifact(callerID+nar.ExtensionService, callerWithoutPermissionRaw); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.serviceHostCall(context.Background(), instance, "services.invoke", map[string]any{"serviceId": targetID, "method": "put", "params": map[string]any{}}); err == nil || !strings.Contains(err.Error(), "permission") {
		t.Fatalf("caller missing target API permission must be rejected, got %v", err)
	}
	callerWithoutCapability := *caller
	callerWithoutCapability.Permissions = []string{permission}
	if _, err := nar.Encode(&callerWithoutCapability); err == nil {
		t.Fatal("NAR accepted serviceDependencies without nelvi.services.invoke")
	}
}

type serviceToServiceController struct {
	mu        sync.Mutex
	statuses  map[string]servicecontroller.ServiceStatus
	container string
}

func (c *serviceToServiceController) Deploy(_ context.Context, artifact []byte, deploymentContext servicecontroller.DeploymentContext) (servicecontroller.Deployment, error) {
	doc, err := nar.Decode(artifact)
	if err != nil || doc.Service == nil {
		return servicecontroller.Deployment{}, errors.New("invalid service artifact")
	}
	status := servicecontroller.ServiceStatus{
		ID: doc.ID, Version: doc.Version, InstanceID: deploymentContext.InstanceID,
		Scope: doc.Service.Scope, OrganizationID: deploymentContext.OrganizationID, UserID: deploymentContext.UserID,
		ContainerID: "container-" + doc.ID, ContainerName: c.container,
		Image: "nelvi-service:test", Status: "Up 1 second (healthy)", Health: "healthy", NetworkIsolation: "verified", NetworkName: "service-test",
	}
	c.mu.Lock()
	if c.statuses == nil {
		c.statuses = map[string]servicecontroller.ServiceStatus{}
	}
	c.statuses[status.InstanceID] = status
	c.mu.Unlock()
	return servicecontroller.Deployment{Service: status, Image: status.Image}, nil
}

func (c *serviceToServiceController) List(context.Context) ([]servicecontroller.ServiceStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	items := make([]servicecontroller.ServiceStatus, 0, len(c.statuses))
	for _, status := range c.statuses {
		items = append(items, status)
	}
	return items, nil
}

func (c *serviceToServiceController) Get(_ context.Context, serviceID, instanceID string) (servicecontroller.ServiceStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	status, ok := c.statuses[instanceID]
	if !ok || status.ID != serviceID {
		return servicecontroller.ServiceStatus{}, errors.New("service instance not found")
	}
	return status, nil
}

func (c *serviceToServiceController) Action(_ context.Context, serviceID, instanceID, action string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	status, ok := c.statuses[instanceID]
	if !ok || status.ID != serviceID {
		return errors.New("service instance not found")
	}
	if action == "stop" {
		status.Status, status.Health = "Exited (0)", "stopped"
	}
	c.statuses[instanceID] = status
	return nil
}

func (c *serviceToServiceController) Logs(context.Context, string, string, int) (string, error) {
	return "", nil
}

func TestServiceToServiceInvocationUsesExistingContainerProtocol(t *testing.T) {
	data := testStore(t)
	srv, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), EventReplayCapacity: 32}, data)
	if err != nil {
		t.Fatal(err)
	}
	const callerID = "com.example.worker"
	const targetID = "com.example.store"
	const permission = "com.example.store.invoke"
	var observedContext map[string]any
	targetHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request serviceInvokeEnvelope
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode service request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if request.Protocol != "nelvi.service/1" || request.Type != "invoke" || request.Method != "put" {
			t.Errorf("unexpected service request: %#v", request)
		}
		observedContext = request.Context
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(serviceInvokeResponse{Protocol: "nelvi.service/1", Type: "result", ID: request.ID, Result: json.RawMessage(`{"stored":true}`)})
	}))
	defer targetHTTP.Close()
	parsed, err := url.Parse(targetHTTP.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.ParseUint(parsed.Port(), 10, 16)
	if err != nil {
		t.Fatal(err)
	}

	caller := nar.NewDocument(nar.FormatService, callerID, "1.0.0", "Worker")
	caller.Permissions = []string{"nelvi.services.invoke", permission}
	caller.Resources = []nar.Resource{nar.NewResource("service.main", "binary", "application/octet-stream", []byte("worker"))}
	caller.Service = &nar.ServiceSpec{Execution: "container", Runtime: "binary", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always",
		Container:           &nar.ServiceContainerSpec{Protocol: "nelvi.service/1", NetworkPolicy: "core-only", APIPort: 7071, Files: []nar.ServiceContainerFile{{Resource: "service.main", Path: "service", Executable: true}}, Healthcheck: &nar.ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3}},
		ServiceDependencies: []nar.ServiceDependency{{ServiceID: targetID, Version: "1.0.0", Methods: []string{"put"}}}}
	target := nar.NewDocument(nar.FormatService, targetID, "1.0.0", "Store")
	target.Permissions = []string{permission}
	target.Resources = []nar.Resource{nar.NewResource("service.main", "binary", "application/octet-stream", []byte("store"))}
	target.Service = &nar.ServiceSpec{Execution: "container", Runtime: "binary", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always",
		Container:  &nar.ServiceContainerSpec{Protocol: "nelvi.service/1", NetworkPolicy: "core-only", APIPort: port, Files: []nar.ServiceContainerFile{{Resource: "service.main", Path: "service", Executable: true}}, Healthcheck: &nar.ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3}},
		APIMethods: []nar.ServiceAPIMethod{{ID: "put", Permission: permission}}}
	for _, doc := range []*nar.Document{caller, target} {
		raw, encodeErr := nar.Encode(doc)
		if encodeErr != nil {
			t.Fatal(encodeErr)
		}
		if _, installErr := srv.narStore.InstallArtifact(doc.ID+nar.ExtensionService, raw); installErr != nil {
			t.Fatal(installErr)
		}
	}
	admin, ok := mustContextualUserRead(t, data, mustListUsers(t, data)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("admin context missing")
	}
	for _, id := range []string{callerID, targetID} {
		if _, err := data.AssignOrganizationBundle(context.Background(), admin.OrganizationID, id, id, true); err != nil {
			t.Fatal(err)
		}
	}
	controller := &serviceToServiceController{container: "127.0.0.1"}
	srv.services = serviceruntime.New(serviceruntime.Config{Controller: controller}, srv.narStore, data, nil, srv.serviceHostCall)
	if _, err := srv.services.StartAsync(context.Background(), targetID, admin.OrganizationID, ""); err != nil {
		t.Fatal(err)
	}
	var targetInstance serviceruntime.Instance
	ready := false
	for attempt := 0; attempt < 100; attempt++ {
		for _, instance := range srv.services.Status().Instances {
			if instance.ServiceID == targetID && instance.State == serviceruntime.StateRunning {
				targetInstance, ready = instance, true
				break
			}
		}
		if ready {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !ready {
		t.Fatalf("target service did not become ready: %#v", srv.services.Status().Instances)
	}

	callerInstance := serviceruntime.Instance{ID: "caller-instance", ServiceID: callerID, ServiceVersion: "1.0.0", Execution: "container", Scope: "organization", OrganizationID: admin.OrganizationID}
	result, err := srv.serviceHostCall(context.Background(), callerInstance, "services.invoke", map[string]any{"serviceId": targetID, "method": "put", "params": map[string]any{"key": "answer", "value": 42}})
	if err != nil {
		t.Fatal(err)
	}
	decoded, ok := result.(map[string]any)
	if !ok || decoded["stored"] != true {
		t.Fatalf("unexpected service-to-service result: %#v", result)
	}
	if observedContext["callerServiceId"] != callerID || observedContext["callerInstanceId"] != callerInstance.ID || observedContext["organizationId"] != admin.OrganizationID || observedContext["permission"] != permission {
		t.Fatalf("service call context was not propagated correctly: %#v (target instance %s)", observedContext, targetInstance.ID)
	}
	if _, err := data.AssignOrganizationBundle(context.Background(), admin.OrganizationID, targetID, targetID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.serviceHostCall(context.Background(), callerInstance, "services.invoke", map[string]any{"serviceId": targetID, "method": "put", "params": map[string]any{}}); err == nil || !strings.Contains(err.Error(), "not assigned") {
		t.Fatalf("service-to-service call must recheck the target organization assignment, got %v", err)
	}
}
