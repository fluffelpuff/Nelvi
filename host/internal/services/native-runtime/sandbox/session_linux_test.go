package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func lifecycleFixture(t *testing.T) (*sessionLedger, sessionRecord) {
	t.Helper()
	if os.Geteuid() != 0 || os.Getegid() != 0 {
		t.Skip("manager-owned filesystem tests require root")
	}
	root := t.TempDir()
	if e := os.Mkdir(filepath.Join(root, "profiles"), 0700); e != nil {
		t.Fatal(e)
	}
	sessions := filepath.Join(root, "sessions")
	dir := filepath.Join(sessions, ".lifecycle")
	if e := os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	l := &sessionLedger{root: root, dir: dir, epoch: strings.Repeat("a", 64), records: map[string]sessionRecord{}}
	l.readMountInfo = func() ([]byte, error) { return []byte(testManagedMount(root)), nil }
	req := fixture()
	r := sessionRecord{Version: 1, Status: SessionStatus{Binding: bindingFor(req), Phase: "constructing"}, Mapping: req.Mapping, Limits: req.Limits, Epoch: l.epoch}
	return l, r
}
func testManagedMount(root string) string {
	return fmt.Sprintf("11 10 254:1 / %s rw,nosuid,nodev - ext4 /dev/vda1 rw\n", root)
}
func testSessionMount(root string, b SessionBinding) string {
	dir := filepath.Join(root, "sessions", b.Session)
	lower := filepath.Join(root, "apps", b.App, "revisions", b.Revision, "rootfs")
	return fmt.Sprintf("12 11 0:44 / %s/rootfs rw,nosuid,nodev - overlay overlay rw,lowerdir=%s,upperdir=%s/upper,workdir=%s/work\n", dir, lower, dir, dir)
}
func createTestBundle(t *testing.T, l *sessionLedger, r *sessionRecord) {
	t.Helper()
	dir := l.bundle(r.Status.Binding.Session)
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	var e error
	r.Bundle, e = ownedDirectory(dir)
	if e != nil {
		t.Fatal(e)
	}
	for _, n := range []string{"upper", "work", "rootfs"} {
		if e = os.Mkdir(filepath.Join(dir, n), 0700); e != nil {
			t.Fatal(e)
		}
	}
	if e = os.WriteFile(filepath.Join(dir, "upper", "private-data"), []byte("session-only"), 0600); e != nil {
		t.Fatal(e)
	}
}
func TestP5SessionOverlayEvidence(t *testing.T) {
	b := bindingFor(fixture())
	root := "/var/lib/nelvi/native"
	valid := testManagedMount(root) + testSessionMount(root, b)
	if id, e := sessionOverlayMount(valid, root, b); e != nil || id != "12" {
		t.Fatal(id, e)
	}
	peer := b
	peer.Session = "session-bbbbbbbbbbbbbbbbbbbbbbbb"
	if id, e := sessionOverlayMount(valid+strings.Replace(testSessionMount(root, peer), "12 11", "13 11", 1), root, b); e != nil || id != "12" {
		t.Fatal(id, e)
	}
	if id, e := sessionOverlayMount(testManagedMount(root), root, b); e != nil || id != "" {
		t.Fatal(id, e)
	}
	for name, bad := range map[string]string{
		"foreign backing":  strings.Replace(valid, "lowerdir="+root+"/apps/", "lowerdir=/foreign/", 1),
		"peer upper":       strings.Replace(valid, "upperdir="+root+"/sessions/"+b.Session, "upperdir="+root+"/sessions/"+peer.Session, 1),
		"nested":           valid + fmt.Sprintf("13 12 0:99 / %s/sessions/%s/rootfs/tmp rw - tmpfs tmpfs rw\n", root, b.Session),
		"propagated":       strings.Replace(valid, " - overlay", " shared:5 - overlay", 1),
		"wrong type":       strings.Replace(valid, " - overlay overlay", " - tmpfs tmpfs", 1),
		"duplicate":        valid + testSessionMount(root, b),
		"foreign ancestor": valid + fmt.Sprintf("13 11 0:99 / %s/sessions rw - tmpfs tmpfs rw\n", root),
	} {
		t.Run(name, func(t *testing.T) {
			if _, e := sessionOverlayMount(bad, root, b); e == nil {
				t.Fatal("accepted foreign mount")
			}
		})
	}
}
func TestP5JournalPersistsBindingAndRejectsMutation(t *testing.T) {
	l, r := lifecycleFixture(t)
	if e := l.save(r); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(l.dir, r.Status.Binding.Session+".json")
	saved, e := readSessionRecord(path)
	if e != nil || saved.Status.Binding != r.Status.Binding {
		t.Fatal(saved, e)
	}
	r.Status.Binding.Revision = strings.Repeat("b", 64)
	if e = l.save(r); e == nil {
		t.Fatal("revision replaced")
	}
	if !l.blocked {
		t.Fatal("journal did not block on conflict")
	}
	saved, e = readSessionRecord(path)
	if e != nil || saved.Status.Binding.Revision != fixture().Revision {
		t.Fatal("original binding lost", e)
	}
	if e = os.Chmod(path, 0644); e != nil {
		t.Fatal(e)
	}
	if _, e = readSessionRecord(path); e == nil {
		t.Fatal("public journal accepted")
	}
}
func TestP5JournalRejectsFalseReadyAndInvalidExit(t *testing.T) {
	_, r := lifecycleFixture(t)
	r.Status.GraphicsReady = true
	if r.valid() {
		t.Fatal("inferred graphics ready")
	}
	r.Status.GraphicsReady = false
	r.Status.Phase = "running"
	if r.valid() {
		t.Fatal("inferred Core running")
	}
	r.Status.Phase = "constructing"
	r.Status.Exit = &SessionExit{Code: 0}
	if r.valid() {
		t.Fatal("exit without process")
	}
}
func TestP5StartGateAndFailureCleanup(t *testing.T) {
	l, r := lifecycleFixture(t)
	peer := r
	peer.Status.Binding.Session = "session-bbbbbbbbbbbbbbbbbbbbbbbb"
	peer.Mapping.Base += uint32(mappingSize)
	createTestBundle(t, l, &peer)
	if e := l.save(peer); e != nil {
		t.Fatal(e)
	}
	req := fixture()
	req.Seccomp = nil
	called := false
	authorized := false
	verified := false
	m := &Manager{lifecycle: l, allocate: testResourceAllocation, admit: func(Limits) error { return nil }, verifyRoot: func(context.Context, Request) error { verified = true; return nil }, create: func(_ context.Context, got Request, _ []Mapping, own func(string) error) (Created, error) {
		called = true
		if !authorized || !verified {
			t.Fatal("untrusted create")
		}
		path := filepath.Join(l.dir, got.Session+".json")
		saved, e := readSessionRecord(path)
		if e != nil || saved.Status.Phase != "constructing" || saved.Bundle.present() || saved.Limits != got.Limits || got.Limits.Memory != 1<<30 || got.Limits.CPUQuota != 100000 {
			t.Fatal("missing committed pre-create intent", saved, e)
		}
		dir := l.bundle(got.Session)
		if e = os.Mkdir(dir, 0700); e != nil {
			t.Fatal(e)
		}
		if e = own(dir); e != nil {
			t.Fatal(e)
		}
		saved, e = readSessionRecord(path)
		if e != nil || !saved.Bundle.present() {
			t.Fatal("missing bundle ownership", e)
		}
		if e = os.Mkdir(filepath.Join(dir, "upper"), 0700); e != nil {
			t.Fatal(e)
		}
		return Created{}, errors.New("simulated create failure before runc")
	}}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, e := m.StartSession(ctx, req, nil, func(Request) error { return errors.New("denied") }); e == nil || called || verified {
		t.Fatal("unauthorized start")
	}
	if _, e := os.Lstat(l.bundle(req.Session)); !os.IsNotExist(e) {
		t.Fatal("denied request mutated storage")
	}
	if _, e := m.StartSession(ctx, req, []Mapping{req.Mapping}, func(Request) error { return nil }); e == nil || called {
		t.Fatal("mapping conflict accepted")
	}
	status, e := m.StartSession(ctx, req, nil, func(Request) error { authorized = true; return nil })
	if e == nil || !called || status.Phase != "failed" || !status.CleanupComplete || status.ProcessStarted || status.GraphicsReady {
		t.Fatal(status, e)
	}
	if _, e = os.Lstat(l.bundle(req.Session)); !os.IsNotExist(e) {
		t.Fatal("owned failed bundle retained", e)
	}
	if _, e = os.Stat(filepath.Join(l.bundle(peer.Status.Binding.Session), "upper", "private-data")); e != nil {
		t.Fatal("peer changed", e)
	}
	if _, e = m.StartSession(ctx, req, nil, func(Request) error { return nil }); e == nil {
		t.Fatal("session ID reused")
	}
}
func TestP5StopIsAuthorizedAndIdempotent(t *testing.T) {
	l, r := lifecycleFixture(t)
	createTestBundle(t, l, &r)
	if e := l.save(r); e != nil {
		t.Fatal(e)
	}
	m := &Manager{lifecycle: l}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	b := r.Status.Binding
	allow := func(SessionBinding) error { return nil }
	wrong := b
	wrong.Revision = strings.Repeat("b", 64)
	if _, e := m.StopSession(ctx, wrong, allow, 0); e == nil {
		t.Fatal("cross-revision stop accepted")
	}
	if _, e := m.StopSession(ctx, b, func(SessionBinding) error { return errors.New("denied") }, 0); e == nil {
		t.Fatal("unauthorized stop accepted")
	}
	if _, e := os.Stat(l.bundle(b.Session)); e != nil {
		t.Fatal("unauthorized stop mutated bundle", e)
	}
	got, e := m.StopSession(ctx, b, allow, 0)
	if e != nil || !got.CleanupComplete || got.GraphicsReady || got.Exit != nil {
		t.Fatal(got, e)
	}
	again, e := m.StopSession(ctx, b, allow, 0)
	if e != nil || again.Phase != got.Phase || !again.CleanupComplete {
		t.Fatal(again, e)
	}
	if _, e = m.SessionStatus(b, nil); e == nil {
		t.Fatal("status disclosed")
	}
	if _, e = m.sessionReservations(b.Session, nil); e == nil {
		t.Fatal("terminal ID reused")
	}
}
func TestP5RestartReconciliation(t *testing.T) {
	l, r := lifecycleFixture(t)
	createTestBundle(t, l, &r)
	if e := l.save(r); e != nil {
		t.Fatal(e)
	}
	protected := filepath.Join(l.root, "profiles")
	if e := os.MkdirAll(protected, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(protected, "keep"), []byte("profile"), 0600); e != nil {
		t.Fatal(e)
	}
	l.epoch = strings.Repeat("b", 64)
	absent := func(Request) error { return nil }
	if e := l.reconcileInterrupted(absent); e != nil {
		t.Fatal(e)
	}
	recovered, e := readSessionRecord(filepath.Join(l.dir, r.Status.Binding.Session+".json"))
	if e != nil || recovered.Status.Phase != "failed" || recovered.Status.Reason != "runtime-interrupted" || !recovered.terminal() || recovered.Status.Exit != nil {
		t.Fatal(recovered, e)
	}
	if _, e = os.Lstat(l.bundle(r.Status.Binding.Session)); !os.IsNotExist(e) {
		t.Fatal("stale bundle not removed", e)
	}
	if b, e := os.ReadFile(filepath.Join(protected, "keep")); e != nil || string(b) != "profile" {
		t.Fatal("protected data changed", e)
	}
	if e = l.reconcileInterrupted(absent); e != nil {
		t.Fatal("recovery not idempotent", e)
	}
}
func TestP5RecoveryPreservesUnknownResources(t *testing.T) {
	for _, name := range []string{"same epoch", "foreign bundle", "wrong inode", "live resources", "mount remains", "unexpected bundle entry"} {
		t.Run(name, func(t *testing.T) {
			l, r := lifecycleFixture(t)
			createTestBundle(t, l, &r)
			if e := l.save(r); e != nil {
				t.Fatal(e)
			}
			l.epoch = strings.Repeat("b", 64)
			absent := func(Request) error { return nil }
			dir := l.bundle(r.Status.Binding.Session)
			switch name {
			case "same epoch":
				l.epoch = r.Epoch
			case "foreign bundle":
				if e := os.Mkdir(l.bundle("session-cccccccccccccccccccccccc"), 0700); e != nil {
					t.Fatal(e)
				}
			case "wrong inode":
				if e := os.Rename(dir, filepath.Join(l.root, "old-bundle")); e != nil {
					t.Fatal(e)
				}
				if e := os.Mkdir(dir, 0700); e != nil {
					t.Fatal(e)
				}
			case "live resources":
				absent = func(Request) error { return errors.New("resources present") }
			case "mount remains":
				l.readMountInfo = func() ([]byte, error) {
					return []byte(testManagedMount(l.root) + testSessionMount(l.root, r.Status.Binding)), nil
				}
			case "unexpected bundle entry":
				if e := os.WriteFile(filepath.Join(dir, "foreign"), nil, 0600); e != nil {
					t.Fatal(e)
				}
			}
			if e := l.reconcileInterrupted(absent); e == nil {
				t.Fatal("unsafe recovery succeeded")
			}
			if _, e := os.Stat(dir); e != nil {
				t.Fatal("unsafe removal", e)
			}
			if l.records[r.Status.Binding.Session].terminal() {
				t.Fatal("false cleanup success")
			}
		})
	}
}
func TestP5NamespacePeerAndMappingChecks(t *testing.T) {
	l, r := lifecycleFixture(t)
	if e := l.save(r); e != nil {
		t.Fatal(e)
	}
	m := &Manager{lifecycle: l}
	reserved, e := m.sessionReservations("session-bbbbbbbbbbbbbbbbbbbbbbbb", nil)
	if e != nil || len(reserved) != 1 || checkMapping(r.Mapping, reserved) == nil {
		t.Fatal("active reservation missing", e)
	}
	a, b := map[string]string{}, map[string]string{}
	for _, n := range sessionNamespaces {
		a[n] = n + "-a"
		b[n] = n + "-b"
	}
	if e = namespaceDisjoint(a, b); e != nil {
		t.Fatal(e)
	}
	b["net"] = a["net"]
	if namespaceDisjoint(a, b) == nil {
		t.Fatal("peer network namespace accepted")
	}
	delete(b, "net")
	if namespaceDisjoint(a, b) == nil {
		t.Fatal("missing namespace accepted")
	}
}
func TestP5RealChildExitEvidence(t *testing.T) {
	l, r := lifecycleFixture(t)
	createTestBundle(t, l, &r)
	input, write, e := os.Pipe()
	if e != nil {
		t.Fatal(e)
	}
	defer input.Close()
	defer write.Close()
	cmd := exec.Command("/bin/sh", "-c", "read x; exit 17")
	cmd.Stdin = input
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	r.PID = cmd.Process.Pid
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
	p := &directProcess{cmd: cmd, group: &directCgroup{identity: r.Cgroup}, request: r.request(), guestPID: r.PID, startTime: r.StartTime, done: make(chan struct{})}
	l.processes = map[string]*directProcess{r.Status.Binding.Session: p}
	go func() { _ = cmd.Wait(); p.exit, p.exitErr = directCommandStatus(cmd); close(p.done) }()
	defer func() { _ = cmd.Process.Kill(); <-p.done }()
	if _, e = write.WriteString("go\n"); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if e = l.waitExit(ctx, &r); e != nil {
		t.Fatal(e)
	}

	if r.Status.Exit == nil || r.Status.Exit.Code != 17 || r.Status.Exit.Signal != 0 || r.Status.Phase != "stopping" {
		t.Fatal(r.Status)
	}
	if exited, e := l.pollExit(&r); !exited || e != nil {
		t.Fatal("double reaping", e)
	}
	saved, e := readSessionRecord(filepath.Join(l.dir, r.Status.Binding.Session+".json"))
	if e != nil || saved.Status.Exit == nil || saved.Status.Exit.Code != 17 {
		t.Fatal("exit not durable", e)
	}
}
func TestP5MissingRuntimeResourcesDoNotProveChildExit(t *testing.T) {
	l, r := lifecycleFixture(t)
	createTestBundle(t, l, &r)
	cmd := exec.Command("/bin/sleep", "30")
	if e := cmd.Start(); e != nil {
		t.Fatal(e)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	var e error
	r.PID = cmd.Process.Pid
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
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	status, e := l.finish(ctx, r, 0)
	if e == nil || status.CleanupComplete || status.Phase != "recovery-required" {
		t.Fatal(status, e)
	}
	if _, e = os.Stat(l.bundle(r.Status.Binding.Session)); e != nil {
		t.Fatal("live child bundle removed", e)
	}
	if start, e := processStart(r.PID); e != nil || start != r.StartTime {
		t.Fatal("unknown child was altered", e)
	}
}

func TestPauseKernelEvidence(t *testing.T) {
	for _, c := range []struct {
		raw, want string
		ok        bool
	}{
		{"populated 1\nfrozen 1\n", "1", true}, {"populated 1\nfrozen 0\n", "0", true},
		{"populated 1\n", "1", false}, {"frozen 1\nfrozen 1\n", "1", false}, {"frozen 0\n", "1", false}, {"frozen 1 extra\n", "1", false},
	} {
		if got := pauseEventsMatch(c.raw, c.want); got != c.ok {
			t.Fatalf("%q: %v", c.raw, got)
		}
	}
	l, r := lifecycleFixture(t)
	if e := l.save(r); e != nil {
		t.Fatal(e)
	}
	m := &Manager{lifecycle: l}
	if _, e := m.SetSessionPaused(context.Background(), r.Status.Binding, func(SessionBinding) error { return errors.New("denied") }, true); e == nil {
		t.Fatal("unauthorized pause")
	}
	if _, e := m.SetSessionPaused(context.Background(), r.Status.Binding, func(SessionBinding) error { return nil }, true); e == nil {
		t.Fatal("unstarted session paused")
	}
	if l.records[r.Status.Binding.Session].Status.Phase != "constructing" {
		t.Fatal("failed admission mutated record")
	}
}
