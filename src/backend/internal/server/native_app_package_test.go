package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/protocol"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/store"
	"nelvi/internal/workspace"
)

func TestInstalledNativeAppBindingAndAuthorization(t *testing.T) {
	repo := testStore(t)
	ctx := context.Background()
	s, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), DataDir: t.TempDir(), EventReplayCapacity: 32, RuntimeProviderTimeout: time.Minute, RuntimeRequestTimeout: time.Second}, repo)
	if err != nil {
		t.Fatal(err)
	}
	s.runtime = runtimeprovider.NewLocal()
	d := nar.NewDocument(nar.FormatApp, "org.example.editor", "1.0.0", "Editor")
	d.Permissions = []string{"org.example.editor.launch", "nelvi.runtime.use"}
	d.App = &nar.AppSpec{Type: nar.AppTypeNativeLinux, Native: &nar.NativeAppSpec{Image: "registry.example/editor@sha256:" + strings.Repeat("a", 64), CPUMilli: 1000, MemoryMiB: 1024, PIDs: 256, Network: "none", Persistence: "none"}, LaunchPermission: d.Permissions[0], Targets: []string{"workspace"}, Windows: []nar.WindowDefinition{{ID: "main", Title: "Editor", Initial: true}}}
	raw, err := nar.Encode(d)
	if err != nil {
		t.Fatal(err)
	}
	installed, err := s.narStore.InstallArtifact("editor.napp", raw)
	if err != nil {
		t.Fatal(err)
	}
	admin, ok := mustContextualUserRead(t, repo, mustListUsers(t, repo)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("missing admin")
	}
	c := &client{connectionID: "native-connection", clientInfo: protocol.ClientInfo{ClientInstanceID: "native-client"}}
	_, auth, err := repo.CreateSession(context.Background(), admin.ID, "native test", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	c.setAuth(admin, "test-token", auth)
	wc := &protocol.ClientContext{BundleID: installed.BundleID, AppID: d.ID, AppInstanceID: "instance-1", WindowID: "window-1", WindowType: "main"}
	create := map[string]any{"runtimeKind": "native-linux", "appId": d.ID, "capabilities": []string{"client-untrusted"}}
	dispatch := func(method string, params any, context *protocol.ClientContext) protocol.Response {
		raw, _ := json.Marshal(params)
		r := &requestContext{Context: ctx, server: s, client: c, request: protocol.Request{ID: "native", Method: method, Params: raw, Context: context}, startedAt: time.Now()}
		res, handled := s.dispatchRuntimeProviders(r, admin)
		if !handled {
			t.Fatal("not handled")
		}
		return res.response
	}
	denied := dispatch("runtime.sessions.create", create, wc)
	if denied.OK || denied.Error.Code != "PERMISSION_DENIED" {
		t.Fatalf("unassigned app: %#v", denied.Error)
	}
	if _, err = repo.AssignOrganizationBundle(context.Background(), admin.OrganizationID, installed.ID, installed.BundleID, true); err != nil {
		t.Fatal(err)
	}
	if got := dispatch("runtime.sessions.create", create, wc); got.OK || got.Error.Code != "PERMISSION_DENIED" {
		t.Fatal("native session without workspace admission accepted")
	}
	attachment, err := s.createClientWorkspace(ctx, c, admin)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.workspace.UpdateExecution(ctx, workspace.ExecutionInput{SessionID: attachment.Session.ID, ClientInstanceID: attachment.Lease.ClientInstanceID, ConnectionID: attachment.Lease.ConnectionID, Generation: attachment.Lease.Generation, Sequence: 1, Apps: []workspace.ExecutionApp{{ID: wc.AppInstanceID, AppID: d.ID, Lifecycle: "starting"}}}); err != nil {
		t.Fatal(err)
	}
	catalog, err := s.appCatalog(context.Background(), admin)

	if err != nil {
		t.Fatal(err)
	}
	catalogJSON, _ := json.Marshal(catalog)
	if !strings.Contains(string(catalogJSON), `"id":"org.example.editor"`) || !strings.Contains(string(catalogJSON), `"type":"native-linux"`) {
		t.Fatal("authorized native NAPP missing from catalog")
	}
	if got := dispatch("runtime.sessions.create", create, nil); got.OK || got.Error.Code != "PERMISSION_DENIED" {
		t.Fatalf("missing context: %#v", got.Error)
	}
	if got := dispatch("runtime.sessions.create", create, wc); got.OK || got.Error.Code != "RUNTIME_UNAVAILABLE" {
		t.Fatalf("no provider: %#v", got.Error)
	}
	var received runtimeprovider.Session
	calls := 0
	startupPhase := "graphics"
	lostCreate := true
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path == "/_nelvi/runtime/v1/sessions" {
			if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
				t.Error(err)
			}
			if lostCreate {
				lostCreate = false
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(runtimeprovider.ProviderResponse{State: runtimeprovider.SessionRunning})
			return
		}
		var a runtimeprovider.ActionRequest
		if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
			t.Error(err)
		}
		state := runtimeprovider.SessionRunning
		if a.Action == runtimeprovider.NativeStartupStatusAction {
			if startupPhase == "unavailable" {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if startupPhase == "ready" {
				_ = json.NewEncoder(w).Encode(runtimeprovider.ProviderResponse{State: runtimeprovider.SessionRunning})
			} else {
				_ = json.NewEncoder(w).Encode(runtimeprovider.ProviderResponse{State: runtimeprovider.SessionStarting, Attachment: map[string]any{"startupPhase": startupPhase}})
			}
			return
		}
		if a.Action == "terminate" {
			state = runtimeprovider.SessionTerminated
		}
		_ = json.NewEncoder(w).Encode(runtimeprovider.ProviderResponse{State: state, Attachment: map[string]any{"transport": "rfb-websocket"}})
	}))
	defer mock.Close()
	s.runtimeClient = runtimeprovider.Client{HTTP: mock.Client(), Token: strings.Repeat("x", 32)}
	caps := installedNativeCapabilities()
	fixture := runtimeprovider.Provider{ID: "lab", NodeID: "lab-node", Kind: "native-linux", Endpoint: mock.URL, Capabilities: caps, Metadata: map[string]any{"developmentFixture": true}}
	if _, err = s.runtime.RegisterProvider(ctx, fixture); err != nil {
		t.Fatal(err)
	}
	if got := dispatch("runtime.sessions.create", create, wc); got.OK || calls != 0 {
		t.Fatal("fixture accepted installed NAPP")
	}
	if err = s.runtime.RemoveProvider(ctx, fixture.ID); err != nil {
		t.Fatal(err)
	}
	// Direct in-process registry insertion is a mocked S7 provider. S6 HTTP registration rejects this capability.
	fixture.ID = "mock"
	fixture.NodeID = "mock-node"
	fixture.Metadata = nil
	fixture.Capabilities = append(fixture.Capabilities, runtimeprovider.NativeSessionStatusCapability)
	if _, err = s.runtime.RegisterProvider(ctx, fixture); err != nil {
		t.Fatal(err)
	}
	create["image"] = "evil.example/forged"
	if got := dispatch("runtime.sessions.create", create, wc); got.OK || calls != 0 {
		t.Fatal("caller image accepted")
	}
	delete(create, "image")
	cancelledWindow := *wc
	cancelledWindow.WindowID = "cancel-before-create"
	pending := dispatch("runtime.sessions.create", create, &cancelledWindow)
	if !pending.OK {
		t.Fatalf("pending reservation: %#v", pending.Error)
	}
	ended := dispatch("runtime.sessions.terminate", map[string]any{"sessionId": pending.Result.(runtimeprovider.Session).ID}, &cancelledWindow)
	if !ended.OK || ended.Result.(runtimeprovider.Session).State != runtimeprovider.SessionTerminated || calls != 0 {
		t.Fatal("pending termination issued a physical create")
	}
	got := dispatch("runtime.sessions.create", create, wc)
	if !got.OK {
		t.Fatalf("authorized binding: %#v", got.Error)
	}
	item := got.Result.(runtimeprovider.Session)
	if item.State != runtimeprovider.SessionPending || calls != 0 {
		t.Fatal("native create did not return durable pending intent")
	}
	s.reconcileRuntimeProviders(ctx)
	uncertain, e := s.runtime.GetSession(ctx, item.ID)
	if e != nil || uncertain.State != runtimeprovider.SessionPending || uncertain.Attachment["startupPhase"] != "creating" {
		t.Fatalf("lost response did not retain intent: %+v %v", uncertain, e)
	}
	for i := 0; i < 35; i++ {
		if i > 0 && i%2 == 1 {
			startupPhase = "unavailable"
		} else {
			startupPhase = "graphics"
		}
		s.reconcileRuntimeProviders(ctx)
		waiting, e := s.runtime.GetSession(ctx, item.ID)
		if e != nil || waiting.State != runtimeprovider.SessionStarting {
			t.Fatalf("slow startup incorrectly ended: %+v %v", waiting, e)
		}
	}
	startupPhase = "ready"
	s.reconcileRuntimeProviders(ctx)
	item, err = s.runtime.GetSession(ctx, item.ID)
	if err != nil || item.State != runtimeprovider.SessionRunning || calls != 37 {
		t.Fatalf("startup did not reconcile: %+v %v calls=%d", item, err, calls)
	}
	if received.Native == nil || received.Native.Spec != *d.App.Native || received.Native.AppInstanceID != wc.AppInstanceID || received.Native.WorkspaceSessionID != attachment.Session.ID || received.Native.WorkspaceGeneration != attachment.Lease.Generation || received.Native.WindowID != wc.WindowID || received.Native.BundleID != installed.BundleID || received.UserID != admin.ID || received.OrganizationID != admin.OrganizationID || len(received.RequiredCapabilities) != len(caps) {
		t.Fatalf("incorrect canonical binding: %#v", received)
	}
	if again := dispatch("runtime.sessions.create", create, wc); again.OK || calls != 37 {
		t.Fatal("duplicate native window accepted")
	}
	action := map[string]any{"sessionId": item.ID}
	wrong := *wc
	wrong.WindowID = "wrong"
	if bad := dispatch("runtime.sessions.attach", action, &wrong); bad.OK || calls != 37 {
		t.Fatal("wrong window accepted")
	}
	if bad := dispatch("runtime.sessions.attach", action, nil); bad.OK || calls != 37 {
		t.Fatal("missing action context accepted")
	}
	other := auth
	other.ID = "auth-other"
	c.setAuth(admin, "test-token", other)
	if bad := dispatch("runtime.sessions.attach", action, wc); bad.OK || calls != 37 {
		t.Fatal("other auth session accepted")
	}
	c.setAuth(admin, "test-token", auth)
	if ok := dispatch("runtime.sessions.attach", action, wc); !ok.OK {
		t.Fatalf("attach denied: %#v", ok.Error)
	}
	if _, ok := mustInstalledNativeStreamRead(t, s, ctx, admin, auth.ID, item.ID); !ok {
		t.Fatal("owner stream denied")
	}
	firstStream, streamOK, streamErr := s.installedNativeStreamProvider(ctx, admin, auth.ID, item.ID)
	if streamErr != nil || !streamOK {
		t.Fatalf("initial stream evidence unavailable: %v", streamErr)
	}
	savedGrant, ok := c.workspaceSnapshot()
	if !ok {
		t.Fatal("missing owner workspace lease")
	}
	foreignGrant := savedGrant
	foreignGrant.SessionID = "workspace-" + strings.Repeat("f", 32)
	c.setWorkspace(foreignGrant)
	if bad := dispatch("runtime.sessions.attach", action, wc); bad.OK {
		t.Fatal("foreign workspace accepted")
	}
	foreignGrant = savedGrant
	foreignGrant.ConnectionID = "foreign-connection"
	c.setWorkspace(foreignGrant)
	if bad := dispatch("runtime.sessions.attach", action, wc); bad.OK {
		t.Fatal("stale workspace connection accepted")
	}
	c.setWorkspace(savedGrant)
	if _, ok := mustInstalledNativeStreamRead(t, s, ctx, admin, other.ID, item.ID); ok {
		t.Fatal("foreign auth stream accepted")
	}
	foreign := admin
	foreign.ID = "foreign"
	if _, ok := mustInstalledNativeStreamRead(t, s, ctx, foreign, auth.ID, item.ID); ok {
		t.Fatal("foreign user stream accepted")
	}
	// Reattachment rotates the connection even when the generation stays the
	// same. The old report cannot authorize the new controller.
	reattached, err := s.workspaceLeases.Claim(ctx, workspace.LeaseClaim{SessionID: savedGrant.SessionID, UserID: admin.ID, OrganizationID: admin.OrganizationID, ClientInstanceID: savedGrant.ClientInstanceID, ConnectionID: "native-reconnected", Generation: savedGrant.Generation})
	if err != nil || reattached.Generation != savedGrant.Generation {
		t.Fatalf("workspace reattach: %+v %v", reattached, err)
	}
	c.setWorkspace(reattached)
	if _, ok := mustInstalledNativeStreamRead(t, s, ctx, admin, auth.ID, item.ID); ok {
		t.Fatal("stale execution report authorized reattached stream")
	}
	if bad := dispatch("runtime.sessions.attach", action, wc); bad.OK {
		t.Fatal("stale execution report authorized attach")
	}
	if got := dispatch("runtime.sessions.get", action, wc); !got.OK {
		t.Fatal("read-only recovery inspection denied before execution report")
	}
	if err = s.workspace.UpdateExecution(ctx, workspace.ExecutionInput{SessionID: reattached.SessionID, ClientInstanceID: reattached.ClientInstanceID, ConnectionID: reattached.ConnectionID, Generation: reattached.Generation, Sequence: 1, Apps: []workspace.ExecutionApp{{ID: wc.AppInstanceID, AppID: d.ID, Lifecycle: "background"}}}); err != nil {
		t.Fatal(err)
	}
	newStream, ok, err := s.installedNativeStreamProvider(ctx, admin, auth.ID, item.ID)
	if err != nil || !ok || firstStream.sameAttachment(newStream) {
		t.Fatalf("rotated connection did not fence prior stream: %v %v", ok, err)
	}
	if got := dispatch("runtime.sessions.attach", action, wc); !got.OK {
		t.Fatal("fresh execution evidence denied")
	}
	// Repeated reads must not fence an unchanged connection, but takeover must.
	stable, ok, err := s.installedNativeStreamProvider(ctx, admin, auth.ID, item.ID)
	if err != nil || !ok || !stable.sameAttachment(newStream) {
		t.Fatal("unchanged owner lost stream authority")
	}
	taken, err := s.workspaceLeases.Takeover(ctx, workspace.LeaseClaim{SessionID: reattached.SessionID, UserID: admin.ID, OrganizationID: admin.OrganizationID, ClientInstanceID: "native-new-client", ConnectionID: "native-new-connection"})
	if err != nil || taken.Generation <= reattached.Generation {
		t.Fatalf("workspace takeover: %+v %v", taken, err)
	}
	if _, ok := mustInstalledNativeStreamRead(t, s, ctx, admin, auth.ID, item.ID); ok {
		t.Fatal("previous owner report survived takeover")
	}
	if err = s.workspace.UpdateExecution(ctx, workspace.ExecutionInput{SessionID: taken.SessionID, ClientInstanceID: taken.ClientInstanceID, ConnectionID: taken.ConnectionID, Generation: taken.Generation, Sequence: 1, Apps: []workspace.ExecutionApp{{ID: wc.AppInstanceID, AppID: d.ID, Lifecycle: "active"}}}); err != nil {
		t.Fatal(err)
	}
	takenStream, ok, err := s.installedNativeStreamProvider(ctx, admin, auth.ID, item.ID)
	if err != nil || !ok || newStream.sameAttachment(takenStream) {
		t.Fatalf("takeover did not fence old stream: %v %v", ok, err)
	}
	if bad := dispatch("runtime.sessions.attach", action, wc); bad.OK {
		t.Fatal("old control connection survived takeover")
	}
	c.setWorkspace(taken)
	savedGrant = taken
	if err = s.workspaceLeases.Release(ctx, savedGrant); err != nil {
		t.Fatal(err)
	}
	if _, ok := mustInstalledNativeStreamRead(t, s, ctx, admin, auth.ID, item.ID); ok {
		t.Fatal("stream without active workspace lease accepted")
	}
	if current, e := s.nativeLoginBindingCurrent(ctx, item); e != nil || !current {
		t.Fatalf("workspace detach revoked process authority: %v %v", current, e)
	}
	if _, err = repo.AssignOrganizationBundle(context.Background(), admin.OrganizationID, installed.ID, installed.BundleID, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := mustInstalledNativeStreamRead(t, s, ctx, admin, auth.ID, item.ID); ok {
		t.Fatal("revoked stream accepted")
	}
	if got := dispatch("runtime.sessions.attach", action, wc); got.OK {
		t.Fatal("revoked attachment accepted")
	}
	if got := dispatch("runtime.sessions.terminate", action, wc); !got.OK || got.Result.(runtimeprovider.Session).State != runtimeprovider.SessionTerminated {
		t.Fatalf("owner termination denied: %#v", got.Error)
	}
}

func TestS6InstalledNativeProviderRegistrationBlocked(t *testing.T) {
	repo := testStore(t)
	token := strings.Repeat("x", 32)
	s, err := newTestServer(t, config.Config{ServiceToken: token, BundleDir: t.TempDir(), DataDir: t.TempDir(), EventReplayCapacity: 32}, repo)
	if err != nil {
		t.Fatal(err)
	}
	s.runtime = runtimeprovider.NewLocal()
	p := runtimeprovider.Provider{ID: "native", NodeID: "node", Kind: "native-linux", Endpoint: "http://runtime:8090", Capabilities: installedNativeCapabilities()}
	raw, _ := json.Marshal(p)
	r := httptest.NewRequest(http.MethodPost, "/_nelvi/internal/runtime/providers/register", strings.NewReader(string(raw)))
	r.Header.Set("Authorization", "NelviService "+token)
	w := httptest.NewRecorder()
	s.handleRuntimeProviderRegister(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("registration: %d %s", w.Code, w.Body.String())
	}
}
