package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"nelvi.host/internal/services/native-runtime/common"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var sessionNamespaces = []string{"pid", "mnt", "user", "net", "ipc", "uts", "cgroup"}
var sessionResourceCounters = []string{"pids.events", "memory.events", "cpu.stat", "io.stat", "pids.current", "memory.current", "memory.peak", "memory.max", "memory.high", "cpu.max", "cpu.weight"}

func validResourceCounter(name string) bool {
	for _, n := range sessionResourceCounters {
		if n == name {
			return true
		}
	}
	return false
}

const sessionCleanupBudget = 15 * time.Second

func sessionCgroup(id string) string { return filepath.Join(cgroupRoot, appsGroup, id) }
func kernelDirectory(path string) (fileIdentity, error) {
	if e := privateDir(path); e != nil {
		return fileIdentity{}, e
	}
	s, e := os.Lstat(path)
	if e != nil {
		return fileIdentity{}, e
	}
	st, ok := s.Sys().(*syscall.Stat_t)
	if !ok || st.Gid != 0 {
		return fileIdentity{}, errors.New("P5_CGROUP_OWNER")
	}
	return fileIdentity{uint64(st.Dev), st.Ino}, nil
}
func (r sessionRecord) checkCgroup() error {
	ident, e := kernelDirectory(sessionCgroup(r.Status.Binding.Session))
	if e != nil || !r.Cgroup.present() || ident != r.Cgroup {
		return errors.New("P5_SESSION_CGROUP_IDENTITY")
	}
	return nil
}
func (l *sessionLedger) checkBundle(r sessionRecord) error {
	ident, e := ownedDirectory(l.bundle(r.Status.Binding.Session))
	if e != nil || !r.Bundle.present() || ident != r.Bundle {
		return errors.New("P5_BUNDLE_IDENTITY_MISMATCH")
	}
	return nil
}
func (l *sessionLedger) ownedProcess(r sessionRecord) (*directProcess, error) {
	p := l.processes[r.Status.Binding.Session]
	if p == nil || p.guestPID != r.PID || p.startTime != r.StartTime || p.group == nil || p.group.identity != r.Cgroup || p.request.Session != r.Status.Binding.Session || p.request.App != r.Status.Binding.App || p.request.Revision != r.Status.Binding.Revision || p.request.Mapping != r.Mapping || p.request.GraphicsProtocol != r.Status.GraphicsProtocol || r.Epoch != l.epoch {
		return nil, errors.New("P5_SESSION_PROCESS_IDENTITY")
	}
	return p, nil
}
func namespaces(pid int) (map[string]string, error) {
	out := map[string]string{}
	for _, n := range sessionNamespaces {
		v, e := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "ns", n))
		if e != nil {
			return nil, e
		}
		out[n] = v
	}
	return out, nil
}
func namespaceDisjoint(a, b map[string]string) error {
	for _, n := range sessionNamespaces {
		if a[n] == "" || b[n] == "" || a[n] == b[n] {
			return fmt.Errorf("P5_SESSION_NAMESPACE_CONFLICT: %s", n)
		}
	}
	return nil
}
func sameNamespaces(a, b map[string]string) bool {
	for _, n := range sessionNamespaces {
		if a[n] == "" || a[n] != b[n] {
			return false
		}
	}
	return true
}
func (l *sessionLedger) ownedState(ctx context.Context, r sessionRecord) (Created, error) {
	if e := l.checkBundle(r); e != nil {
		return Created{}, e
	}
	if e := r.checkCgroup(); e != nil {
		return Created{}, e
	}
	p, e := l.ownedProcess(r)
	if e != nil {
		return Created{}, e
	}
	state, e := p.state(ctx, l.bundle(r.Status.Binding.Session))
	if e != nil {
		return Created{}, e
	}
	switch state.Status {
	case "stopped":
		if state.PID != 0 {
			return Created{}, errors.New("P5_STOPPED_PID_PRESENT")
		}
	case "created", "running", "paused":
		if state.PID != r.PID || r.Status.Exit != nil {
			return Created{}, errors.New("P5_NATIVE_PID_MISMATCH")
		}
		if e = p.liveIdentity(); e != nil {
			return Created{}, e
		}
		ns, e := namespaces(state.PID)
		if e != nil || !sameNamespaces(ns, r.Namespaces) {
			return Created{}, errors.New("P5_SESSION_NAMESPACE_IDENTITY")
		}
		if e = verifyCreatedIdentity(r.request(), state); e != nil {
			return Created{}, e
		}
		// Cleanup uses independently attested identity even when filter
		// installation failed. Every execution/transport path remains fenced.
		if r.Status.Phase != "stopping" {
			if e = verifyDirectCredentials(state.PID, r.Mapping.Base+directGuestUID); e != nil {
				return Created{}, e
			}
			if e = verifyNestedSeccomp(state.PID); e != nil {
				return Created{}, e
			}
		}
	default:
		return Created{}, errors.New("P5_UNKNOWN_NATIVE_STATE")
	}
	return state, nil
}
func (l *sessionLedger) captureCreated(ctx context.Context, r sessionRecord, state Created) (sessionRecord, error) {
	if e := l.checkBundle(r); e != nil {
		return r, e
	}
	p := l.processes[r.Status.Binding.Session]
	if p == nil {
		return r, errors.New("P5_CREATED_STATE_UNVERIFIED")
	}
	actual, e := p.state(ctx, l.bundle(r.Status.Binding.Session))
	if e != nil {
		return r, e
	}
	if actual.Status != "created" || actual.PID <= 0 || (state.PID > 0 && state.PID != actual.PID) {
		return r, errors.New("P5_CREATED_STATE_UNVERIFIED")
	}
	if e = verifyCreatedIdentity(r.request(), actual); e != nil {
		return r, e
	}
	if e = p.liveIdentity(); e != nil {
		return r, e
	}
	t, e := processStart(actual.PID)
	if e != nil {
		return r, e
	}
	ns, e := namespaces(actual.PID)
	if e != nil {
		return r, e
	}
	cg, e := kernelDirectory(sessionCgroup(r.Status.Binding.Session))
	if e != nil {
		return r, e
	}
	r.PID = actual.PID
	if r.PublicInternet && state.PID == actual.PID {
		r.NetworkProof = state.NetworkProof
	}
	r.StartTime = t
	r.Namespaces = ns
	r.Cgroup = cg
	// Persist process ownership before storage/limit checks. A failed storage
	// verification still leaves enough identity to stop the owned child.
	if e = l.save(r); e != nil {
		return r, e
	}
	mount, e := l.mount(r)
	if e != nil || mount == "" {
		return r, errors.New("P5_CREATED_OVERLAY_UNVERIFIED")
	}
	device, e := backingDevice(l.bundle(r.Status.Binding.Session))
	if e != nil {
		return r, e
	}
	r.MountID = mount
	r.Device = device
	if e = l.save(r); e != nil {
		return r, e
	}
	return r, nil
}
func (l *sessionLedger) checkPeers(r sessionRecord) error {
	for _, peer := range l.records {
		if peer.Status.Binding.Session == r.Status.Binding.Session || peer.terminal() || peer.Status.Exit != nil {
			continue
		}
		if len(peer.Namespaces) == 0 {
			return errors.New("P5_PEER_IDENTITY_UNVERIFIED")
		}
		if e := namespaceDisjoint(r.Namespaces, peer.Namespaces); e != nil {
			return e
		}
	}
	return nil
}
func (l *sessionLedger) deleteProcess(r sessionRecord) error {
	p, e := l.ownedProcess(r)
	if e != nil {
		return e
	}
	select {
	case <-p.done:
	default:
		return errors.New("P5_PROCESS_STILL_RUNNING")
	}
	if e = p.group.removeEmpty(); e != nil {
		return e
	}
	if p.control != nil {
		_ = p.control.Close()
		p.control = nil
	}
	delete(l.processes, r.Status.Binding.Session)
	return nil
}

// StartSession is manager-local. The future Core adapter must hold the
// canonical admission/maintenance and allocation fences while authorizing the
// exact request. No listener or app-callable control endpoint is introduced.
func (m *Manager) StartSession(ctx context.Context, r Request, reserved []Mapping, authorize func(Request) error) (SessionStatus, error) {
	if m == nil || m.lifecycle == nil || m.admit == nil || authorize == nil {
		return SessionStatus{}, errors.New("P5_TRUSTED_SESSION_MANAGER_REQUIRED")
	}
	if _, ok := ctx.Deadline(); !ok {
		return SessionStatus{}, errors.New("P5_SESSION_DEADLINE_REQUIRED")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.lifecycle
	if e := ctx.Err(); e != nil {
		return SessionStatus{}, e
	}
	if !bindingFor(r).valid() {
		return SessionStatus{}, errors.New("P5_INVALID_BINDING")
	}
	var profileKey []string
	if r.PersistentProfile {
		if r.Provider == nil || !profileOwnerFor(r.Provider).valid() {
			return SessionStatus{}, errors.New("P8_PROFILE_BINDING_INVALID")
		}
		profileKey = []string{profileOwnerFor(r.Provider).key()}
	}
	all, e := m.sessionReservations(r.Session, reserved, profileKey...)
	if e != nil {
		return SessionStatus{}, e
	}
	if r.PersistentProfile {
		profiles, err := profileInventory(l.root)
		if err != nil {
			return SessionStatus{}, err
		}
		if p, ok := profiles[profileKey[0]]; ok {
			r.Mapping = p.Mapping
		} else {
			r.Mapping, e = allocateProviderMapping(all)
			if e != nil {
				return SessionStatus{}, e
			}
		}
		if e = checkMapping(r.Mapping, all); e != nil {
			return SessionStatus{}, e
		}
	}
	var rec sessionRecord
	intentWritten := false
	intent := func(verified Request) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if e := m.admit(verified.Limits); e != nil {
			return e
		}
		if _, e := os.Lstat(l.bundle(verified.Session)); !os.IsNotExist(e) {
			return errors.New("P5_SESSION_BUNDLE_EXISTS")
		}
		if e := workerResourcesAbsent(verified); e != nil {
			return e
		}
		if e := l.pruneRawDiagnostics(time.Now()); e != nil {
			return e
		}
		rec = sessionRecord{Version: sessionRecordVersion, Status: SessionStatus{Binding: bindingFor(verified), Phase: "constructing", GraphicsProtocol: verified.GraphicsProtocol}, Mapping: verified.Mapping, Graphical: verified.Graphical, PersistentProfile: verified.PersistentProfile, PublicInternet: verified.PublicInternet, Provider: verified.Provider, Limits: verified.Limits, Epoch: l.epoch}
		if e := l.save(rec); e != nil {
			return e
		}
		intentWritten = true
		if verified.PersistentProfile {
			if e := prepareProfile(l.root, profileOwnerFor(verified.Provider), verified.Mapping); e != nil {
				return e
			}
		}
		return nil
	}
	ownBundle := func(dir string) error {
		if !intentWritten || dir != l.bundle(r.Session) {
			return errors.New("P5_BUNDLE_INTENT_MISMATCH")
		}
		id, e := ownedDirectory(dir)
		if e != nil {
			return e
		}
		if e = syncAPKDir(filepath.Dir(dir)); e != nil {
			return e
		}
		rec.Bundle = id
		return l.save(rec)
	}
	state, e := m.createVerifiedLocked(ctx, r, all, authorize, intent, ownBundle)
	if e != nil && !intentWritten {
		return SessionStatus{}, e
	}
	// If create failed after producing state, acquire only independently verified
	// ownership so cleanup can terminate that exact worker. Ambiguity is retained.
	if e != nil {
		if rec.Bundle.present() && workerResourcesAbsent(rec.request()) != nil {
			capture, cancel := context.WithTimeout(context.Background(), sessionCleanupBudget)
			rec, _ = l.captureCreated(capture, rec, state)
			cancel()
		}
		return l.failedStart(rec, e)
	}
	rec, e = l.captureCreated(ctx, rec, state)
	if e != nil {
		return l.failedStart(rec, e)
	}
	if e = l.checkPeers(rec); e != nil {
		return l.failedStart(rec, e)
	}
	if e = verifyLimits(cgroupRoot, rec.request(), rec.Device); e != nil {
		return l.failedStart(rec, e)
	}
	if rec.PublicInternet {
		if e = verifyGuestNetwork(ctx, rec.PID, rec.NetworkProof); e != nil {
			return l.failedStart(rec, e)
		}
	}
	rec.Status.Phase = "starting"
	if e = l.save(rec); e != nil {
		return l.failedStart(rec, e)
	}
	if actual, e := l.ownedState(ctx, rec); e != nil || actual.Status != "created" {
		return l.failedStart(rec, errors.Join(errors.New("P5_PRESTART_STATE_UNVERIFIED"), e))
	}
	if e = l.processes[r.Session].start(ctx); e != nil {
		return l.failedStart(rec, e)
	}
	if r.GraphicsProtocol == "nelvi-ngs-v1" {
		p := l.processes[r.Session]
		for _, op := range []byte{common.NWCRegister, common.NWCLaunch} {
			ok, err := p.nwcCommand(ctx, rec, op, 0, nil)
			if err != nil || !ok {
				return l.failedStart(rec, errors.Join(errors.New("NATIVE_DIRECT_NWC_CONTROL"), common.ErrNWCControl, err))
			}
		}
	}
	rec.Status.ProcessStarted = true // not graphics-ready, not a Core running state
	if e = l.save(rec); e != nil {
		return l.failedStart(rec, e)
	}
	return rec.copyStatus(), nil
}
func (l *sessionLedger) failedStart(r sessionRecord, cause error) (SessionStatus, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sessionCleanupBudget)
	defer cancel()
	// A bootstrap that never crossed the start barrier can be removed using
	// the exact in-memory child and cgroup handles, even before PID capture.
	if r.PID == 0 {
		id := r.Status.Binding.Session
		if p := l.processes[id]; p != nil && !p.started && r.Epoch == l.epoch && p.request.Session == id && p.request.App == r.Status.Binding.App && p.request.Revision == r.Status.Binding.Revision && p.request.Mapping == r.Mapping {
			if e := p.stop(ctx); e != nil {
				cause = errors.Join(cause, e)
			} else {
				delete(l.processes, id)
			}
		}
	}
	r.Status.Reason = "start-failed"
	if r.Status.Diagnostic == nil {
		r.Status.Diagnostic = diagnosticFor(r.Status.Binding.Session, r.Status.Phase, cause)
	}
	s, e := l.finish(ctx, r, 0)
	return s, errors.Join(cause, e)
}
func (l *sessionLedger) markRecovery(r sessionRecord, cause error) (SessionStatus, error) {
	if r.Status.Diagnostic == nil {
		r.Status.Diagnostic = diagnosticFor(r.Status.Binding.Session, r.Status.Phase, cause)
	}
	r.Status.Phase = "recovery-required"
	r.Status.GraphicsReady = false
	l.closeGraphics(r.Status.Binding.Session)
	l.closeGatewayRelay(r.Status.Binding.Session)
	r.Status.CleanupComplete = false
	if r.Status.Reason == "" {
		r.Status.Reason = "runtime-evidence-unverified"
	}
	e := l.save(r)
	return r.copyStatus(), errors.Join(fmt.Errorf("P5_SESSION_RECOVERY_REQUIRED: %w", cause), e)
}
func (l *sessionLedger) recordExit(r *sessionRecord, status syscall.WaitStatus) error {
	if !status.Exited() && !status.Signaled() {
		return errors.New("P5_PROCESS_EXIT_UNVERIFIED")
	}
	r.Status.Exit = &SessionExit{Code: status.ExitStatus(), Signal: int(status.Signal())}
	if r.Status.Diagnostic == nil && r.Status.Reason == "" && (!status.Exited() || status.ExitStatus() != 0 || (r.Graphical && r.Status.Phase == "starting")) {
		r.Status.Diagnostic = diagnosticFor(r.Status.Binding.Session, r.Status.Phase, nil)
		if r.readResourceEvidence() == nil && (status.Signal() == syscall.SIGKILL || status.ExitStatus() == 137) && observedOOMKill(r.Status.Resources["memory.events"]) {
			r.Status.Diagnostic = diagnosticFor(r.Status.Binding.Session, r.Status.Phase, errors.New("P3_RESOURCE_OOM_EVENT"))
		}
	}
	if status.Exited() {
		r.Status.Exit.Signal = 0
	}
	r.Status.Phase = "stopping"
	r.Status.GraphicsReady = false
	l.closeGraphics(r.Status.Binding.Session)
	l.closeGatewayRelay(r.Status.Binding.Session)
	if r.Status.Reason == "" {
		r.Status.Reason = "process-exited"
	}
	return l.save(*r)
}
func (l *sessionLedger) pollExit(r *sessionRecord) (bool, error) {
	if r.Status.Exit != nil {
		return true, nil
	}
	p, e := l.ownedProcess(*r)
	if e != nil {
		return false, e
	}
	select {
	case <-p.done:
		if p.exitErr != nil {
			return false, p.exitErr
		}
		return true, l.recordExit(r, p.exit)
	default:
		return false, nil
	}
}
func (l *sessionLedger) waitExit(ctx context.Context, r *sessionRecord) error {
	if r.Status.Exit != nil {
		return nil
	}
	p, e := l.ownedProcess(*r)
	if e != nil {
		return e
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-p.done:
		if p.exitErr != nil {
			return p.exitErr
		}
		return l.recordExit(r, p.exit)
	}
}
func (r *sessionRecord) readResourceEvidence() error {
	if e := r.checkCgroup(); e != nil {
		return e
	}
	counters := map[string]string{}
	for _, name := range sessionResourceCounters {
		f, e := os.Open(filepath.Join(sessionCgroup(r.Status.Binding.Session), name))
		if e != nil {
			if name == "memory.peak" && errors.Is(e, os.ErrNotExist) {
				continue
			}
			return e
		}
		b, e := io.ReadAll(io.LimitReader(f, 8193))
		ce := f.Close()
		if e != nil || ce != nil || len(b) > 8192 {
			return errors.New("P5_RESOURCE_EVIDENCE_UNAVAILABLE")
		}
		counters[name] = string(b)
	}
	r.Status.Resources = counters
	return nil
}
func (l *sessionLedger) resourceEvidence(r *sessionRecord) error {
	if err := r.readResourceEvidence(); err != nil {
		return err
	}
	return l.save(*r)
}
func waitEmpty(ctx context.Context, cg string) error {
	for {
		e := emptyAPKWorkerCgroup(cg)
		if e == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.Join(e, ctx.Err())
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// Reconcile a normal exit racing with a direct process inspection or kill. The only
// accepted proof is the actual wait status of this previously attested child.
func (l *sessionLedger) stateOrExited(ctx context.Context, r *sessionRecord) (Created, error) {
	state, err := l.ownedState(ctx, *r)
	if err == nil {
		return state, nil
	}
	if r.Status.Exit == nil {
		// The mapped child may disappear just before the exact supervisor
		// has reported wait status. Give that owned handle a bounded chance.
		if p, e := l.ownedProcess(*r); e == nil {
			select {
			case <-p.done:
			case <-ctx.Done():
			case <-time.After(250 * time.Millisecond):
			}
		}
		if exited, waitErr := l.pollExit(r); exited && waitErr == nil {
			return l.ownedState(ctx, *r)
		}
	}
	return Created{}, err
}

// Cleanup never guesses an identity from a PID alone and never force-deletes
// direct process state. It preserves evidence and refuses to touch unknown resources.
func (l *sessionLedger) finish(ctx context.Context, r sessionRecord, grace time.Duration) (SessionStatus, error) {
	if r.terminal() {
		return r.copyStatus(), nil
	}
	fail := func(e error) (SessionStatus, error) { return l.markRecovery(r, e) }
	r.Status.Phase = "stopping"
	r.Status.GraphicsReady = false
	l.closeGraphics(r.Status.Binding.Session)
	l.closeGatewayRelay(r.Status.Binding.Session)
	if e := l.save(r); e != nil {
		return r.copyStatus(), e
	}
	if e := ctx.Err(); e != nil {
		return fail(e)
	}
	req := r.request()
	id := req.Session
	if workerResourcesAbsent(req) != nil {
		if r.PID <= 0 || r.Epoch != l.epoch || !r.Cgroup.present() {
			return fail(errors.New("P5_RUNTIME_OWNERSHIP_UNVERIFIED"))
		}
		// Reap a naturally exited init before process status validation, as a zombie
		// no longer exposes live namespace links. A recorded exit is never reaped twice.
		if r.Status.Exit == nil {
			if _, e := l.pollExit(&r); e != nil {
				return fail(e)
			}
		}
		state, e := l.stateOrExited(ctx, &r)
		if e != nil {
			return fail(e)
		}
		if state.Status != "stopped" {
			// A failed early snapshot must not prevent stopping an owned
			// process. The final snapshot is mandatory before resource deletion.
			_ = l.resourceEvidence(&r)
			if grace > 0 && state.Status == "running" {
				if e = l.processes[id].terminate(); e != nil {
					if exited, we := l.pollExit(&r); !exited || we != nil {
						return fail(errors.Join(e, we))
					}
				}
				wait, cancel := context.WithTimeout(ctx, grace)
				e = l.waitExit(wait, &r)
				cancel()
				if e != nil && !errors.Is(e, context.DeadlineExceeded) {
					return fail(e)
				}
			}
			if r.Status.Exit == nil {
				if _, e = l.pollExit(&r); e != nil {
					return fail(e)
				}
				if r.Status.Exit == nil {
					state, e = l.stateOrExited(ctx, &r)
					if e != nil {
						return fail(e)
					}
					if state.Status != "stopped" {
						if e = l.processes[id].killGroup(); e != nil {
							if exited, we := l.pollExit(&r); !exited || we != nil {
								return fail(errors.Join(e, we))
							}
						}
					}
					if e = l.waitExit(ctx, &r); e != nil {
						return fail(e)
					}
				}
			}
		} else if r.Status.Exit == nil {
			if e = l.waitExit(ctx, &r); e != nil {
				return fail(e)
			}
		}
		state, e = l.ownedState(ctx, r)
		if e != nil || state.Status != "stopped" {
			return fail(errors.Join(errors.New("P5_STOP_UNVERIFIED"), e))
		}
		// The init can exit before its descendants. Kill only the already attested
		// cgroup, never a global process inventory or another session's group.
		cg := sessionCgroup(id)
		if e = emptyAPKWorkerCgroup(cg); e != nil {
			if e = r.checkCgroup(); e != nil {
				return fail(e)
			}
			if e = os.WriteFile(filepath.Join(cg, "cgroup.kill"), []byte("1"), 0); e != nil {
				return fail(e)
			}
			if e = waitEmpty(ctx, cg); e != nil {
				return fail(e)
			}
		}
		if e = l.resourceEvidence(&r); e != nil {
			return fail(e)
		}
		if e = l.deleteProcess(r); e != nil {
			return fail(e)
		}
		if e = workerResourcesAbsent(req); e != nil {
			return fail(e)
		}
	} else if r.PID > 0 && r.Status.Exit == nil {
		// Missing cgroup paths do not by themselves prove that a known
		// child has exited. Never remove its overlay on that assumption.
		if exited, e := l.pollExit(&r); e != nil || !exited {
			return fail(errors.Join(errors.New("P5_PROCESS_ABSENCE_UNVERIFIED"), e))
		}
	}
	if e := l.stopGatewayRelay(ctx, id); e != nil {
		return fail(e)
	}
	if e := l.flushProfile(ctx, r); e != nil {
		return fail(e)
	}
	if e := l.removeBundle(r, true); e != nil {
		return fail(e)
	}
	r.Status.CleanupComplete = true
	r.Status.Phase = "terminated"
	if r.Status.Reason == "start-failed" || r.Status.Reason == "runtime-evidence-unverified" || r.Status.Exit == nil || (r.Status.Reason == "process-exited" && (r.Status.Exit.Code != 0 || r.Status.Exit.Signal != 0 || (r.Status.Diagnostic != nil && r.Status.Diagnostic.Code == "NATIVE_START_PROCESS_EXITED"))) {
		r.Status.Phase = "failed"
	}
	if e := l.save(r); e != nil {
		r.Status.CleanupComplete = false
		r.Status.Phase = "recovery-required"
		r.Status.GraphicsReady = false
		l.closeGraphics(r.Status.Binding.Session)
		l.closeGatewayRelay(r.Status.Binding.Session)
		return r.copyStatus(), e
	}
	return r.copyStatus(), nil
}

func (l *sessionLedger) authorized(b SessionBinding, authorize func(SessionBinding) error) (sessionRecord, error) {
	if !b.valid() || authorize == nil {
		return sessionRecord{}, errors.New("P5_SESSION_AUTHORIZATION_REQUIRED")
	}
	// Authorize before looking up state to avoid disclosing another session.
	if e := authorize(b); e != nil {
		return sessionRecord{}, errors.New("P5_SESSION_NOT_AUTHORIZED")
	}
	r, ok := l.records[b.Session]
	if !ok || r.Status.Binding != b {
		return sessionRecord{}, errors.New("P5_SESSION_BINDING_MISMATCH")
	}
	return r, nil
}
func (m *Manager) SessionStatus(b SessionBinding, authorize func(SessionBinding) error) (SessionStatus, error) {
	if m == nil || m.lifecycle == nil {
		return SessionStatus{}, errors.New("P5_TRUSTED_SESSION_MANAGER_REQUIRED")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, e := m.lifecycle.authorized(b, authorize)
	if e != nil {
		return SessionStatus{}, e
	}
	return r.copyStatus(), nil
}
func (m *Manager) StopSession(ctx context.Context, b SessionBinding, authorize func(SessionBinding) error, grace time.Duration) (SessionStatus, error) {
	if m == nil || m.lifecycle == nil {
		return SessionStatus{}, errors.New("P5_TRUSTED_SESSION_MANAGER_REQUIRED")
	}
	deadline, ok := ctx.Deadline()
	if !ok || grace < 0 || !time.Now().Add(grace).Before(deadline) {
		return SessionStatus{}, errors.New("P5_SESSION_STOP_BUDGET_REQUIRED")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, e := m.lifecycle.authorized(b, authorize)
	if e != nil {
		return SessionStatus{}, e
	}
	if r.terminal() {
		return r.copyStatus(), nil
	}
	if e = ctx.Err(); e != nil {
		return r.copyStatus(), e
	}
	if r.Status.Reason == "" {
		r.Status.Reason = "requested-stop"
	}
	status, err := m.lifecycle.finish(ctx, r, grace)
	if err != nil && ctx.Err() != nil && !m.lifecycle.blocked {
		// A caller timeout after committed stop intent is not permission to
		// leave an otherwise owned process running indefinitely.
		cleanup, cancel := context.WithTimeout(context.Background(), sessionCleanupBudget)
		defer cancel()
		current := m.lifecycle.records[b.Session]
		status, err = m.lifecycle.finish(cleanup, current, 0)
	}
	return status, err
}

// PollSessions is called by PID 1; each owned child is reaped exactly once.
// A failed session never terminates or removes a peer. No graphics readiness
// is inferred, and no new session is admitted while recovery is ambiguous.
func (m *Manager) PollSessions(ctx context.Context) error {
	if m == nil || m.lifecycle == nil {
		return errors.New("P5_TRUSTED_SESSION_MANAGER_REQUIRED")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.lifecycle
	var result error
	if l.blocked {
		result = errors.New("P5_SESSION_JOURNAL_BLOCKED")
	}
	for _, r := range l.records {
		if r.terminal() {
			continue
		}
		if r.Status.Phase == "recovery-required" {
			result = errors.Join(result, errors.New("P5_SESSION_RECOVERY_REQUIRED"))
			continue
		}
		if r.Status.Phase != "starting" && r.Status.Phase != "graphics-ready" && r.Status.Phase != "suspended" && r.Status.Phase != "stopping" {
			_, e := l.markRecovery(r, errors.New("P5_INTERRUPTED_LOCAL_CONSTRUCTION"))
			result = errors.Join(result, e)
			continue
		}
		if e := ctx.Err(); e != nil {
			return errors.Join(result, e)
		}
		if r.Status.Phase == "stopping" {
			_, e := l.finish(ctx, r, 0)
			result = errors.Join(result, e)
			continue
		}
		exited, e := l.pollExit(&r)
		if e != nil {
			_, e = l.markRecovery(r, e)
			result = errors.Join(result, e)
			continue
		}
		if exited {
			_, e = l.finish(ctx, r, 0)
			result = errors.Join(result, e)
			continue
		}
		state, e := l.stateOrExited(ctx, &r)
		if e != nil {
			_, e = l.markRecovery(r, e)
			result = errors.Join(result, e)
			continue
		}
		if r.Status.Exit != nil {
			_, e = l.finish(ctx, r, 0)
			result = errors.Join(result, e)
			continue
		}
		if e = l.reconcileGatewayRelay(ctx, r); e != nil {
			_, re := l.markRecovery(r, e)
			result = errors.Join(result, e, re)
			continue
		}
		if e = l.verifyFreezeEvidence(ctx, r, state, r.Status.Phase == "suspended"); e != nil {
			_, e = l.markRecovery(r, e)
			result = errors.Join(result, e)
			continue
		}
		if e = verifyLimits(cgroupRoot, r.request(), r.Device); e != nil {
			r.Status.Reason = "runtime-evidence-unverified"
			_, ce := l.finish(ctx, r, 0)
			result = errors.Join(result, e, ce)
		} else {
			if err := r.tuneResources(); err != nil {
				fmt.Fprintln(os.Stderr, "P3_RESOURCE_SOFT_POLICY:", r.Status.Binding.Session, err)
			}
			if r.readResourceEvidence() == nil {
				l.records[r.Status.Binding.Session] = r
			}
		}
	}
	return result
}
func (m *Manager) ShutdownSessions(ctx context.Context, grace time.Duration) error {
	if m == nil || m.lifecycle == nil {
		return errors.New("P5_TRUSTED_SESSION_MANAGER_REQUIRED")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closing = true
	var result error
	for _, r := range m.lifecycle.records {
		if r.terminal() {
			continue
		}
		if e := ctx.Err(); e != nil {
			return errors.Join(result, e)
		}
		if r.Status.Reason == "" {
			r.Status.Reason = "manager-shutdown"
		}
		_, e := m.lifecycle.finish(ctx, r, grace)
		result = errors.Join(result, e)
	}
	return result
}

// Verify the physical pause state independently of the journal and of the
// direct process command result. The cgroup identity is checked before each read.
func (l *sessionLedger) verifyPauseState(ctx context.Context, r sessionRecord, paused bool) error {
	state, err := l.ownedState(ctx, r)
	if err != nil {
		return err
	}
	return l.verifyFreezeEvidence(ctx, r, state, paused)
}

func (l *sessionLedger) verifyFreezeEvidence(ctx context.Context, r sessionRecord, state Created, paused bool) error {
	var err error
	want := "running"
	frozen := "0"
	if paused {
		want, frozen = "paused", "1"
	}
	if state.Status != want {
		return errors.New("P5_SESSION_PAUSE_STATE_UNVERIFIED")
	}
	if err = r.checkCgroup(); err != nil {
		return err
	}
	raw, err := os.ReadFile(filepath.Join(sessionCgroup(r.Status.Binding.Session), "cgroup.events"))
	if err != nil {
		return err
	}
	if !pauseEventsMatch(string(raw), frozen) {
		return errors.New("P5_CGROUP_FREEZE_UNVERIFIED")
	}
	return ctx.Err()
}

func pauseEventsMatch(raw, frozen string) bool {
	seen := false
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || f[0] != "frozen" {
			continue
		}
		if seen || len(f) != 2 || f[1] != frozen {
			return false
		}
		seen = true
	}
	return seen
}

// Pause and resume use the same local ledger, identity checks and Core
// authority as start/stop. Committed intent precedes each kernel mutation.
// A resumed session is not ready until a fresh private RFB frame is observed.
func (m *Manager) SetSessionPaused(ctx context.Context, b SessionBinding, authorize func(SessionBinding) error, paused bool) (SessionStatus, error) {
	if m == nil || m.lifecycle == nil {
		return SessionStatus{}, errors.New("P5_TRUSTED_SESSION_MANAGER_REQUIRED")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.lifecycle
	r, err := l.authorized(b, authorize)
	if err != nil {
		return SessionStatus{}, err
	}
	if m.closing || l.blocked || !r.Graphical || !r.Status.ProcessStarted || r.Status.Exit != nil || r.Status.CleanupComplete || ctx.Err() != nil {
		return r.copyStatus(), errors.New("P5_SESSION_PAUSE_UNAVAILABLE")
	}
	if r.Status.Phase != "graphics-ready" && r.Status.Phase != "suspended" {
		return r.copyStatus(), errors.New("P5_SESSION_PAUSE_UNAVAILABLE")
	}
	wasPaused := r.Status.Phase == "suspended"
	if err = l.verifyPauseState(ctx, r, wasPaused); err != nil {
		return l.markRecovery(r, err)
	}
	if wasPaused == paused {
		return r.copyStatus(), nil
	}
	if paused {
		if err = l.stopGatewayRelay(ctx, b.Session); err != nil {
			return l.markRecovery(r, err)
		}
	}
	intent := "suspending"
	if !paused {
		intent = "resuming"
	}
	r.Status.Phase, r.Status.GraphicsReady = intent, false
	l.closeGraphics(b.Session)
	if err = l.save(r); err != nil {
		return r.copyStatus(), err
	}
	if err = l.processes[b.Session].setFrozen(ctx, paused); err != nil {
		return l.markRecovery(r, err)
	}
	if err = l.verifyPauseState(ctx, r, paused); err != nil {
		return l.markRecovery(r, err)
	}
	if err = verifyLimits(cgroupRoot, r.request(), r.Device); err != nil {
		return l.markRecovery(r, err)
	}
	if paused {
		r.Status.Phase = "suspended"
	} else {
		// Use a transient local copy to dial the owned graphics socket. The
		// durable record remains resuming until the new frame is verified.
		probe := r
		probe.Status.Phase = "starting"
		if err = l.verifyGraphicsFrame(ctx, probe); err != nil {
			return l.markRecovery(r, err)
		}
		r.Status.Phase, r.Status.GraphicsReady = "graphics-ready", true
	}
	if err = l.save(r); err != nil {
		return r.copyStatus(), err
	}
	return r.copyStatus(), nil
}
