package servicecontroller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nelvi/internal/nar"
	"nelvi/internal/networkgateway"
	"nelvi/internal/runtimeprovider"
)

type p8TestRuntime struct {
	execution nativeV2Execution
	obs       nativeV2Observation
	creates   int
}

func v2TestSession() runtimeprovider.Session {
	s := installedTestSession()
	s.Native.Spec.Image = ""
	s.Native.Spec.ImageID = ""
	s.Native.RevisionSHA256 = strings.Repeat("a", 64)
	return s
}

func (f *p8TestRuntime) create(_ context.Context, e nativeV2Execution) (nativeV2Observation, error) {
	f.execution = e
	f.creates++
	f.obs.Found = true
	f.obs.Identity = e.Identity
	f.obs.Status.Binding.Session = e.Identity.SessionID
	f.obs.Status.Binding.App = e.Identity.AppID
	f.obs.Status.Binding.Revision = e.Revision
	f.obs.Status.Phase = "starting"
	f.obs.Status.ProcessStarted = true
	return f.obs, nil
}
func (f *p8TestRuntime) action(context.Context, string, string, *nativeV2Identity) (nativeV2Observation, error) {
	return f.obs, nil
}
func (f *p8TestRuntime) checkUpdate(context.Context) (NativeUpdateStatus, error) {
	return NativeUpdateStatus{Status: "current", SessionRecordVersion: 1}, nil
}
func (f *p8TestRuntime) inventory(context.Context) ([]nativeV2Identity, error) {
	return []nativeV2Identity{f.obs.Identity}, nil
}
func (f *p8TestRuntime) graphics(context.Context, string) (io.ReadWriteCloser, error) {
	return nil, errors.New("not available")
}

func TestNativeV2CanonicalCreateAndNoFallback(t *testing.T) {
	c, runner := installedTestController(t)
	s := v2TestSession()
	f := &p8TestRuntime{}
	authorizations := 0
	c.cfg.NativeProviderID = s.ProviderID
	c.cfg.NativeGeneration = runtimeprovider.NativeLifecycle{BootID: "11111111-1111-1111-1111-111111111111", ControllerID: "controller-" + strings.Repeat("a", 24)}
	c.cfg.NativeLifecycleAuthorize = func(_ context.Context, a runtimeprovider.NativeLifecycleAuthorization) error {
		authorizations++
		if a.Expected == nil || a.Expected.UserID != s.UserID || a.Expected.OrganizationID != s.OrganizationID {
			return errors.New("denied")
		}
		return nil
	}
	c.cfg.NativeV2 = &NativeV2Adapter{runtime: f, verifyTopology: func(context.Context) error { return nil }, resolve: func(context.Context, runtimeprovider.Session) (NativeV2Resolution, error) {
		return NativeV2Resolution{Revision: strings.Repeat("a", 64), Plan: json.RawMessage(`{"fixture":true}`), Args: []string{"/usr/bin/firefox"}, ReadBPS: 1024, WriteBPS: 2048}, nil
	}}
	out, err := c.NativeFixtureCreate(context.Background(), s)
	if err != nil || out.State != runtimeprovider.SessionStarting || f.creates != 1 || authorizations != 2 {
		t.Fatalf("create: %+v %v calls=%d auth=%d", out, err, f.creates, authorizations)
	}
	if f.execution.Identity != nativeV2IdentityFor(s) || f.execution.Limits != (nativeV2Limits{Tasks: 128, ReadBPS: 1024, WriteBPS: 2048}) {
		t.Fatalf("wrong binding or limits: %+v", f.execution)
	}
	c.cfg.NativeV2.resolve = func(context.Context, runtimeprovider.Session) (NativeV2Resolution, error) {
		return NativeV2Resolution{Revision: strings.Repeat("b", 64), Plan: json.RawMessage(`{"fixture":true}`), Args: []string{"/usr/bin/firefox"}, ReadBPS: 1024, WriteBPS: 2048}, nil
	}
	if _, err = c.NativeFixtureCreate(context.Background(), s); err == nil || f.creates != 1 {
		t.Fatal("uncommitted revision accepted")
	}
	c.cfg.NativeV2.verifyTopology = func(context.Context) error { return errors.New("wrong topology") }
	if _, err = c.NativeFixtureCreate(context.Background(), s); err == nil || f.creates != 1 {
		t.Fatal("unverified topology accepted")
	}
	for _, a := range runner.calls {
		if a[0] == "create" || a[0] == "exec" || a[0] == "rm" {
			t.Fatalf("v1 fallback: %v", a)
		}
	}
}
func TestNativeV2ObservationRequiresEvidence(t *testing.T) {
	s := v2TestSession()
	f := &p8TestRuntime{}
	o, _ := f.create(context.Background(), nativeV2Execution{Identity: nativeV2IdentityFor(s), Revision: strings.Repeat("a", 64)})
	o.Status.Phase = "graphics-ready"
	if _, err := nativeV2State(s.ID, s.ProviderID, o); err == nil {
		t.Fatal("missing frame accepted")
	}
	o.Status.GraphicsReady = true
	if r, err := nativeV2State(s.ID, s.ProviderID, o); err != nil || r.State != runtimeprovider.SessionRunning {
		t.Fatalf("ready: %+v %v", r, err)
	}
	o.Status.Phase = "terminated"
	o.Status.GraphicsReady = false
	if _, err := nativeV2State(s.ID, s.ProviderID, o); err == nil {
		t.Fatal("unverified cleanup accepted")
	}
	o.Status.CleanupComplete = true
	if r, err := nativeV2State(s.ID, s.ProviderID, o); err != nil || r.State != runtimeprovider.SessionTerminated {
		t.Fatalf("terminated: %+v %v", r, err)
	}
	o.Identity.ProviderID = "foreign"
	if _, err := nativeV2State(s.ID, s.ProviderID, o); err == nil {
		t.Fatal("foreign provider accepted")
	}
}

func TestNativeV2MeasuredResources(t *testing.T) {
	var o nativeV2Observation
	now := time.Now().UTC()
	raw := `{"found":true,"status":{"Phase":"graphics-ready","GraphicsReady":true},"sample":{"ObservedAt":"` + now.Format(time.RFC3339Nano) + `","CPUUsageDeltaUsec":50000,"IntervalUsec":100000,"MemoryBytes":1048576,"MemoryLimitBytes":0,"Tasks":3}}`
	if err := json.Unmarshal([]byte(raw), &o); err != nil {
		t.Fatal(err)
	}
	r := nativeV2ResourceObservation(o, now)
	if !r.Available || r.Metrics == nil || r.Metrics.CPUPercent != "50.00%" || r.Metrics.MemoryPercent != "" || r.Metrics.MemoryUsage != "1.00 MiB" || r.Metrics.PIDs != "3" {
		t.Fatalf("wrong observation: %+v %+v", r, r.Metrics)
	}
	o.Sample.MemoryLimitBytes = 2 << 20
	finite := nativeV2ResourceObservation(o, now)
	if !finite.Available || finite.Metrics.MemoryPercent != "50.00%" || finite.Metrics.MemoryUsage != "1.00 MiB / 2.00 MiB" {
		t.Fatal(finite)
	}
	if r = nativeV2ResourceObservation(o, now.Add(6*time.Second)); r.Available || r.Metrics != nil {
		t.Fatal("stale sample exposed")
	}
	o.Status.CleanupComplete = true
	if r = nativeV2ResourceObservation(o, now); r.Available {
		t.Fatal("terminal sample exposed")
	}
}

func (f *p8TestRuntime) resize(_ context.Context, _ string, _ nativeV2Identity, _ runtimeprovider.NativeDisplaySize) (nativeV2Observation, error) {
	return f.obs, nil
}

func TestNativeV2SuspendedEvidence(t *testing.T) {
	s := v2TestSession()
	f := &p8TestRuntime{}
	o, _ := f.create(context.Background(), nativeV2Execution{Identity: nativeV2IdentityFor(s), Revision: strings.Repeat("a", 64)})
	o.Status.Phase = "suspended"
	if r, e := nativeV2State(s.ID, s.ProviderID, o); e != nil || r.State != runtimeprovider.SessionSuspended {
		t.Fatal(r, e)
	}
	o.Status.GraphicsReady = true
	if _, e := nativeV2State(s.ID, s.ProviderID, o); e == nil {
		t.Fatal("paused frame accepted")
	}
	o.Status.GraphicsReady = false
	o.Status.Phase = "resuming"
	if _, e := nativeV2State(s.ID, s.ProviderID, o); e == nil {
		t.Fatal("uncommitted resume accepted")
	}
}

func TestNativeV2DiagnosticEvidence(t *testing.T) {
	s := v2TestSession()
	f := &p8TestRuntime{}
	o, _ := f.create(context.Background(), nativeV2Execution{Identity: nativeV2IdentityFor(s), Revision: strings.Repeat("a", 64)})
	o.Status.Phase = "failed"
	o.Status.CleanupComplete = true
	o.Status.Resources = map[string]string{"cpu.stat": "usage_usec 42\n", "memory.peak": "2097152\n", "memory.events": "oom_kill 1\n", "cpu.max": "100000 100000\n"}
	owner := nativeV2IdentityFor(s)
	if r, e := nativeV2Diagnostics(s.ID, owner, o, false); e != nil || r.NativeDiagnostic == nil || r.NativeDiagnostic.ID != s.ID || !r.NativeDiagnostic.CleanupComplete {
		t.Fatal(r, e)
	}
	o.RawAvailable = true
	o.RawOutput = []byte("private app output")
	if _, e := nativeV2Diagnostics(s.ID, owner, o, false); e == nil {
		t.Fatal("raw output on structured path")
	}
	if r, e := nativeV2Diagnostics(s.ID, owner, o, true); e != nil || string(r.NativeDiagnostic.RawOutput) != "private app output" {
		t.Fatal(r, e)
	}
	foreign := owner
	foreign.UserID = "foreign"
	if _, e := nativeV2Diagnostics(s.ID, foreign, o, true); e == nil {
		t.Fatal("foreign diagnostic read")
	}
	o.Status.Phase = "graphics-ready"
	o.Status.CleanupComplete = false
	if _, e := nativeV2Diagnostics(s.ID, owner, o, true); e == nil {
		t.Fatal("active raw log accepted")
	}
}

func TestNativeV2GatewayDiagnosticAuthorization(t *testing.T) {
	c, _ := installedTestController(t)
	s := v2TestSession()
	s.Native.Spec.Network = "public-internet"
	f := &p8TestRuntime{}
	_, _ = f.create(context.Background(), nativeV2Execution{Identity: nativeV2IdentityFor(s), Revision: s.Native.RevisionSHA256})
	f.obs.Status.Phase = "failed"
	f.obs.Status.CleanupComplete = true
	c.cfg.NativeProviderID = s.ProviderID
	c.cfg.NativeGeneration = runtimeprovider.NativeLifecycle{BootID: "11111111-1111-1111-1111-111111111111", ControllerID: "controller-" + strings.Repeat("a", 24)}
	auth, reads := 0, 0
	c.cfg.NativeLifecycleAuthorize = func(_ context.Context, a runtimeprovider.NativeLifecycleAuthorization) error {
		auth++
		if a.Expected == nil || a.Expected.UserID != s.UserID {
			return errors.New("denied")
		}
		return nil
	}
	now := time.Now().UTC()
	c.cfg.NativeV2 = &NativeV2Adapter{runtime: f, verifyTopology: func(context.Context) error { return nil }, gatewayEvidence: func(kind, id string) (*networkgateway.NativeGatewayEvidence, error) {
		reads++
		return &networkgateway.NativeGatewayEvidence{Kind: kind, ID: id, StartedAt: now, ObservedAt: now, Final: true, Granted: true, Reason: "P6_GATEWAY_CONTROL_LOST", TargetDenied: 1}, nil
	}}
	req := runtimeprovider.ActionRequest{Action: runtimeprovider.NativeDiagnosticsAction, NativeSession: &s}
	got, err := c.NativeFixtureAction(context.Background(), s.ID, req)
	if err != nil || got.NativeDiagnostic == nil || got.NativeDiagnostic.GatewayStatus != "available" || got.NativeDiagnostic.Gateway.TargetDenied != 1 || auth != 2 || reads != 1 {
		t.Fatal(got, err, auth, reads)
	}
	other := s
	other.UserID = "foreign"
	req.NativeSession = &other
	if _, err = c.NativeFixtureAction(context.Background(), s.ID, req); err == nil || reads != 1 {
		t.Fatal("foreign diagnostic read")
	}
	req.NativeSession = &s
	req.Action = runtimeprovider.NativeRawDiagnosticsAction
	got, err = c.NativeFixtureAction(context.Background(), s.ID, req)
	if err != nil || got.NativeDiagnostic.Gateway != nil || got.NativeDiagnostic.GatewayStatus != "" || reads != 1 {
		t.Fatal("raw path unexpectedly contains gateway data", err)
	}
	// Install job diagnostics reuse the existing private service token and exact provider.
	token := strings.Repeat("t", 32)
	handler, err := NewHTTPHandler(c, HTTPConfig{Token: token})
	if err != nil {
		t.Fatal(err)
	}
	denied := httptest.NewRecorder()
	handler.ServeHTTP(denied, httptest.NewRequest(http.MethodPost, nativeAPKDiagnosticsPath, strings.NewReader(`{}`)))
	if denied.Code != 401 || reads != 1 {
		t.Fatal("unauthenticated diagnostics accepted")
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	client, err := NewClient(server.URL, token, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	job := "job-" + strings.Repeat("c", 32)
	d, err := client.NativeAPKDiagnostics(context.Background(), job, "foreign")
	if err != nil || d.GatewayStatus != "unavailable" || d.Gateway != nil || reads != 1 {
		t.Fatal(d, err)
	}
	d, err = client.NativeAPKDiagnostics(context.Background(), job, s.ProviderID)
	if err != nil || d.GatewayStatus != "available" || d.Gateway.ID != job || reads != 2 {
		t.Fatal(d, err, reads)
	}
	c.cfg.NativeV2.gatewayEvidence = func(kind, id string) (*networkgateway.NativeGatewayEvidence, error) {
		return &networkgateway.NativeGatewayEvidence{Kind: kind, ID: "job-" + strings.Repeat("d", 32), StartedAt: now, ObservedAt: now, Reason: "P6_GATEWAY_SCOPE_CHECKPOINT"}, nil
	}
	d, err = client.NativeAPKDiagnostics(context.Background(), job, s.ProviderID)
	if err != nil || d.GatewayStatus != "unavailable" || d.Gateway != nil {
		t.Fatal("wrong scope exposed", d, err)
	}
}

func TestNativeV2RegistrationReadyRequiresCanonicalInventoryAndPolicy(t *testing.T) {
	c, _ := installedTestController(t)
	s := v2TestSession()
	f := &p8TestRuntime{}
	f.obs.Identity = nativeV2IdentityFor(s)
	c.cfg.NativeProviderID = s.ProviderID
	c.cfg.NativeGeneration = runtimeprovider.NativeLifecycle{BootID: "11111111-1111-1111-1111-111111111111", ControllerID: "controller-" + strings.Repeat("a", 24)}
	c.cfg.NativeLifecycleAuthorize = func(context.Context, runtimeprovider.NativeLifecycleAuthorization) error { return nil }
	c.cfg.NativeAPKAuthorize = func(context.Context, runtimeprovider.NativeAPKInstallProof) (nar.NativeInstallDeclaration, error) {
		return nar.NativeInstallDeclaration{}, errors.New("not an install request")
	}
	policyReady, topologyReady := true, true
	topologyChecks, policyChecks := 0, 0
	c.cfg.NativeV2 = &NativeV2Adapter{runtime: f, verifyTopology: func(context.Context) error {
		topologyChecks++
		if !topologyReady {
			return errors.New("topology")
		}
		return nil
	}, verifyPolicy: func(context.Context) error {
		policyChecks++
		if !policyReady {
			return errors.New("policy")
		}
		return nil
	}}
	ctx := context.Background()
	if !c.NativeV2RegistrationReady(ctx) {
		t.Fatal("verified inventory rejected")
	}
	if topologyChecks != 2 || policyChecks != 1 {
		t.Fatalf("redundant registration checks: topology=%d policy=%d", topologyChecks, policyChecks)
	}
	policyReady = false
	if c.NativeV2RegistrationReady(ctx) {
		t.Fatal("unapproved policy accepted")
	}
	policyReady = true
	topologyReady = false
	if c.NativeV2RegistrationReady(ctx) {
		t.Fatal("unverified topology accepted")
	}
	topologyReady = true
	f.obs.Identity.ProviderID = "foreign"
	if c.NativeV2RegistrationReady(ctx) {
		t.Fatal("foreign session accepted")
	}
}

func TestNativeV2GatewayEvidenceBinding(t *testing.T) {
	s := v2TestSession()
	s.State = runtimeprovider.SessionRunning
	s.Native.Spec.Network = "public-internet"
	f := &p8TestRuntime{}
	o, _ := f.create(context.Background(), nativeV2Execution{Identity: nativeV2IdentityFor(s), Revision: s.Native.RevisionSHA256})
	o.Status.Phase = "graphics-ready"
	o.Status.GraphicsReady = true
	n := nativeV2NetworkEvidence{Epoch: strings.Repeat("a", 64), Namespace: "net:[42]", MappedUID: 131068, MappedGID: 131068}
	o.Network = &n
	if got, err := nativeV2GatewayEvidence(s, o); err != nil || got != n {
		t.Fatal(got, err)
	}
	for _, bad := range []nativeV2NetworkEvidence{{Epoch: n.Epoch, Namespace: n.Namespace, MappedUID: 131068, MappedGID: 65532}, {Epoch: n.Epoch, Namespace: "other", MappedUID: 131068, MappedGID: 131068}, {Epoch: n.Epoch, Namespace: n.Namespace, MappedUID: 65532, MappedGID: 65532}} {
		o.Network = &bad
		if _, err := nativeV2GatewayEvidence(s, o); err == nil {
			t.Fatal("accepted foreign evidence", bad)
		}
	}
	o.Network = &n
	o.Status.GraphicsReady = false
	if _, err := nativeV2GatewayEvidence(s, o); err == nil {
		t.Fatal("accepted unready session")
	}
}

func TestNativeV2ReportsAttestedExitWhileCleanupPending(t *testing.T) {
	s := v2TestSession()
	f := &p8TestRuntime{}
	o, _ := f.create(context.Background(), nativeV2Execution{Identity: nativeV2IdentityFor(s), Revision: strings.Repeat("a", 64)})
	o.Status.Phase = "stopping"
	o.Status.Reason = "process-exited"
	o.Status.Exit = &struct{ Code, Signal int }{Code: 127}
	r, e := nativeV2State(s.ID, s.ProviderID, o)
	if e != nil || r.State != runtimeprovider.SessionStopping || r.Error != "NATIVE_START_PROCESS_EXITED" {
		t.Fatal(r, e)
	}
	o.Status.Exit = nil
	if _, e = nativeV2State(s.ID, s.ProviderID, o); e == nil {
		t.Fatal("unverified exit accepted")
	}
}
