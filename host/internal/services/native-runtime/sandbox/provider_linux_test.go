package sandbox

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProviderRevisionBinding(t *testing.T) {
	p := planFixture()
	revision, err := p.RevisionID()
	if err != nil {
		t.Fatal(err)
	}
	e := ProviderExecution{Identity: ProviderIdentity{ProviderID: "provider-1", SessionID: "session-" + strings.Repeat("a", 24), OrganizationID: "org-1", UserID: "user-1", AppID: p.App, ArtifactSHA256: p.ArtifactDigest, RevisionSHA256: revision}, Revision: revision, Plan: p, Limits: fixture().Limits, Args: []string{"/usr/bin/firefox"}}
	r, err := e.request(Mapping{Base: 65536})
	if err != nil || r.Provider == nil || *r.Provider != e.Identity || !r.Graphical || r.Limits != e.Limits.appLimits() {
		t.Fatalf("binding: %+v %v", r, err)
	}
	bad := e
	bad.Args = []string{"/usr/bin/foreign"}
	if _, err = bad.request(Mapping{Base: 65536}); err == nil {
		t.Fatal("unsigned launcher accepted")
	}
	bad = e
	bad.Identity.RevisionSHA256 = strings.Repeat("f", 64)
	if _, err = bad.request(Mapping{Base: 65536}); err == nil {
		t.Fatal("foreign revision accepted")
	}
	e.Identity.ArtifactSHA256 = strings.Repeat("b", 64)
	if _, err = e.request(Mapping{Base: 65536}); err == nil {
		t.Fatal("foreign artifact accepted")
	}
}

func TestProviderJournalBinding(t *testing.T) {
	l, r := lifecycleFixture(t)
	p := ProviderIdentity{ProviderID: "provider-1", SessionID: r.Status.Binding.Session, OrganizationID: "org-1", UserID: "user-1", AppID: r.Status.Binding.App, ArtifactSHA256: strings.Repeat("a", 64), RevisionSHA256: r.Status.Binding.Revision}
	r.Provider = &p
	if err := l.save(r); err != nil {
		t.Fatal(err)
	}
	m := &Manager{lifecycle: l}
	o, err := m.ProviderStatus(p.SessionID)
	if err != nil || !o.Found || o.Identity != p {
		t.Fatalf("status: %+v %v", o, err)
	}
	inv, err := m.ProviderInventory()
	if err != nil || len(inv) != 1 || inv[0] != p {
		t.Fatalf("inventory: %+v %v", inv, err)
	}
	other := p
	other.UserID = "user-2"
	if _, err = m.ProviderStop(context.Background(), other); err == nil {
		t.Fatal("foreign user accepted")
	}
	r.Provider = &other
	if err = l.save(r); err == nil || !l.blocked {
		t.Fatal("immutable provider binding changed")
	}
	if _, err = m.ProviderStatus(p.SessionID); err == nil {
		t.Fatal("blocked journal accepted")
	}
}

func TestP6NetworkBindingIsImmutable(t *testing.T) {
	l, r := lifecycleFixture(t)
	r.Graphical = true
	r.Provider = &ProviderIdentity{ProviderID: "provider-1", SessionID: r.Status.Binding.Session, OrganizationID: "org-1", UserID: "user-1", AppID: r.Status.Binding.App, ArtifactSHA256: strings.Repeat("a", 64), RevisionSHA256: r.Status.Binding.Revision}
	if e := l.save(r); e != nil {
		t.Fatal(e)
	}
	m := &Manager{lifecycle: l}
	if _, e := m.ProviderNetwork(context.Background(), *r.Provider); e == nil {
		t.Fatal("offline session accepted")
	}
	r.PublicInternet = true
	if e := l.save(r); e == nil || !l.blocked {
		t.Fatal("network permission changed after durable admission")
	}
}

func TestProviderObservesExitBeforeGraphics(t *testing.T) {
	l, r := lifecycleFixture(t)
	r.Graphical = true
	p := ProviderIdentity{ProviderID: "provider-1", SessionID: r.Status.Binding.Session, OrganizationID: "org-1", UserID: "user-1", AppID: r.Status.Binding.App, ArtifactSHA256: strings.Repeat("a", 64), RevisionSHA256: r.Status.Binding.Revision}
	r.Provider = &p
	createTestBundle(t, l, &r)
	cmd := exec.Command("/bin/sh", "-c", "sleep 0.1; exit 0")
	if e := cmd.Start(); e != nil {
		t.Fatal(e)
	}
	r.PID = cmd.Process.Pid
	var e error
	r.StartTime, e = processStart(r.PID)
	if e != nil {
		t.Fatal(e)
	}
	r.Namespaces, e = namespaces(r.PID)
	if e != nil {
		t.Fatal(e)
	}
	r.Cgroup = fileIdentity{1, 1}
	r.MountID = "12"
	r.Device = "254:0"
	r.Status.Phase = "starting"
	r.Status.ProcessStarted = true
	if e = l.save(r); e != nil {
		t.Fatal(e)
	}
	proc := &directProcess{cmd: cmd, group: &directCgroup{identity: r.Cgroup}, request: r.request(), guestPID: r.PID, startTime: r.StartTime, done: make(chan struct{})}
	l.processes = map[string]*directProcess{p.SessionID: proc}
	go func() { _ = cmd.Wait(); proc.exit, proc.exitErr = directCommandStatus(cmd); close(proc.done) }()
	defer func() { _ = cmd.Process.Kill(); <-proc.done }()
	select {
	case <-proc.done:
	case <-time.After(2 * time.Second):
		t.Fatal("child did not exit")
	}
	m := &Manager{lifecycle: l}
	o, e := m.ProviderObserve(context.Background(), p.SessionID)
	if e != nil || !o.Found || o.Status.Exit == nil || o.Status.Exit.Code != 0 || o.Status.Phase != "stopping" || o.Status.GraphicsReady || o.Status.CleanupComplete || o.Status.Diagnostic == nil || o.Status.Diagnostic.Code != "NATIVE_START_PROCESS_EXITED" {
		t.Fatalf("unreported clean pre-frame exit: %+v %v", o, e)
	}
	o, e = m.ProviderProbe(context.Background(), p)
	if e != nil || o.Status.Exit == nil || o.Status.CleanupComplete {
		t.Fatalf("startup observation lost exit: %+v %v", o, e)
	}
}

func TestNativeUpdateManagerChecksPersistedState(t *testing.T) {
	l, r := lifecycleFixture(t)
	r.Status.Phase = "failed"
	r.Status.CleanupComplete = true
	if err := l.save(r); err != nil {
		t.Fatal(err)
	}
	m := &Manager{lifecycle: l}
	h := providerControlHandler{manager: m}
	call := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, providerControlRoot+"/update", strings.NewReader("{}")))
		return w
	}
	w := call()
	var got NativeUpdateStatus
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Status != "current" || got.SessionRecordVersion != sessionRecordVersion {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	path := filepath.Join(l.dir, r.Status.Binding.Session+".json")
	r.Version++
	invalid, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, invalid, 0600); err != nil {
		t.Fatal(err)
	}
	if w = call(); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("unsupported version accepted: %d %s", w.Code, w.Body.String())
	}
	still, err := os.ReadFile(path)
	if err != nil || string(still) != string(invalid) {
		t.Fatal("unsupported state was modified", err)
	}
}

func TestNativeUpdateManagerRejectsUnreconciledInventory(t *testing.T) {
	l, r := lifecycleFixture(t)
	r.Status.Phase = "failed"
	r.Status.CleanupComplete = true
	if err := l.save(r); err != nil {
		t.Fatal(err)
	}
	m := &Manager{lifecycle: l}
	original := filepath.Join(l.dir, r.Status.Binding.Session+".json")
	other := r
	other.Status.Binding.Session = "session-" + strings.Repeat("b", 24)
	if other.Status.Binding.Session == r.Status.Binding.Session {
		other.Status.Binding.Session = "session-" + strings.Repeat("c", 24)
	}
	other.Version++
	raw, err := json.Marshal(other)
	if err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(l.dir, other.Status.Binding.Session+".json")
	if err := os.WriteFile(foreign, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CheckNativeUpdate(); err == nil {
		t.Fatal("unreconciled record accepted")
	}
	if err := os.Remove(original); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CheckNativeUpdate(); err == nil {
		t.Fatal("replacement record accepted")
	}
	if still, err := os.ReadFile(foreign); err != nil || string(still) != string(raw) {
		t.Fatal("unreconciled state was modified", err)
	}
}
