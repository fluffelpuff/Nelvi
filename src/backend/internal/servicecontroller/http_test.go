package servicecontroller

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeController struct{}

func (fakeController) Deploy(context.Context, []byte, DeploymentContext) (Deployment, error) {
	return Deployment{Image: "test-image"}, nil
}
func (fakeController) List(context.Context) ([]ServiceStatus, error) { return []ServiceStatus{}, nil }
func (fakeController) Get(context.Context, string, string) (ServiceStatus, error) {
	return ServiceStatus{}, nil
}
func (fakeController) Action(context.Context, string, string, string) error      { return nil }
func (fakeController) Logs(context.Context, string, string, int) (string, error) { return "", nil }

func TestHTTPControllerRequiresBearerExceptHealth(t *testing.T) {
	handler, err := NewHTTPHandler(fakeController{}, HTTPConfig{Token: "0123456789abcdef0123456789abcdef"})
	if err != nil {
		t.Fatal(err)
	}
	health := httptest.NewRecorder()
	handler.ServeHTTP(health, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if health.Code != http.StatusOK {
		t.Fatalf("health status = %d", health.Code)
	}
	unauthorized := httptest.NewRecorder()
	handler.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodGet, "/v1/services", nil))
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized status = %d", unauthorized.Code)
	}
	authorizedReq := httptest.NewRequest(http.MethodGet, "/v1/services", nil)
	authorizedReq.Header.Set("Authorization", "Bearer 0123456789abcdef0123456789abcdef")
	authorized := httptest.NewRecorder()
	handler.ServeHTTP(authorized, authorizedReq)
	if authorized.Code != http.StatusOK {
		t.Fatalf("authorized status = %d", authorized.Code)
	}
}

func TestDeployRouteRequiresTokenAndAcceptsRawNARContentType(t *testing.T) {
	handler, err := NewHTTPHandler(fakeController{}, HTTPConfig{Token: "0123456789abcdef0123456789abcdef"})
	if err != nil {
		t.Fatal(err)
	}
	unauthorized := httptest.NewRecorder()
	unauthorizedReq := httptest.NewRequest(http.MethodPost, "/v1/services/deploy", strings.NewReader("artifact"))
	unauthorizedReq.Header.Set("Content-Type", "application/vnd.nelvi.nservice")
	handler.ServeHTTP(unauthorized, unauthorizedReq)
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("deploy without token status = %d", unauthorized.Code)
	}
	authorized := httptest.NewRecorder()
	authorizedReq := httptest.NewRequest(http.MethodPost, "/v1/services/deploy", strings.NewReader("artifact"))
	authorizedReq.Header.Set("Content-Type", "application/vnd.nelvi.nservice")
	authorizedReq.Header.Set("Authorization", "Bearer 0123456789abcdef0123456789abcdef")
	authorizedReq.Header.Set("X-Nelvi-Service-Instance-ID", "service:com.example.service")
	authorizedReq.Header.Set("X-Nelvi-Service-Token", "0123456789abcdef0123456789abcdef")
	handler.ServeHTTP(authorized, authorizedReq)
	if authorized.Code != http.StatusCreated {
		t.Fatalf("authorized deploy status = %d body=%s", authorized.Code, authorized.Body.String())
	}
}

func TestDeployRejectsMissingPerInstanceServiceToken(t *testing.T) {
	handler, err := NewHTTPHandler(fakeController{}, HTTPConfig{Token: "0123456789abcdef0123456789abcdef"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/services/deploy", strings.NewReader("artifact"))
	req.Header.Set("Content-Type", "application/vnd.nelvi.nservice")
	req.Header.Set("Authorization", "Bearer 0123456789abcdef0123456789abcdef")
	req.Header.Set("X-Nelvi-Service-Instance-ID", "service:com.example.service")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("deploy without per-instance token status = %d body=%s", response.Code, response.Body.String())
	}
}

type captureController struct {
	context  DeploymentContext
	artifact []byte
}

func (c *captureController) Deploy(_ context.Context, artifact []byte, deploymentContext DeploymentContext) (Deployment, error) {
	c.context = deploymentContext
	c.artifact = append([]byte(nil), artifact...)
	return Deployment{Service: ServiceStatus{ID: "com.example.service", InstanceID: deploymentContext.InstanceID, Status: "Up 1 second (healthy)"}}, nil
}
func (*captureController) List(context.Context) ([]ServiceStatus, error) {
	return []ServiceStatus{}, nil
}
func (*captureController) Get(context.Context, string, string) (ServiceStatus, error) {
	return ServiceStatus{}, nil
}
func (*captureController) Action(context.Context, string, string, string) error      { return nil }
func (*captureController) Logs(context.Context, string, string, int) (string, error) { return "", nil }

func TestCoreClientSendsPerInstanceTokenOnlyAsHeader(t *testing.T) {
	const controllerToken = "0123456789abcdef0123456789abcdef"
	const serviceToken = "service-instance-token-0123456789abcdef"
	capture := &captureController{}
	handler, err := NewHTTPHandler(capture, HTTPConfig{Token: controllerToken})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	client, err := NewClient(server.URL, controllerToken, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	artifact := []byte("raw-service-artifact")
	_, err = client.Deploy(context.Background(), artifact, DeploymentContext{InstanceID: "service:com.example.service", ServiceToken: serviceToken, StartNow: true})
	if err != nil {
		t.Fatal(err)
	}
	if string(capture.artifact) != string(artifact) || capture.context.ServiceToken != serviceToken || !capture.context.StartNow {
		t.Fatalf("controller request context was not preserved: %#v", capture.context)
	}
	if bytes.Contains(capture.artifact, []byte(serviceToken)) {
		t.Fatal("per-instance token was included in the artifact body")
	}
	// The controller-side HTTP handler must not echo the secret in the response.
	if strings.Contains(string(capture.artifact), serviceToken) {
		t.Fatal("service token leaked into artifact")
	}
}

type diagnosticsController struct{ fakeController }

func (diagnosticsController) Diagnostics(_ context.Context, id, instanceID string) (ServiceDiagnostics, error) {
	return ServiceDiagnostics{Service: ServiceStatus{ID: id, InstanceID: instanceID, Health: "healthy", HostID: "node-a"}, Metrics: ServiceMetrics{CPUPercent: "0.01%"}}, nil
}

func TestDiagnosticsRouteRequiresAuthorizationAndIdentifiesInstance(t *testing.T) {
	handler, err := NewHTTPHandler(diagnosticsController{}, HTTPConfig{Token: "0123456789abcdef0123456789abcdef"})
	if err != nil {
		t.Fatal(err)
	}
	target := "/v1/services/com.example.service/inspect?instanceId=service%3Acom.example.service%3Aorg%3Aorg-a"
	unauth := httptest.NewRecorder()
	handler.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, target, nil))
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unprotected details: %d", unauth.Code)
	}
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Authorization", "Bearer 0123456789abcdef0123456789abcdef")
	got := httptest.NewRecorder()
	handler.ServeHTTP(got, req)
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"hostId":"node-a"`) || !strings.Contains(got.Body.String(), `"health":"healthy"`) {
		t.Fatalf("unexpected diagnostics status=%d body=%s", got.Code, got.Body.String())
	}
}

type runtimeReadyController struct {
	fakeController
	status RuntimeReadiness
	err    error
}

func (c runtimeReadyController) RuntimeReadiness(context.Context) (RuntimeReadiness, error) {
	return c.status, c.err
}

func TestReadyRouteRequiresAReadyPinnedRuntime(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	for _, tc := range []struct {
		name       string
		controller runtimeReadyController
		wantCode   int
		wantBody   string
	}{
		{name: "ready isolated runtime", controller: runtimeReadyController{status: RuntimeReadiness{EngineVersion: "28.0.1", Isolated: true}}, wantCode: http.StatusOK, wantBody: `"runtimeIsolationVerified":true`},
		{name: "runtime identity not pinned", controller: runtimeReadyController{status: RuntimeReadiness{EngineVersion: "28.0.1"}}, wantCode: http.StatusOK, wantBody: `"runtimeIsolationVerified":false`},
		{name: "runtime unavailable", controller: runtimeReadyController{err: context.DeadlineExceeded}, wantCode: http.StatusServiceUnavailable, wantBody: `"code":"DOCKER_RUNTIME_NOT_READY"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler, err := NewHTTPHandler(tc.controller, HTTPConfig{Token: token})
			if err != nil {
				t.Fatal(err)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/readyz", nil))
			if response.Code != tc.wantCode || !strings.Contains(response.Body.String(), tc.wantBody) {
				t.Fatalf("readyz status=%d body=%s", response.Code, response.Body.String())
			}
		})
	}
}

// Removal is an internal Core lifecycle operation, never an unauthenticated
// action and never valid without the exact organization-scoped instance.
type removalCaptureController struct {
	fakeController
	serviceID, instanceID, action string
}

func (c *removalCaptureController) Action(_ context.Context, serviceID, instanceID, action string) error {
	c.serviceID, c.instanceID, c.action = serviceID, instanceID, action
	return nil
}

func TestRemoveServiceRouteRequiresControllerAuthAndExplicitInstance(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	capture := &removalCaptureController{}
	handler, err := NewHTTPHandler(capture, HTTPConfig{Token: token})
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/services/com.example.service/remove?instanceId=service%3Acom.example.service%3Aorg%3Aorg-a"
	check := func(url, secret string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, url, nil)
		if secret != "" {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
		got := httptest.NewRecorder()
		handler.ServeHTTP(got, req)
		if got.Code != want {
			t.Fatalf("remove %q -> %d: %s", url, got.Code, got.Body.String())
		}
	}
	check(path, "", http.StatusUnauthorized)
	check("/v1/services/com.example.service/remove", token, http.StatusBadRequest)
	if capture.action != "" {
		t.Fatal("unauthorized or ambiguous operation reached controller")
	}
	check(path, token, http.StatusOK)
	if capture.serviceID != "com.example.service" || capture.instanceID != "service:com.example.service:org:org-a" || capture.action != "remove" {
		t.Fatalf("remove wrong instance: %#v", capture)
	}
}

func TestControllerClientRejectsAmbiguousRemove(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	client, err := NewClient("http://service-controller.internal", token, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Action(context.Background(), "com.example.service", "", "remove"); err == nil {
		t.Fatal("Core client permitted ambiguous instance removal")
	}
}

// Exercise the authenticated Core client and the controller boundary together.
type nativeUpdateTestController struct {
	fakeController
	calls int
	fail  bool
}

func (c *nativeUpdateTestController) CheckNativeUpdate(context.Context) (NativeUpdateStatus, error) {
	c.calls++
	if c.fail {
		return NativeUpdateStatus{}, errors.New("manager unavailable")
	}
	return NativeUpdateStatus{Status: "current", SessionRecordVersion: 1}, nil
}
func TestNativeUpdatePrivateClient(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	fake := &nativeUpdateTestController{}
	h, err := NewHTTPHandler(fake, HTTPConfig{Token: token})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/native-runtime/update", nil))
	if w.Code != http.StatusUnauthorized || fake.calls != 0 {
		t.Fatal("unauthenticated update reached manager")
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	c, err := NewClient(srv.URL, token, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.CheckNativeUpdate(context.Background())
	if err != nil || got.Status != "current" || got.SessionRecordVersion != 1 || fake.calls != 1 {
		t.Fatalf("%+v %v %d", got, err, fake.calls)
	}
	fake.fail = true
	if _, err = c.CheckNativeUpdate(context.Background()); err == nil {
		t.Fatal("unavailable manager accepted")
	}
}
