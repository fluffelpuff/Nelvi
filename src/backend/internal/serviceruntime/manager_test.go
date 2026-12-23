package serviceruntime

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/persistence"
	"nelvi/internal/protocol"
	"nelvi/internal/servicecontroller"
	"nelvi/internal/store"
)

type fakeExecutor struct {
	mu        sync.Mutex
	callbacks []string
	calls     chan string
}

func (f *fakeExecutor) Supports(runtime string) bool { return runtime == "php" }
func (f *fakeExecutor) Invoke(_ context.Context, inv Invocation, _ HostCall) (any, error) {
	f.mu.Lock()
	f.callbacks = append(f.callbacks, inv.Callback)
	f.mu.Unlock()
	if f.calls != nil {
		select {
		case f.calls <- inv.Callback:
		default:
		}
	}
	return map[string]any{"ok": true}, nil
}

type fakeContainerController struct {
	artifact []byte
	context  servicecontroller.DeploymentContext
	status   servicecontroller.ServiceStatus
	actions  []string
}

func (f *fakeContainerController) Deploy(_ context.Context, artifact []byte, deploymentContext servicecontroller.DeploymentContext) (servicecontroller.Deployment, error) {
	f.artifact = append([]byte(nil), artifact...)
	f.context = deploymentContext
	f.status = servicecontroller.ServiceStatus{ID: "com.example.sync", Version: "1.0.0", InstanceID: deploymentContext.InstanceID, Scope: "organization", OrganizationID: deploymentContext.OrganizationID, ContainerID: "container-1", ContainerName: "service-1", Image: "nelvi-service:1", Status: "Up 1 second (healthy)", NetworkName: "nelvi-svc-net-test", Health: "healthy", NetworkIsolation: "verified"}
	return servicecontroller.Deployment{Service: f.status, Image: f.status.Image}, nil
}
func (f *fakeContainerController) List(context.Context) ([]servicecontroller.ServiceStatus, error) {
	if f.status.ID == "" {
		return nil, nil
	}
	return []servicecontroller.ServiceStatus{f.status}, nil
}
func (f *fakeContainerController) Get(_ context.Context, serviceID, instanceID string) (servicecontroller.ServiceStatus, error) {
	if f.status.ID != serviceID || f.status.InstanceID != instanceID {
		return servicecontroller.ServiceStatus{}, errors.New("not found")
	}
	return f.status, nil
}
func (f *fakeContainerController) Action(_ context.Context, serviceID, instanceID, action string) error {
	f.actions = append(f.actions, action)
	if action == "remove" {
		f.status = servicecontroller.ServiceStatus{}
		return nil
	}
	if action == "stop" {
		f.status.Status = "Exited (0)"
		f.status.Health = "stopped"
	} else {
		f.status.Status = "Up 1 second (healthy)"
		f.status.Health = "healthy"
	}
	return nil
}
func (f *fakeContainerController) Logs(context.Context, string, string, int) (string, error) {
	return "", nil
}

func TestContainerServiceUsesControllerAndPerInstanceCoreToken(t *testing.T) {
	ns, repo := testDependencies(t)
	spec := nar.ServiceSpec{Execution: "container", Runtime: "php", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always", Container: &nar.ServiceContainerSpec{Protocol: "nelvi.service/1", NetworkPolicy: "core-only", Files: []nar.ServiceContainerFile{{Resource: "service.main", Path: "main.php"}}, Healthcheck: &nar.ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3}}}
	inst := installServiceBundle(t, ns, spec)
	if _, err := repo.AssignOrganizationBundle(context.Background(), store.DefaultOrganizationID, inst.ID, inst.BundleID, true); err != nil {
		t.Fatal(err)
	}
	controller := &fakeContainerController{}
	called := false
	m := New(Config{Controller: controller}, ns, repo, nil, func(_ context.Context, instance Instance, method string, params map[string]any) (any, error) {
		called = true
		if instance.ServiceID != "com.example.sync" || method != "data.get" {
			t.Fatalf("unexpected host call: %#v %s", instance, method)
		}
		return map[string]any{"found": false}, nil
	})
	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	var status Status
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		status = m.Status()
		if len(status.Instances) == 1 && status.Instances[0].State == StateRunning {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(status.Instances) != 1 || status.Instances[0].State != StateRunning {
		t.Fatalf("container service did not become running: %#v", status.Instances)
	}
	if len(controller.artifact) == 0 || len(controller.context.ServiceToken) < 32 || !controller.context.StartNow {
		t.Fatalf("controller deployment context incomplete: %#v", controller.context)
	}
	if got, err := nar.Decode(controller.artifact); err != nil || got.ID != "com.example.sync" {
		t.Fatalf("controller did not receive the original .nservice artifact: id=%v err=%v", got, err)
	}
	if _, err := m.HostCall(context.Background(), controller.context.ServiceToken, "data.get", map[string]any{"key": "sample"}); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("service Core host call was not dispatched")
	}
	if _, err := m.HostCall(context.Background(), "not-a-valid-service-token-at-all-000000", "data.get", map[string]any{}); !errors.Is(err, ErrInvalidServiceToken) {
		t.Fatalf("invalid service token accepted: %v", err)
	}
	if _, err := m.Stop(context.Background(), status.Instances[0].ID); err != nil {
		t.Fatal(err)
	}
	if len(controller.actions) != 1 || controller.actions[0] != "stop" {
		t.Fatalf("controller did not receive stop action: %#v", controller.actions)
	}
	if _, err := m.HostCall(context.Background(), controller.context.ServiceToken, "data.get", map[string]any{}); !errors.Is(err, ErrInvalidServiceToken) {
		t.Fatalf("stopped service token remained valid: %v", err)
	}
	oldToken := controller.context.ServiceToken
	if restarted, err := m.Restart(context.Background(), status.Instances[0].ID); err != nil || restarted.State != StateRunning {
		t.Fatalf("stopped service must be redeployed with a new token: state=%v err=%v", restarted.State, err)
	}
	if controller.context.ServiceToken == oldToken {
		t.Fatal("stopped service was restarted with its revoked token")
	}
	if _, err := m.HostCall(context.Background(), oldToken, "data.get", map[string]any{}); !errors.Is(err, ErrInvalidServiceToken) {
		t.Fatal("revoked token was accepted after fresh deployment")
	}
	if _, err := m.HostCall(context.Background(), controller.context.ServiceToken, "data.get", map[string]any{}); err != nil {
		t.Fatalf("new deployment credential was not activated: %v", err)
	}
}

func installServiceBundle(t *testing.T, ns *narstore.Store, spec nar.ServiceSpec) narstore.Installation {
	t.Helper()
	service := nar.NewDocument(nar.FormatService, "com.example.sync", "1.0.0", "Example Sync")
	service.Resources = []nar.Resource{nar.NewResource("service.main", "php", "application/x-httpd-php", []byte("<?php"))}
	service.Service = &spec
	embedded, err := nar.Embed(service)
	if err != nil {
		t.Fatal(err)
	}
	bundle := nar.NewDocument(nar.FormatBundle, "com.example.product", "1.0.0", "Example Product")
	bundle.Bundle = &nar.BundleSpec{Components: []nar.EmbeddedComponent{embedded}}
	raw, err := nar.Encode(bundle)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := ns.Install("example.nbundle", raw)
	if err != nil {
		t.Fatal(err)
	}
	return inst
}

func testDependencies(t *testing.T) (*narstore.Store, persistence.Repository) {
	t.Helper()
	ns, err := narstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo, _, err := store.Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	return ns, repo
}

func TestAutomaticInstallationServiceStartsAndStopsWhenBundleDisabled(t *testing.T) {
	ns, repo := testDependencies(t)
	inst := installServiceBundle(t, ns, nar.ServiceSpec{Runtime: "php", Entry: "service.main", Scope: "installation", Start: "automatic", Restart: "on-failure", CallbackTimeoutMs: 1000})
	exec := &fakeExecutor{}
	m := New(Config{allowLegacyCallback: true}, ns, repo, exec, nil)
	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	status := m.Status()
	if len(status.Instances) != 1 || status.Instances[0].State != StateRunning {
		t.Fatalf("unexpected service status: %#v", status)
	}
	if status.Instances[0].Automatic != true {
		t.Fatal("automatic service was not marked automatic")
	}
	if _, err := ns.SetEnabled(context.Background(), inst.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := m.Status().Instances; len(got) != 0 {
		t.Fatalf("disabled bundle left service instances behind: %#v", got)
	}
}

func TestProductionManagerDisablesLegacyCallbackExecution(t *testing.T) {
	ns, repo := testDependencies(t)
	installServiceBundle(t, ns, nar.ServiceSpec{Runtime: "php", Entry: "service.main", Scope: "installation", Start: "automatic", Restart: "never"})
	exec := &fakeExecutor{}
	m := New(Config{}, ns, repo, exec, nil)
	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	status := m.Status()
	if len(status.Definitions) != 1 || status.Definitions[0].Supported {
		t.Fatalf("production manager advertised legacy callback runtime as supported: %#v", status.Definitions)
	}
	if len(status.Instances) != 1 || status.Instances[0].State != StateUnsupported {
		t.Fatalf("legacy callback service was not held back: %#v", status.Instances)
	}
	if status.Instances[0].LastError != "legacy callback execution is disabled until isolated service containers are available" {
		t.Fatalf("unexpected legacy callback status error %q", status.Instances[0].LastError)
	}
	if len(exec.callbacks) != 0 {
		t.Fatalf("legacy service callback ran in the Core process: %#v", exec.callbacks)
	}
}

func TestContainerServiceIsNotRunByLegacyCallbackExecutor(t *testing.T) {
	ns, repo := testDependencies(t)
	spec := nar.ServiceSpec{
		Execution: "container", Runtime: "php", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always",
		Container: &nar.ServiceContainerSpec{Protocol: "nelvi.service/1", NetworkPolicy: "core-only", Files: []nar.ServiceContainerFile{{Resource: "service.main", Path: "main.php"}}, Healthcheck: &nar.ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3}},
	}
	inst := installServiceBundle(t, ns, spec)
	if _, err := repo.AssignOrganizationBundle(context.Background(), store.DefaultOrganizationID, inst.ID, inst.BundleID, true); err != nil {
		t.Fatal(err)
	}
	exec := &fakeExecutor{}
	m := New(Config{}, ns, repo, exec, nil)
	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	var status Status
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		status = m.Status()
		if len(status.Instances) == 1 && status.Instances[0].State == StateUnsupported {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(status.Instances) != 1 || status.Instances[0].State != StateUnsupported {
		t.Fatalf("container service was not held back from the callback executor: %#v", status.Instances)
	}
	if status.Instances[0].LastError != "container service execution is not available in this build" {
		t.Fatalf("unexpected container service status error %q", status.Instances[0].LastError)
	}
	if len(exec.callbacks) != 0 {
		t.Fatalf("container service was executed by legacy callback executor: %#v", exec.callbacks)
	}
}

func TestUserScopedServiceRequiresOrganizationBundleAssignment(t *testing.T) {
	ns, repo := testDependencies(t)
	inst := installServiceBundle(t, ns, nar.ServiceSpec{Runtime: "php", Entry: "service.main", Scope: "user", Start: "automatic", Restart: "never", CallbackTimeoutMs: 1000})
	exec := &fakeExecutor{}
	m := New(Config{allowLegacyCallback: true}, ns, repo, exec, nil)
	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(m.Status().Instances) != 0 {
		t.Fatal("user-scoped service started before the bundle was assigned to an organization")
	}
	if _, err := repo.AssignOrganizationBundle(context.Background(), store.DefaultOrganizationID, inst.ID, inst.BundleID, true); err != nil {
		t.Fatal(err)
	}
	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	items := m.Status().Instances
	if len(items) != 1 {
		t.Fatalf("expected one user-scoped service instance, got %#v", items)
	}
	users := mustListUsers(t, repo)
	if len(users) != 1 || items[0].UserID != users[0].ID || items[0].OrganizationID != store.DefaultOrganizationID {
		t.Fatalf("wrong user service context: %#v", items[0])
	}
}

func TestServiceTimerAndEventCallbacks(t *testing.T) {
	ns, repo := testDependencies(t)
	installServiceBundle(t, ns, nar.ServiceSpec{
		Runtime: "php", Entry: "service.main", Scope: "installation", Start: "automatic", Restart: "never", CallbackTimeoutMs: 1000,
		Timers:        []nar.ServiceTimer{{ID: "poll", EveryMs: 1000, Handler: "poll"}},
		Subscriptions: []nar.ServiceSubscription{{Event: "com.example.product.changed", Handler: "onChanged"}},
	})
	exec := &fakeExecutor{calls: make(chan string, 16)}
	m := New(Config{TimerResolution: time.Millisecond, allowLegacyCallback: true}, ns, repo, exec, nil)
	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	m.HandleEvent(protocol.Event{Topic: "com.example.product.changed", Data: map[string]any{"x": 1}})
	deadline := time.After(time.Second)
	for {
		select {
		case cb := <-exec.calls:
			if cb == "onChanged" {
				goto eventDone
			}
		case <-deadline:
			t.Fatal("event callback was not invoked")
		}
	}

eventDone:
	m.mu.Lock()
	for _, item := range m.instances {
		item.nextTimers["poll"] = time.Now().Add(-time.Millisecond)
	}
	m.mu.Unlock()
	m.tick(time.Now())
	deadline = time.After(time.Second)
	for {
		select {
		case cb := <-exec.calls:
			if cb == "poll" {
				return
			}
		case <-deadline:
			t.Fatal("timer callback was not invoked")
		}
	}
}

func TestStoppedServiceCanBeStartedAgain(t *testing.T) {
	ns, repo := testDependencies(t)
	installServiceBundle(t, ns, nar.ServiceSpec{Runtime: "php", Entry: "service.main", Scope: "installation", Start: "automatic", Restart: "never", CallbackTimeoutMs: 1000})
	exec := &fakeExecutor{}
	m := New(Config{allowLegacyCallback: true}, ns, repo, exec, nil)
	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	id := m.Status().Instances[0].ID
	if _, err := m.Stop(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	item, err := m.Start(context.Background(), "com.example.sync", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if item.State != StateRunning {
		t.Fatalf("service did not restart from stopped state: %#v", item)
	}
}

func TestRunReconcilesScopedServicesOnWake(t *testing.T) {
	ns, repo := testDependencies(t)
	inst := installServiceBundle(t, ns, nar.ServiceSpec{Runtime: "php", Entry: "service.main", Scope: "user", Start: "automatic", Restart: "never", CallbackTimeoutMs: 1000})
	exec := &fakeExecutor{}
	m := New(Config{allowLegacyCallback: true}, ns, repo, exec, nil)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		m.Run(stop)
		close(done)
	}()
	defer func() {
		close(stop)
		<-done
	}()

	if _, err := repo.AssignOrganizationBundle(context.Background(), store.DefaultOrganizationID, inst.ID, inst.BundleID, true); err != nil {
		t.Fatal(err)
	}
	m.Wake()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if len(m.Status().Instances) == 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("service runtime did not reconcile after Wake: %#v", m.Status())
}

// organizationContainerController models multiple independent Docker instances
// without allowing service state to depend on a Workspace session.
type organizationContainerController struct {
	mu       sync.Mutex
	statuses map[string]servicecontroller.ServiceStatus
	stops    []string
	removes  []string
}

func (c *organizationContainerController) Deploy(_ context.Context, raw []byte, ctx servicecontroller.DeploymentContext) (servicecontroller.Deployment, error) {
	doc, err := nar.Decode(raw)
	if err != nil {
		return servicecontroller.Deployment{}, err
	}
	if ctx.UserID != "" || ctx.OrganizationID == "" || len(ctx.ServiceToken) < 32 {
		return servicecontroller.Deployment{}, errors.New("organization service requires a private organization identity")
	}
	item := servicecontroller.ServiceStatus{
		ID: doc.ID, Version: doc.Version, InstanceID: ctx.InstanceID, Scope: "organization",
		OrganizationID: ctx.OrganizationID, ContainerID: "container-" + ctx.OrganizationID,
		ContainerName: "svc-" + ctx.OrganizationID, Image: "nelvi-test-image", Status: "Up 1 second (healthy)", Health: "healthy", NetworkIsolation: "verified",
	}
	c.mu.Lock()
	if c.statuses == nil {
		c.statuses = make(map[string]servicecontroller.ServiceStatus)
	}
	c.statuses[ctx.InstanceID] = item
	c.mu.Unlock()
	return servicecontroller.Deployment{Service: item, Image: item.Image}, nil
}
func (c *organizationContainerController) List(context.Context) ([]servicecontroller.ServiceStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]servicecontroller.ServiceStatus, 0, len(c.statuses))
	for _, item := range c.statuses {
		out = append(out, item)
	}
	return out, nil
}
func (c *organizationContainerController) Get(_ context.Context, sid, id string) (servicecontroller.ServiceStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	item, ok := c.statuses[id]
	if !ok || item.ID != sid {
		return item, errors.New("not found")
	}
	return item, nil
}
func (c *organizationContainerController) Action(_ context.Context, sid, id, action string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	item, ok := c.statuses[id]
	if !ok || item.ID != sid {
		return errors.New("not found")
	}
	if action == "remove" {
		delete(c.statuses, id)
		c.removes = append(c.removes, id)
		return nil
	}
	if action == "stop" {
		item.Status = "Exited (0)"
		item.Health = "stopped"
		c.stops = append(c.stops, id)
	} else {
		item.Status = "Up 1 second (healthy)"
		item.Health = "healthy"
	}
	c.statuses[id] = item
	return nil
}
func (c *organizationContainerController) Logs(context.Context, string, string, int) (string, error) {
	return "", nil
}

func TestOrganizationContainersRunWithoutUserAppAndSurviveCoreShutdown(t *testing.T) {
	ns, repo := testDependencies(t)
	spec := nar.ServiceSpec{Execution: "container", Runtime: "php", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always", Container: &nar.ServiceContainerSpec{Protocol: "nelvi.service/1", NetworkPolicy: "core-only", Files: []nar.ServiceContainerFile{{Resource: "service.main", Path: "main.php"}}, Healthcheck: &nar.ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3}}}
	inst := installServiceBundle(t, ns, spec)
	other, err := repo.CreateOrganization(context.Background(), "No members", "no-members")
	if err != nil {
		t.Fatal(err)
	}
	for _, orgID := range []string{store.DefaultOrganizationID, other.ID} {
		if _, err := repo.AssignOrganizationBundle(context.Background(), orgID, inst.ID, inst.BundleID, true); err != nil {
			t.Fatal(err)
		}
	}
	controller := &organizationContainerController{}
	m := New(Config{Controller: controller}, ns, repo, nil, nil)
	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	var status Status
	for time.Now().Before(deadline) {
		status = m.Status()
		if len(status.Instances) == 2 && status.Instances[0].State == StateRunning && status.Instances[1].State == StateRunning {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(status.Instances) != 2 {
		t.Fatalf("wanted two per-org instances, got %#v", status.Instances)
	}
	seen := map[string]string{}
	for _, svc := range status.Instances {
		if svc.State != StateRunning || svc.UserID != "" || svc.OrganizationID == "" || !svc.Automatic {
			t.Fatalf("invalid independent service instance: %#v", svc)
		}
		seen[svc.OrganizationID] = svc.ContainerID
	}
	if len(seen) != 2 || seen[other.ID] == seen[store.DefaultOrganizationID] {
		t.Fatalf("org containers were shared: %#v", seen)
	}
	m.shutdown()
	controller.mu.Lock()
	stops := len(controller.stops)
	controller.mu.Unlock()
	if stops != 0 {
		t.Fatalf("Core shutdown must not stop durable organization containers: %d", stops)
	}
	if _, err := repo.AssignOrganizationBundle(context.Background(), other.ID, inst.ID, inst.BundleID, false); err != nil {
		t.Fatal(err)
	}
	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		controller.mu.Lock()
		stops = len(controller.removes)
		controller.mu.Unlock()
		if stops > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if stops != 1 {
		t.Fatalf("removed organization assignment did not remove its container, removes=%d", stops)
	}
	if remaining := m.Status().Instances; len(remaining) != 1 || remaining[0].OrganizationID != store.DefaultOrganizationID {
		t.Fatalf("wrong remaining organization: %#v", remaining)
	}
}

// The Core executor is not a valid alternate execution path for container services.
func TestContainerCannotUseCoreCallbackExecutorEvenWithLegacyMode(t *testing.T) {
	exec := &fakeExecutor{}
	m := New(Config{allowLegacyCallback: true}, nil, nil, exec, nil)
	item := &runtimeInstance{public: Instance{ID: "service:test:org:a", ServiceID: "test", Execution: "container", State: StateRunning}, service: narstore.ResolvedComponent{Document: &nar.Document{Service: &nar.ServiceSpec{Execution: "container", Runtime: "php", Subscriptions: []nar.ServiceSubscription{{Event: "com.example.changed", Handler: "onEvent"}}}}}}
	m.instances[item.public.ID] = item
	m.HandleEvent(protocol.Event{Topic: "com.example.changed"})
	if _, err := m.invokeSync(item, "onEvent", "event", nil, nil); err == nil {
		t.Fatal("container service was allowed into the Core callback executor")
	}
	if len(exec.callbacks) != 0 {
		t.Fatalf("container service unexpectedly reached Core PHP executor: %v", exec.callbacks)
	}
}

func TestContainerHealthGatesAPIRunningState(t *testing.T) {
	m := New(Config{}, nil, nil, nil, nil)
	item := &runtimeInstance{public: Instance{ID: "svc", ServiceID: "test", ServiceVersion: "1", Scope: "organization", OrganizationID: "org-1"}}
	base := servicecontroller.ServiceStatus{ID: "test", InstanceID: "svc", Version: "1", Scope: "organization", OrganizationID: "org-1", Status: "Up 1 minute (healthy)", NetworkIsolation: "verified"}
	for _, tc := range []struct{ health, state string }{
		{"starting", StateStarting}, {"unhealthy", StateUnhealthy}, {"healthy", StateRunning}, {"running", StateStarting}, {"isolation-failed", StateFailed},
	} {
		base.Health = tc.health
		m.applyContainerStatus(item, base)
		if item.public.State != tc.state {
			t.Errorf("health %q state %q, expected %q", tc.health, item.public.State, tc.state)
		}
	}
}

func TestOrphanRestartingOrganizationServiceIsRevoked(t *testing.T) {
	instanceID := "service:com.example.sync:org:org-default"
	controller := &organizationContainerController{statuses: map[string]servicecontroller.ServiceStatus{
		instanceID: {ID: "com.example.sync", InstanceID: instanceID, Scope: "organization", OrganizationID: "org-default", Status: "Restarting (1) 2 seconds ago"},
	}}
	manager := New(Config{Controller: controller}, nil, nil, nil, nil)
	manager.syncContainerStatus()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		controller.mu.Lock()
		stopped := len(controller.stops) > 0 && controller.stops[0] == instanceID
		controller.mu.Unlock()
		if stopped {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("orphan in Docker Restarting state was not revoked")
}

func TestServiceRestartBackoffIsExponentialAndBounded(t *testing.T) {
	manager := New(Config{RestartBackoffMin: 100 * time.Millisecond, RestartBackoffMax: 250 * time.Millisecond}, nil, nil, nil, nil)
	item := &runtimeInstance{public: Instance{ID: "service:test:org:org-a", Restart: "always"}}
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	for _, want := range []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 250 * time.Millisecond, 250 * time.Millisecond} {
		if !manager.scheduleRetryLocked(item, now) {
			t.Fatal("always restart policy did not schedule a retry")
		}
		if got := item.public.NextRetryAt.Sub(now); got != want {
			t.Fatalf("retry delay=%s, want %s (attempt %d)", got, want, item.retryAttempt)
		}
	}
}

func TestServiceRestartPolicyAndPauseCanDisableRetry(t *testing.T) {
	manager := New(Config{RestartBackoffMin: time.Second, RestartBackoffMax: time.Minute}, nil, nil, nil, nil)
	never := &runtimeInstance{public: Instance{ID: "service:never", Restart: "never"}}
	if manager.scheduleRetryLocked(never, time.Now()) || !never.public.NextRetryAt.IsZero() {
		t.Fatal("restart=never must not schedule a retry")
	}
	paused := &runtimeInstance{public: Instance{ID: "service:paused", Restart: "always"}}
	manager.paused[paused.public.ID] = true
	if manager.scheduleRetryLocked(paused, time.Now()) || !paused.public.NextRetryAt.IsZero() {
		t.Fatal("explicitly paused service must not schedule a retry")
	}
}

func TestUnhealthyContainerSchedulesBoundedRetry(t *testing.T) {
	instanceID := "service:com.example.sync:org:org-default"
	controller := &organizationContainerController{statuses: map[string]servicecontroller.ServiceStatus{
		instanceID: {ID: "com.example.sync", InstanceID: instanceID, Version: "1.0.0", Scope: "organization", OrganizationID: "org-default", Status: "Up 1 minute (unhealthy)", Health: "unhealthy", NetworkIsolation: "verified"},
	}}
	manager := New(Config{Controller: controller, RestartBackoffMin: 250 * time.Millisecond, RestartBackoffMax: time.Second}, nil, nil, nil, nil)
	item := &runtimeInstance{public: Instance{ID: instanceID, ServiceID: "com.example.sync", ServiceVersion: "1.0.0", Execution: "container", Scope: "organization", OrganizationID: "org-default", Restart: "always", Automatic: true, State: StateRunning}}
	manager.instances[instanceID] = item
	manager.syncContainerStatus()
	if item.public.State != StateUnhealthy {
		t.Fatalf("health status=%s, want unhealthy", item.public.State)
	}
	if item.public.NextRetryAt.IsZero() {
		t.Fatal("unhealthy automatic service did not schedule a retry")
	}
	if delay := time.Until(item.public.NextRetryAt); delay <= 0 || delay > 250*time.Millisecond {
		t.Fatalf("first retry delay outside configured bound: %s", delay)
	}
}

func TestHealthyContainerResetsRestartBackoff(t *testing.T) {
	manager := New(Config{}, nil, nil, nil, nil)
	item := &runtimeInstance{
		public:       Instance{ID: "service:test", ServiceID: "test", ServiceVersion: "1.0.0", Scope: "organization", OrganizationID: "org-a", State: StateUnhealthy, ConsecutiveFailures: 3},
		retryAttempt: 3,
		retryAt:      time.Now().Add(time.Minute),
	}
	item.public.NextRetryAt = item.retryAt
	status := servicecontroller.ServiceStatus{ID: "test", Version: "1.0.0", InstanceID: "service:test", Scope: "organization", OrganizationID: "org-a", Status: "Up 1 minute (healthy)", Health: "healthy", NetworkIsolation: "verified"}
	manager.applyContainerStatus(item, status)
	if item.public.State != StateRunning || item.retryAttempt != 0 || !item.retryAt.IsZero() || !item.public.NextRetryAt.IsZero() || item.public.ConsecutiveFailures != 0 {
		t.Fatalf("healthy status did not reset retry state: %#v attempt=%d retryAt=%s", item.public, item.retryAttempt, item.retryAt)
	}
}

func TestServiceAdministrativeStopPersistsAcrossCoreRestart(t *testing.T) {
	ns, repo := testDependencies(t)
	spec := nar.ServiceSpec{Execution: "container", Runtime: "php", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always", Container: &nar.ServiceContainerSpec{Protocol: "nelvi.service/1", NetworkPolicy: "core-only", Files: []nar.ServiceContainerFile{{Resource: "service.main", Path: "main.php"}}, Healthcheck: &nar.ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3}}}
	installation := installServiceBundle(t, ns, spec)
	if _, err := repo.AssignOrganizationBundle(context.Background(), store.DefaultOrganizationID, installation.ID, installation.BundleID, true); err != nil {
		t.Fatal(err)
	}
	controller := &fakeContainerController{}
	first := New(Config{Controller: controller}, ns, repo, nil, nil)
	if err := first.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	var initial Instance
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		instances := first.Status().Instances
		if len(instances) == 1 && instances[0].State == StateRunning {
			initial = instances[0]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if initial.ID == "" {
		t.Fatal("automatic service never started")
	}
	if initial.DesiredState != desiredRunning {
		t.Fatalf("incorrect initial intent: %s", initial.DesiredState)
	}
	stopped, err := first.Stop(context.Background(), initial.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stopped.State != StateStopped || stopped.DesiredState != desiredStopped {
		t.Fatalf("stop not reflected in API state: %#v", stopped)
	}
	if !mustS1fPersistedStop(t, first, initial.ID) {
		t.Fatal("stop was not saved in existing settings store")
	}
	oldToken := controller.context.ServiceToken
	second := New(Config{Controller: controller}, ns, repo, nil, nil)
	if err := second.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	instances := second.Status().Instances
	if len(instances) != 1 || instances[0].State != StateStopped || instances[0].DesiredState != desiredStopped {
		t.Fatalf("new Core unexpectedly resumed a stopped service: %#v", instances)
	}
	if _, err := second.HostCall(context.Background(), oldToken, "data.get", nil); !errors.Is(err, ErrInvalidServiceToken) {
		t.Fatalf("Core restart accepted a previously revoked token: %v", err)
	}
	if _, err := second.StartAsync(context.Background(), initial.ServiceID, initial.OrganizationID, ""); err == nil {
		t.Fatal("background service dependency resumed an administratively stopped service")
	}
	if _, err := second.EnsureRunning(context.Background(), initial.ServiceID, initial.OrganizationID, ""); err == nil {
		t.Fatal("dependency ensure-running resumed an administratively stopped service")
	}
	started, err := second.Start(context.Background(), initial.ServiceID, initial.OrganizationID, "")
	if err != nil {
		t.Fatal(err)
	}
	if started.State != StateRunning || started.DesiredState != desiredRunning {
		t.Fatalf("explicit administrator start did not restore service: %#v", started)
	}
	if mustS1fPersistedStop(t, second, initial.ID) {
		t.Fatal("explicit administrator start did not clear durable stop")
	}
	third := New(Config{Controller: controller}, ns, repo, nil, nil)
	if err := third.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		current := third.Status().Instances
		if len(current) == 1 && current[0].State == StateRunning {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("service did not return to automatic lifecycle after explicit start: %#v", third.Status().Instances)
}

func TestServiceStopRecordsDesiredStatePerInstance(t *testing.T) {
	_, repo := testDependencies(t)
	manager := New(Config{}, nil, repo, nil, nil)
	a, b := "service:com.example.sync:org:org-a", "service:com.example.sync:org:org-b"
	if err := manager.setDesiredState(context.Background(), a, desiredStopped); err != nil {
		t.Fatal(err)
	}
	if !mustS1fPersistedStop(t, manager, a) || mustS1fPersistedStop(t, manager, b) {
		t.Fatal("durable lifecycle intent leaked across organizations")
	}
	if err := manager.setDesiredState(context.Background(), b, desiredStopped); err != nil {
		t.Fatal(err)
	}
	if err := manager.setDesiredState(context.Background(), a, desiredRunning); err != nil {
		t.Fatal(err)
	}
	if mustS1fPersistedStop(t, manager, a) || !mustS1fPersistedStop(t, manager, b) {
		t.Fatal("resuming one instance changed another tenant's desired state")
	}
}

type deploymentStopRaceController struct {
	fakeContainerController
	entered  chan struct{}
	canceled chan struct{}
}

func (f *deploymentStopRaceController) Deploy(ctx context.Context, artifact []byte, deploymentContext servicecontroller.DeploymentContext) (servicecontroller.Deployment, error) {
	close(f.entered)
	select {
	case <-ctx.Done():
		close(f.canceled)
	case <-time.After(2 * time.Second):
		return servicecontroller.Deployment{}, errors.New("deployment was not canceled by administrative stop")
	}
	// Simulate a controller that completes a container launch even after Core
	// cancels the deployment request. Stop must serialize and disarm it.
	return f.fakeContainerController.Deploy(context.Background(), artifact, deploymentContext)
}

func TestStopDuringDeploymentRevokesTokenAndStopsLateContainer(t *testing.T) {
	ns, repo := testDependencies(t)
	spec := nar.ServiceSpec{Execution: "container", Runtime: "php", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always", Container: &nar.ServiceContainerSpec{Protocol: "nelvi.service/1", NetworkPolicy: "core-only", Files: []nar.ServiceContainerFile{{Resource: "service.main", Path: "main.php"}}, Healthcheck: &nar.ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3}}}
	inst := installServiceBundle(t, ns, spec)
	if _, err := repo.AssignOrganizationBundle(context.Background(), store.DefaultOrganizationID, inst.ID, inst.BundleID, true); err != nil {
		t.Fatal(err)
	}
	ctrl := &deploymentStopRaceController{entered: make(chan struct{}), canceled: make(chan struct{})}
	manager := New(Config{Controller: ctrl}, ns, repo, nil, nil)
	if err := manager.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctrl.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("deployment did not begin")
	}
	items := manager.Status().Instances
	if len(items) != 1 {
		t.Fatalf("missing pending service: %#v", items)
	}
	stopped, err := manager.Stop(context.Background(), items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctrl.canceled:
	default:
		t.Fatal("in-flight deploy was not canceled")
	}
	if stopped.State != StateStopped || stopped.DesiredState != desiredStopped {
		t.Fatalf("late deployment resurrected a stopped instance: %#v", stopped)
	}
	if ctrl.status.Status != "Exited (0)" {
		t.Fatalf("late container was not stopped: %#v", ctrl.status)
	}
	if _, err := manager.HostCall(context.Background(), ctrl.context.ServiceToken, "data.get", nil); !errors.Is(err, ErrInvalidServiceToken) {
		t.Fatalf("late container retained Core access: %v", err)
	}
	if err := manager.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := manager.Status().Instances[0]; got.State != StateStopped {
		t.Fatalf("reconciliation restarted canceled service: %#v", got)
	}
}

func TestServiceStopIntentSurvivesSettingsStoreReload(t *testing.T) {
	path := t.TempDir()
	db, _, err := store.Open(path, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	first := New(Config{}, nil, db, nil, nil)
	id := "service:org.example.mail:org:org-default"
	if err := first.setDesiredState(context.Background(), id, desiredStopped); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, _, err := store.Open(path, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	second := New(Config{}, nil, reopened, nil, nil)
	if !mustS1fPersistedStop(t, second, id) {
		t.Fatal("reopened settings store lost NService stop intent")
	}
	if err := second.setDesiredState(context.Background(), id, desiredRunning); err != nil {
		t.Fatal(err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, _, err = store.Open(path, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	third := New(Config{}, nil, reopened, nil, nil)
	if mustS1fPersistedStop(t, third, id) {
		t.Fatal("reopened store retained a cleared stop intent")
	}
}

type failedBuildDiagnosticsController struct{ fakeContainerController }

func (failedBuildDiagnosticsController) Diagnostics(context.Context, string, string) (servicecontroller.ServiceDiagnostics, error) {
	return servicecontroller.ServiceDiagnostics{}, errors.New("service instance not found in Docker")
}

func TestFailedImageBuildCanBeDiagnosedWithoutContainer(t *testing.T) {
	controller := &failedBuildDiagnosticsController{}
	m := New(Config{Controller: controller}, nil, nil, nil, nil)
	const instanceID = "service:org.example.nservice-test:org:org-a"
	m.instances[instanceID] = &runtimeInstance{public: Instance{
		ID: instanceID, ServiceID: "org.example.nservice-test", ServiceVersion: "1.0.0",
		Execution: "container", Scope: "organization", OrganizationID: "org-a",
		State: StateFailed, LastError: "build isolated service image: mkdir /root/.docker: read-only file system",
	}}
	details, err := m.ContainerDiagnostics(context.Background(), instanceID)
	if err != nil {
		t.Fatalf("failed deployment should remain diagnosable: %v", err)
	}
	if details.ContainerObserved || details.Service.ContainerID != "" || details.Service.Health != "" || details.RuntimeState != StateFailed {
		t.Fatalf("failed build reported fabricated Docker state: %#v", details)
	}
	if !strings.Contains(details.LastError, "read-only file system") || details.Service.InstanceID != instanceID {
		t.Fatalf("original deployment error or instance identity missing: %#v", details)
	}
}

func TestFailedContainerInspectionDoesNotMaskOtherErrors(t *testing.T) {
	m := New(Config{Controller: &failedBuildDiagnosticsController{}}, nil, nil, nil, nil)
	const instanceID = "service:org.example.nservice-test:org:org-a"
	m.instances[instanceID] = &runtimeInstance{public: Instance{
		ID: instanceID, ServiceID: "org.example.nservice-test", ServiceVersion: "1.0.0",
		Execution: "container", Scope: "organization", OrganizationID: "org-a",
		State: StateRunning, ContainerID: "container-123",
	}}
	if _, err := m.ContainerDiagnostics(context.Background(), instanceID); err == nil {
		t.Fatal("a previously created container must not silently downgrade a controller error to synthetic diagnostics")
	}
}

func TestNetworkIsolationFailureReportsControllerReason(t *testing.T) {
	m := &Manager{}
	item := &runtimeInstance{public: Instance{ID: "service:com.example.sync:org:org-a", ServiceID: "com.example.sync", ServiceVersion: "1.0.0", Scope: "organization", OrganizationID: "org-a"}}
	status := servicecontroller.ServiceStatus{
		ID: "com.example.sync", Version: "1.0.0", InstanceID: item.public.ID, Scope: "organization", OrganizationID: "org-a",
		Status: "Blocked (network isolation unverified)", Health: "isolation-failed", NetworkIsolation: "failed", IsolationError: "unexpected external network attachment",
	}
	m.applyContainerStatus(item, status)
	if item.public.State != StateFailed || !strings.Contains(item.public.LastError, status.IsolationError) {
		t.Fatalf("specific isolation error must survive Core synchronization: %#v", item.public)
	}
}

func TestUninstallClearsRetiredStopIntentBeforeReinstall(t *testing.T) {
	ns, repo := testDependencies(t)
	spec := nar.ServiceSpec{Execution: "container", Runtime: "php", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always", Container: &nar.ServiceContainerSpec{Protocol: "nelvi.service/1", NetworkPolicy: "core-only", Files: []nar.ServiceContainerFile{{Resource: "service.main", Path: "main.php"}}, Healthcheck: &nar.ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3}}}
	installation := installServiceBundle(t, ns, spec)
	if _, err := repo.AssignOrganizationBundle(context.Background(), store.DefaultOrganizationID, installation.ID, installation.BundleID, true); err != nil {
		t.Fatal(err)
	}
	controller := &fakeContainerController{}
	m := New(Config{Controller: controller}, ns, repo, nil, nil)
	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(m.Status().Instances) == 1 && m.Status().Instances[0].State == StateRunning {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(m.Status().Instances) != 1 || m.Status().Instances[0].State != StateRunning {
		t.Fatal("service not running before stop")
	}
	id := m.Status().Instances[0].ID
	if _, err := m.Stop(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if !mustS1fPersistedStop(t, m, id) {
		t.Fatal("stop intent not persisted")
	}
	if _, err := repo.AssignOrganizationBundle(context.Background(), store.DefaultOrganizationID, installation.ID, installation.BundleID, false); err != nil {
		t.Fatal(err)
	}
	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if mustS1fPersistedStop(t, m, id) {
		t.Fatal("retired service retained obsolete stop intent")
	}
	if len(m.Status().Instances) != 0 {
		t.Fatal("retired service remains active in Core")
	}
}
func mustS1fPersistedStop(t testing.TB, m *Manager, id string) bool {
	t.Helper()
	v, e := m.persistedStop(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
