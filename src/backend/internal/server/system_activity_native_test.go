package server

import (
	"context"
	"encoding/json"
	"nelvi/internal/nar"
	"nelvi/internal/networkgateway"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nelvi/internal/runtimeprovider"
)

func TestNativeAdminSessionSummaryScope(t *testing.T) {
	s, ds, _ := fileTestServer(t)
	a, _ := ds.CreateOrganization(context.Background(), "Native A", "native-summary-a")
	b, _ := ds.CreateOrganization(context.Background(), "Native B", "native-summary-b")
	admin := createScopedPlatformAdmin(t, ds, a.ID, "native-summary-admin")
	binding := &runtimeprovider.NativeAppBinding{AuthSessionSHA256: "private-auth-binding"}
	sessions := []runtimeprovider.Session{
		{ID: "own", OrganizationID: a.ID, UserID: "another-user", Native: binding, State: runtimeprovider.SessionRunning, Attachment: map[string]any{"ticket": "private-stream-ticket"}},
		{ID: "sibling", OrganizationID: b.ID, Native: binding, State: runtimeprovider.SessionRunning},
		{ID: "closed", OrganizationID: a.ID, Native: binding, State: runtimeprovider.SessionTerminated},
		{ID: "not-native", OrganizationID: a.ID, State: runtimeprovider.SessionRunning},
	}
	rows := mustNativeAdminSummaryRead(t, s, admin, sessions)
	if len(rows) != 1 || rows[0]["id"] != "own" {
		t.Fatalf("unexpected scoped summary: %#v", rows)
	}
	encoded, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "private-") {
		t.Fatal("private session attachment or binding leaked")
	}
}

func TestNativeAdminPolicyAndTerminationScope(t *testing.T) {
	s, ds, _ := fileTestServer(t)
	ctx := context.Background()
	s.runtime = runtimeprovider.NewLocal()
	a, _ := ds.CreateOrganization(context.Background(), "Policy A", "native-policy-a")
	b, _ := ds.CreateOrganization(context.Background(), "Policy B", "native-policy-b")
	admin := createScopedPlatformAdmin(t, ds, a.ID, "native-policy-admin")
	foreign := createScopedPlatformAdmin(t, ds, b.ID, "native-policy-other")
	call := func(user store.PublicUser, method string, params any) protocol.Response {
		raw, _ := json.Marshal(params)
		r, handled := s.dispatchRuntimeProviders(&requestContext{Context: ctx, server: s, request: protocol.Request{ID: "admin-test", Method: method, Params: raw}}, user)
		if !handled {
			t.Fatal("not handled")
		}
		return r.response
	}
	q := runtimeprovider.NativeScopedQuota{OrganizationID: a.ID, UserID: admin.ID, Policy: runtimeprovider.NativeQuotaPolicy{PerUser: runtimeprovider.NativeReservation{Sessions: 1}}}
	if got := call(admin, "runtime.native.quota.set", q); !got.OK {
		t.Fatal(got.Error)
	}
	if got := call(admin, "runtime.native.quota.get", map[string]any{"organizationId": a.ID, "userId": admin.ID}); !got.OK || got.Result.(runtimeprovider.NativeScopedQuota).Policy != q.Policy {
		t.Fatalf("policy read %+v", got)
	}
	q.OrganizationID = b.ID
	q.UserID = foreign.ID
	if got := call(admin, "runtime.native.quota.set", q); got.OK {
		t.Fatal("sibling policy accepted")
	}
	p, err := s.runtime.RegisterProvider(ctx, runtimeprovider.Provider{ID: "provider", NodeID: "provider", Kind: "native-linux", Endpoint: "http://provider", Capabilities: []string{"process.native"}})
	if err != nil {
		t.Fatal(err)
	}
	session, err := s.runtime.CreateSession(ctx, runtimeprovider.Session{ProviderID: p.ID, RuntimeKind: p.Kind, OrganizationID: a.ID, UserID: admin.ID, AppID: "org.example.admin-test", State: runtimeprovider.SessionRunning, Native: &runtimeprovider.NativeAppBinding{BundleID: "bundle", ArtifactSHA256: strings.Repeat("a", 64), AuthSessionSHA256: strings.Repeat("b", 64), AppInstanceID: "instance", WindowID: "window", WindowType: "main", Spec: nar.NativeAppSpec{Image: "registry.example/app@sha256:" + strings.Repeat("c", 64), CPUMilli: 500, MemoryMiB: 512, PIDs: 128, Network: "none", Persistence: "none"}}})
	if err != nil {
		t.Fatal(err)
	}
	// No real provider needed: an offline terminate records the same durable intent as an owner termination.
	if err = s.runtime.RemoveProvider(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	params := map[string]any{"sessionId": session.ID, "action": "terminate"}
	if got := call(foreign, "runtime.native.admin.action", params); got.OK {
		t.Fatal("foreign session accepted")
	}
	if got := call(admin, "runtime.native.admin.action", map[string]any{"sessionId": session.ID, "action": "attach"}); got.OK {
		t.Fatal("administrative attach accepted")
	}
	got := call(admin, "runtime.native.admin.action", params)
	if !got.OK {
		t.Fatal(got.Error)
	}
	view := resultObject(t, got.Result)
	if len(view) != 2 || view["state"] != runtimeprovider.SessionStopping {
		t.Fatalf("unexpected result %+v", view)
	}
	saved, err := s.runtime.GetSession(ctx, session.ID)
	if err != nil || saved.State != runtimeprovider.SessionStopping {
		t.Fatalf("termination intent not persisted %+v %v", saved, err)
	}
}

func TestNativeAdminDiagnosticScope(t *testing.T) {
	s, ds, _ := fileTestServer(t)
	s.runtime = runtimeprovider.NewLocal()
	a, _ := ds.CreateOrganization(context.Background(), "Diagnostics", "native-diag-scope")
	admin := createScopedPlatformAdmin(t, ds, a.ID, "native-diag-admin")
	if platformRootAdmin(admin) {
		t.Fatal("fixture unexpectedly platform root")
	}
	raw, _ := json.Marshal(map[string]any{"sessionId": "session-" + strings.Repeat("a", 24)})
	r, handled := s.dispatchRuntimeProviders(&requestContext{Context: context.Background(), server: s, request: protocol.Request{ID: "raw", Method: "runtime.native.admin.diagnostics.raw", Params: raw}}, admin)
	if !handled || r.response.OK {
		t.Fatal("branch administrator accepted raw read")
	}
	rows := mustNativeAdminSummaryRead(t, s, admin, []runtimeprovider.Session{{ID: "failed", OrganizationID: a.ID, Native: &runtimeprovider.NativeAppBinding{}, State: runtimeprovider.SessionTerminated, LastError: "NATIVE_RUNTIME_STORAGE_FAILED"}, {ID: "private", OrganizationID: a.ID, Native: &runtimeprovider.NativeAppBinding{}, State: runtimeprovider.SessionFailed, LastError: "raw private output"}})
	if len(rows) != 2 || rows[0]["diagnosticCode"] != "NATIVE_RUNTIME_STORAGE_FAILED" || rows[0]["canReadRaw"] != false {
		t.Fatal(rows)
	}
	data, _ := json.Marshal(rows)
	if strings.Contains(string(data), "raw private output") {
		t.Fatal("raw output exposed")
	}
}

func TestNativeAdminGatewayDiagnosticScope(t *testing.T) {
	s, ds, _ := fileTestServer(t)
	ctx := context.Background()
	s.runtime = runtimeprovider.NewLocal()
	s.cfg.NativeInstalledProviderEnabled = true
	s.cfg.RuntimeRequestTimeout = 5 * time.Second
	a, _ := ds.CreateOrganization(context.Background(), "Gateway A", "gateway-diag-a")
	b, _ := ds.CreateOrganization(context.Background(), "Gateway B", "gateway-diag-b")
	admin := createScopedPlatformAdmin(t, ds, a.ID, "gateway-diag-admin")
	foreign := createScopedPlatformAdmin(t, ds, b.ID, "gateway-diag-foreign")
	var calls atomic.Int32
	var wrong atomic.Bool
	now := time.Now().UTC()
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req runtimeprovider.ActionRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.NativeSession == nil || req.Action != runtimeprovider.NativeDiagnosticsAction {
			t.Error("invalid diagnostic request")
			w.WriteHeader(400)
			return
		}
		item := req.NativeSession
		id := item.ID
		if wrong.Load() {
			id = "session-" + strings.Repeat("f", 24)
		}
		_ = json.NewEncoder(w).Encode(runtimeprovider.ProviderResponse{NativeDiagnostic: &runtimeprovider.NativeDiagnosticEvidence{ID: item.ID, Revision: item.Native.RevisionSHA256, Phase: "failed", CleanupComplete: true, GatewayStatus: "available", Gateway: &networkgateway.NativeGatewayEvidence{Kind: "session", ID: id, StartedAt: now, ObservedAt: now, Final: true, Granted: true, Reason: "P6_GATEWAY_CONTROL_LOST", TargetDenied: 2}}})
	}))
	defer mock.Close()
	s.runtimeClient = runtimeprovider.Client{HTTP: mock.Client()}
	p, err := s.runtime.RegisterProvider(ctx, runtimeprovider.Provider{ID: "native-test", NodeID: "test-node", Kind: "native-linux", Endpoint: mock.URL, State: runtimeprovider.ProviderOnline, Capabilities: installedNativeCapabilities(), Metadata: map[string]any{"managedNative": true, "nativeRuntimeContract": runtimeprovider.NativeRuntimeV2Contract, "nativeBootId": "11111111-1111-1111-1111-111111111111", "nativeControllerId": "controller-" + strings.Repeat("a", 24)}})
	if err != nil {
		t.Fatal(err)
	}
	item, err := s.runtime.CreateSession(ctx, runtimeprovider.Session{ProviderID: p.ID, RuntimeKind: p.Kind, OrganizationID: a.ID, UserID: admin.ID, AppID: "org.example.gateway", State: runtimeprovider.SessionFailed, Native: &runtimeprovider.NativeAppBinding{BundleID: "bundle", ArtifactSHA256: strings.Repeat("a", 64), AuthSessionSHA256: strings.Repeat("b", 64), RevisionSHA256: strings.Repeat("c", 64), AppInstanceID: "instance", WindowID: "window", WindowType: "main", Spec: nar.NativeAppSpec{CPUMilli: 500, MemoryMiB: 512, PIDs: 128, Network: "public-internet", Persistence: "none"}}})
	if err != nil {
		t.Fatal(err)
	}
	params, _ := json.Marshal(map[string]string{"sessionId": item.ID})
	rc := &requestContext{Context: ctx, server: s, request: protocol.Request{ID: "diag", Method: "runtime.native.admin.diagnostics", Params: params}}
	r, _ := s.dispatchRuntimeProviders(rc, foreign)
	if r.response.OK || calls.Load() != 0 {
		t.Fatal("foreign scope reached controller")
	}
	r, _ = s.dispatchRuntimeProviders(rc, admin)
	if !r.response.OK || calls.Load() != 1 {
		t.Fatal(r.response.Error, calls.Load())
	}
	view := resultObject(t, r.response.Result)
	if view["gatewayStatus"] != "available" || view["gateway"].(map[string]any)["targetDenied"] != float64(2) {
		t.Fatal(view)
	}
	wrong.Store(true)
	r, _ = s.dispatchRuntimeProviders(rc, admin)
	if r.response.OK || calls.Load() != 2 {
		t.Fatal("foreign provider evidence accepted")
	}
}
