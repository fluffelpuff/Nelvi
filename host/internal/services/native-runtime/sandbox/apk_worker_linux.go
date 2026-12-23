package sandbox

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// Release-owned minimal Alpine filesystem, separate from the manager root.
// This DEV worker is deliberately not exposed by a transport or app API.
const apkWorkerRoot = "/opt/nelvi-apk-worker"

// The common Request describes the worker's identity and resource allocation.
// Its base command and policy are manager-owned, including for probe and
// resolution callers that deliberately provide neither. Keep this exact
// request through cgroup creation, the launch barrier and final readback.
// The actual argv and APK-specific policy are derived by apkWorkerConfig.
func canonicalAPKWorkerRequest(r Request) (Request, error) {
	if !r.Limits.workerValid() || r.Graphical || r.PersistentProfile || r.PublicInternet {
		return Request{}, errors.New("P4_WORKER_OCI_CONFIG_INVALID")
	}
	r.Args = []string{"/sbin/apk"}
	r.Seccomp = sessionSeccomp(false)
	if err := r.validate(); err != nil {
		return Request{}, err
	}
	return r, nil
}

// Reuse the canonical OCI namespace/device/cgroup configuration. Only the
// release-owned apk worker has this distinct, local installation policy.
func apkWorkerConfig(r Request, p apkInstallPreparation, w apkWorkspace, args []string, device string) ([]byte, error) {
	r = apkPhaseResources(r, p, args)
	// An install worker is not a guest and must never inherit guest mounts,
	// networking or graphical/profile capabilities from the common config.
	r, err := canonicalAPKWorkerRequest(r)
	if err != nil {
		return nil, err
	}
	if filepath.Dir(p.directory) != filepath.Join(managedRoot, "cache", "apk-staging") || filepath.Base(p.directory) != r.Session || p.revision != r.Revision || w.stage != p.directory || w.target != filepath.Join(p.directory, "rootfs") || w.mapping != r.Mapping || (w.mountID == "" && w.loop == nil) {
		return nil, errors.New("P4_WORKER_STAGE_MISMATCH")
	}
	approved := false
	for _, a := range [][]string{p.verifyArgs, p.initArgs, p.solveArgs, p.installArgs, p.resolveArgs} {
		if len(a) > 0 && equalAPKArgs(a, args) {
			approved = true
		}
	}
	if !approved {
		return nil, errors.New("P4_WORKER_COMMAND_NOT_PREPARED")
	}
	raw, err := config(r, device)
	if err != nil {
		return nil, err
	}
	var spec fields
	if err = json.Unmarshal(raw, &spec); err != nil {
		return nil, err
	}
	spec["root"] = fields{"path": apkWorkerRoot, "readonly": true}
	process := spec["process"].(map[string]any)
	process["user"] = fields{"uid": 0, "gid": 0}
	process["args"] = append([]string{"/sbin/apk"}, args...)
	if len(p.resolveArgs) > 0 && equalAPKArgs(p.resolveArgs, args) {
		// Fixed shell command only; APK arguments remain separate argv elements.
		// Output goes to the bounded, private workspace, never manager storage.
		process["args"] = append([]string{"/bin/sh", "-c", `exec /sbin/apk "$@" > /install/rootfs/selected`, "nelvi-apk-resolve"}, args...)
	}
	process["env"] = []string{"PATH=/sbin:/bin:/usr/sbin:/usr/bin", "HOME=/tmp", "LC_ALL=C"}
	mask := apkWorkerCapabilityMask(process["args"].([]string))
	if mask == directAPKInstallCaps && len(args) == len(apkOfflinePrefix("aarch64"))+1 && !p.diskProbe {
		return nil, errors.New("P4_WORKER_OCI_CONFIG_INVALID")
	}
	if (mask == directAPKInstallCaps) != (apkWorkerPhase(p, args) == "install") {
		return nil, errors.New("P4_WORKER_OCI_CONFIG_INVALID")
	}
	caps := apkWorkerCapabilityNames(mask)
	process["capabilities"] = fields{"bounding": caps, "effective": caps, "permitted": caps, "ambient": []string{}, "inheritable": []string{}}
	mounts := []any{}
	// Consume the shared base mounts explicitly. Never silently inherit a new
	// Native Guest mount (or a duplicate/missing base mount) into APK workers.
	baseMounts := map[string]string{"/dev": "tmpfs", "/proc": "proc", "/sys": "sysfs", "/tmp": "tmpfs"}
	for _, item := range spec["mounts"].([]any) {
		m := item.(map[string]any)
		dest, ok := m["destination"].(string)
		if !ok || baseMounts[dest] == "" || m["type"] != baseMounts[dest] {
			return nil, errors.New("P4_WORKER_OCI_CONFIG_INVALID")
		}
		delete(baseMounts, dest)
		if dest != "/sys" {
			mounts = append(mounts, item)
		}
	}
	if len(baseMounts) != 0 {
		return nil, errors.New("P4_WORKER_OCI_CONFIG_INVALID")
	}
	input := filepath.Join(p.directory, "input")
	mounts = append(mounts, mount("/install/input", "bind", input, "bind", "ro", "nosuid", "nodev", "noexec"), mount("/install/rootfs", "bind", w.target, "bind", "rw", "nosuid", "nodev"), mount("/install/rootfs/etc/apk/keys", "bind", filepath.Join(input, "keys"), "bind", "ro", "nosuid", "nodev", "noexec"))
	spec["mounts"] = mounts
	linux := spec["linux"].(map[string]any)
	linux["seccomp"] = apkWorkerSeccomp()
	return json.MarshalIndent(spec, "", "  ")
}

// Persist and independently read back the exact manager-generated OCI spec.
// The stage and bundle are manager-owned; never reuse an existing config file.
func writeAPKWorkerOCI(bundle string, raw []byte) error {
	if len(raw) == 0 || !json.Valid(raw) {
		return errors.New("P4_WORKER_OCI_CONFIG_INVALID")
	}
	path := filepath.Join(bundle, "config.json")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	n, err := f.Write(raw)
	if n != len(raw) && err == nil {
		err = io.ErrShortWrite
	}
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(raw, got) {
		return errors.New("P4_WORKER_OCI_CONFIG_INVALID")
	}
	return nil
}

func equalAPKArgs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// The exclusive stage remains manager-owned and inaccessible by its parent.
// Only the explicitly mounted input tree becomes readable to mapped root.
func exposeAPKInputs(input string) error {
	return filepath.WalkDir(input, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		st, err := d.Info()
		if err != nil {
			return err
		}
		s, ok := st.Sys().(*syscall.Stat_t)
		if !ok || s.Uid != 0 || st.Mode().Perm()&0022 != 0 {
			return errors.New("P4_UNSAFE_WORKER_INPUT")
		}
		if d.IsDir() {
			return os.Chmod(path, 0555)
		}
		if !st.Mode().IsRegular() || s.Nlink != 1 {
			return errors.New("P4_UNSAFE_WORKER_INPUT")
		}
		return os.Chmod(path, 0444)
	})
}

// Run each worker behind a closed start barrier. The manager owns the
// PID-namespace supervisor and collects its actual exit status without using
// a successful start as proof of successful APK execution.
func runAPKWorker(ctx context.Context, r Request, p apkInstallPreparation, w apkWorkspace, args []string, device string) (result error) {
	r = apkPhaseResources(r, p, args)
	r, err := canonicalAPKWorkerRequest(r)
	if err != nil {
		return err
	}
	if err := w.verify(); err != nil {
		return err
	}
	if err := checkAPKWorkerTargets(w.target, w.mapping); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if os.Getpid() != 1 {
		return errors.New("P4_WORKER_MANAGER_NOT_PID1")
	}
	if err := managerCapabilities(); err != nil {
		return err
	}
	for _, dir := range []string{apkWorkerRoot} {
		if err := privateDir(dir); err != nil {
			return err
		}
	}
	if err := verifyAPKWorkerRoot(); err != nil {
		return err
	}
	if err := checkDelegation(filepath.Join(cgroupRoot, appsGroup)); err != nil {
		return err
	}
	cg := filepath.Join(cgroupRoot, appsGroup, r.Session)
	if err := workerResourcesAbsent(r); err != nil {
		return err
	}
	raw, err := apkWorkerConfig(r, p, w, args, device)
	if err != nil {
		return err
	}
	phase := apkWorkerPhase(p, args)
	if phase == "" {
		return errors.New("P4_WORKER_OCI_CONFIG_INVALID")
	}
	diagnostic, cleanupDiagnostic, err := openAPKWorkerDiagnostics(managedRoot, r.Session, phase)
	if err != nil {
		return errors.New("P4_WORKER_DIAGNOSTIC_UNAVAILABLE")
	}
	var cleanupErr error
	var cleanupStarted, primaryFailed bool
	// Unique attempt identity comes from the protected diagnostic pair; no
	// paths or process output are published in the manager log.
	attempt := strings.TrimSuffix(filepath.Base(diagnostic.sink.Name()), "-create.log")
	attempt = attempt[strings.LastIndexByte(attempt, '-')+1:]
	evidence := fmt.Sprintf("session=%s phase=%s attempt=%s spec=%x", r.Session, phase, attempt, sha256.Sum256(raw))
	defer func() {
		finishAPKWorkerDiagnostics(diagnostic, cleanupDiagnostic, primaryFailed || (!cleanupStarted && result != nil), cleanupErr, &result)
		if result == nil {
			log.Printf("P4_WORKER_DIRECT_PASS %s", evidence)
		} else {
			log.Printf("P4_WORKER_DIRECT_FAILED %s", evidence)
		}
	}()
	bundle, err := os.MkdirTemp(p.directory, "worker-")
	if err != nil {
		return err
	}
	if err = writeAPKWorkerOCI(bundle, raw); err != nil {
		return err
	}
	if err = diagnostic.recordOCIContext(raw, evidence, apkWorkerFilesystemEvidence(p, w, bundle)); err != nil {
		return errors.New("P4_WORKER_DIAGNOSTIC_UNAVAILABLE")
	}
	log.Printf("P4_WORKER_DIRECT_BEGIN %s", evidence)
	// The stage and diagnostics have already been bound to this exact operation.
	// The direct process constructor attests UID mapping, limits and policy
	// before APK may execute a single instruction.
	proc, err := prepareDirectAPKProcess(ctx, r, p, w, args, device, diagnostic.write)
	if err != nil {
		return err
	}
	baseline, _ := readAPKResourceFile(proc.group.dir, "memory.events")
	parentBaseline, _ := readAPKResourceFile(cgroupRoot, "memory.events")
	defer func() {
		cleanupStarted, primaryFailed = true, result != nil
		cleanup, cancel := context.WithTimeout(context.Background(), sessionCleanupBudget)
		defer cancel()
		// Reap a timed-out/cancelled worker before sampling its actual wait
		// status. The cgroup still exists; manager-initiated kill is distinct.
		managerStopped := false
		select {
		case <-proc.done:
		default:
			managerStopped = true
			cleanupErr = proc.killAndWait(cleanup)
		}
		// Snapshot the actual counters and exit before stop removes the
		// cgroup. A timeout is not an OOM, and SIGKILL alone is not proof.
		if evidenceErr := recordAPKWorkerResources(cleanupDiagnostic, proc, baseline, parentBaseline, errors.Is(result, context.DeadlineExceeded), managerStopped); evidenceErr != nil {
			result = errors.Join(evidenceErr, result)
			primaryFailed = true
		}
		cleanupErr = errors.Join(cleanupErr, proc.stop(cleanup))
		if cleanupErr != nil {
			_, _ = fmt.Fprintln(cleanupDiagnostic.write, "NATIVE_DIRECT_WORKER_CLEANUP", cleanupErr)
		}
	}()
	log.Printf("P4_WORKER_DIRECT_CREATED %s", evidence)
	if err = proc.start(ctx); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-proc.done:
	}
	if proc.exitErr != nil {
		return proc.exitErr
	}
	status := proc.exit
	if !status.Exited() || status.ExitStatus() != 0 {
		if status.Signaled() {
			if status.Signal() == syscall.SIGSYS {
				return errors.New("P4_WORKER_EXIT_SIGSYS")
			}
			return errors.New("P4_WORKER_EXIT_SIGNALLED")
		}
		return errors.New("P4_WORKER_EXIT_NONZERO")
	}
	if err = verifyLimits(cgroupRoot, r, device); err != nil {
		return err
	}
	if err = emptyAPKWorkerCgroup(cg); err != nil {
		return err
	}
	return w.verify()
}
func workerResourcesAbsent(r Request) error {
	if !sessionID.MatchString(r.Session) {
		return errors.New("P4_WORKER_SESSION_INVALID")
	}
	if _, err := os.Lstat(sessionCgroup(r.Session)); !os.IsNotExist(err) {
		return errors.New("P4_WORKER_RESOURCE_EXISTS")
	}
	return nil
}
func checkAPKWorkerChild(pid int) error {
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "status"))
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "PPid:") && strings.TrimSpace(strings.TrimPrefix(line, "PPid:")) == strconv.Itoa(os.Getpid()) {
			return nil
		}
	}
	return errors.New("P4_WORKER_NOT_MANAGER_CHILD")
}
func emptyAPKWorkerCgroup(cg string) error {
	events, err := os.ReadFile(filepath.Join(cg, "cgroup.events"))
	if err != nil {
		return err
	}
	procs, err := os.ReadFile(filepath.Join(cg, "cgroup.procs"))
	if err != nil {
		return err
	}
	return checkAPKWorkerEmpty(string(events), string(procs))
}
func checkAPKWorkerEmpty(events, procs string) error {
	count := 0
	for _, line := range strings.Split(events, "\n") {
		f := strings.Fields(line)
		if len(f) > 0 && f[0] == "populated" {
			if len(f) != 2 || f[1] != "0" {
				return errors.New("P4_WORKER_STILL_POPULATED")
			}
			count++
		}
	}
	if count != 1 || strings.TrimSpace(procs) != "" {
		return errors.New("P4_WORKER_STOP_UNVERIFIED")
	}
	return nil
}

// A trusted future caller supplies the plan and independent trust, canonical
// allocation, budgets and deadline. Publish only validated local revision
// evidence. Failures retain owned job state for recovery.
func (m *Manager) runAPKInstall(ctx context.Context, r Request, reserved []Mapping, plan APKRevisionPlan, trust apkTrust, maxInput, maxDB int64, budget apkWorkspaceBudget, source apkBlobSource) (published apkPublication, result error) {
	if m == nil {
		return apkPublication{}, errors.New("P4_TRUSTED_MANAGER_REQUIRED")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.runAPKInstallLocked(ctx, r, reserved, plan, trust, maxInput, maxDB, budget, source)
}

// A retry after immutable publication must not create another install worker.
// Recheck the exact plan, current trust, installed package set and root integrity.
// Caller independently proves no owned worker/mount remains and holds m.mu.
func replayAPKPublication(ctx context.Context, root, dest string, r Request, plan APKRevisionPlan, trust apkTrust, maxInput, maxDB int64, budget apkWorkspaceBudget) (apkPublication, error) {
	id, err := plan.RevisionID()
	if err != nil || id != r.Revision || plan.App != r.App {
		return apkPublication{}, errors.New("P4_WORKER_REVISION_MISMATCH")
	}
	pub, err := readAPKPublishedTree(ctx, dest, r.Revision)
	if err != nil {
		return apkPublication{}, err
	}
	if pub.Budget != budget {
		return apkPublication{}, errors.New("P4_PUBLICATION_BUDGET_MISMATCH")
	}
	expected := make(map[string]apkIndexEntry)
	if err = collectAPKSnapshot(ctx, root, plan, trust, maxInput, func(entry apkIndexEntry) { expected[entry.name] = entry }); err != nil {
		return apkPublication{}, err
	}
	if len(expected) != len(plan.Packages) {
		return apkPublication{}, errors.New("P4_INCOMPLETE_VERIFIED_PACKAGE_SET")
	}
	p := apkInstallPreparation{directory: dest, revision: r.Revision, expected: expected}
	if err = p.validateInstalledRoot(ctx, maxDB); err != nil {
		return apkPublication{}, err
	}
	if err = ctx.Err(); err != nil {
		return apkPublication{}, err
	}
	// Also complete a prior rename whose directory fsync acknowledgement was lost.
	if err = syncAPKDir(filepath.Dir(dest)); err != nil {
		return apkPublication{}, err
	}
	return pub, ctx.Err()
}

func (m *Manager) runAPKInstallLocked(ctx context.Context, r Request, reserved []Mapping, plan APKRevisionPlan, trust apkTrust, maxInput, maxDB int64, budget apkWorkspaceBudget, source apkBlobSource) (published apkPublication, result error) {
	phase := "P4_INSTALL_INPUT_VERIFY"
	defer func() {
		if result != nil {
			result = fmt.Errorf("%s: %w", phase, result)
		}
	}()
	var p apkInstallPreparation
	if m == nil || m.create == nil || len(r.Seccomp) != 0 || len(r.Args) != 0 {
		return published, errors.New("P4_TRUSTED_MANAGER_REQUIRED")
	}
	if _, ok := ctx.Deadline(); !ok || maxDB <= 0 {
		return published, errors.New("P4_WORKER_BUDGET_REQUIRED")
	}
	var reservationErr error
	reserved, reservationErr = m.sessionReservations(r.Session, reserved)
	if reservationErr != nil {
		return published, reservationErr
	}
	r, err := canonicalAPKWorkerRequest(r)
	if err != nil {
		return published, err
	}
	if err := checkMapping(r.Mapping, reserved); err != nil {
		return published, err
	}
	id, err := plan.RevisionID()
	if err != nil || id != r.Revision || plan.App != r.App {
		return published, errors.New("P4_WORKER_REVISION_MISMATCH")
	}
	if err = RequireAPKRuntimeClosure(plan); err != nil {
		return published, err
	}
	if err = workerResourcesAbsent(r); err != nil {
		return published, err
	}
	if err = acquireAPKInputs(ctx, managedRoot, plan, trust, maxInput, source); err != nil {
		return published, err
	}
	dest, err := apkRevisionDir(managedRoot, r, true)
	if err != nil {
		return published, err
	}
	if err = noAPKRevisionMounts(managedRoot, dest); err != nil {
		return published, err
	}
	if _, err = os.Lstat(dest); err == nil {
		stage := filepath.Join(managedRoot, "cache", "apk-staging", r.Session)
		if err = noAPKRevisionMounts(managedRoot, stage); err != nil {
			return published, err
		}
		pub, err := replayAPKPublication(ctx, managedRoot, dest, r, plan, trust, maxInput, maxDB, budget)
		if err != nil {
			return published, err
		}
		if err = validateAPKLaunchRoot(filepath.Join(dest, "rootfs"), plan); err != nil {
			return published, err
		}
		return pub, nil
	} else if !os.IsNotExist(err) {
		return published, err
	}
	p, err = prepareAPKInstall(ctx, managedRoot, r.Session, plan, trust, maxInput)
	if err != nil {
		return apkPublication{}, err
	}
	phase = "P4_INSTALL_WORKSPACE"
	stageID, err := ownedDirectory(p.directory)
	if err != nil {
		return published, err
	}
	// The stage was created exclusively for this call. Preserve it only if
	// the worker, mount or durable quota ownership cannot be proved absent.
	defer func() {
		if workerResourcesAbsent(r) != nil || noAPKRevisionMounts(managedRoot, p.directory) != nil {
			m.installBlocked = true
			result = errors.Join(result, errors.New("P4_WORKSPACE_RECOVERY_REQUIRED"))
			return
		}
		if !apkWorkspaceIntentsAbsent(p.directory) {
			m.installBlocked = true
			result = errors.Join(result, errors.New("P4_WORKSPACE_RECOVERY_REQUIRED"))
			return
		}
		if id, e := ownedDirectory(p.directory); os.IsNotExist(e) {
			return
		} else if e != nil || id != stageID {
			// privateDir wraps missing directories; distinguish actual absence.
			if _, absent := os.Lstat(p.directory); os.IsNotExist(absent) {
				return
			}
			m.installBlocked = true
			result = errors.Join(result, errors.New("P4_WORKSPACE_RECOVERY_REQUIRED"))
			return
		}
		if e := os.RemoveAll(p.directory); e != nil {
			result = errors.Join(result, e)
		}
	}()
	w, err := mountAPKWorkspace(managedRoot, p, r.Mapping, budget)
	if err != nil {
		return apkPublication{}, err
	}
	released := false
	defer func() {
		if released {
			return
		}
		if e := workerResourcesAbsent(r); e != nil {
			result = errors.Join(result, fmt.Errorf("P4_WORKSPACE_RECOVERY_REQUIRED: %w", e))
			return
		}
		if e := releaseAPKWorkspace(w); e != nil {
			result = errors.Join(result, fmt.Errorf("P4_WORKSPACE_RECOVERY_REQUIRED: %w", e))
		}
	}()
	if err = exposeAPKInputs(filepath.Join(p.directory, "input")); err != nil {
		return apkPublication{}, err
	}
	for _, name := range []string{"etc", "etc/apk", "etc/apk/keys"} {
		dir := filepath.Join(w.target, name)
		if err = os.Mkdir(dir, 0700); err != nil {
			return apkPublication{}, err
		}
		// Public guest system directory; APK key directories remain private.
		if name == "etc" {
			if err = os.Chmod(dir, 0755); err != nil {
				return apkPublication{}, err
			}
		}
		if err = os.Chown(dir, int(r.Mapping.Base), int(r.Mapping.Base)); err != nil {
			return apkPublication{}, err
		}
	}
	device, err := backingDevice(p.directory)
	if err != nil {
		return apkPublication{}, err
	}
	for _, step := range []struct {
		code string
		args []string
	}{
		{"P4_APK_STAGE_1", p.verifyArgs}, {"P4_APK_INIT_DB", p.initArgs}, {"P4_APK_STAGE_2", p.solveArgs}, {"P4_APK_STAGE_3", p.installArgs},
	} {
		if step.code == "P4_APK_STAGE_3" {
			phase = "P4_APK_BASE_DATA"
			base, e := p.baseDataPreparation(plan.Architecture)
			if e != nil {
				return apkPublication{}, e
			}
			if e = runAPKWorker(ctx, r, base, w, base.installArgs, device); e != nil {
				return apkPublication{}, e
			}
			if e = workerResourcesAbsent(r); e != nil {
				return apkPublication{}, e
			}
			if e = w.verify(); e != nil {
				return apkPublication{}, e
			}
			if e = validateAPKBaseAudioGroup(w.target, r.Mapping); e != nil {
				return apkPublication{}, e
			}
		}
		phase = step.code
		if err = runAPKWorker(ctx, r, p, w, step.args, device); err != nil {
			return apkPublication{}, err
		}
		if phase == "P4_APK_INIT_DB" || phase == "P4_APK_STAGE_2" {
			if err = workerResourcesAbsent(r); err != nil {
				return apkPublication{}, err
			}
			if err = w.verify(); err != nil {
				return apkPublication{}, err
			}
			if err = validateAPKEmptyDatabase(w.target, r.Mapping); err != nil {
				return apkPublication{}, err
			}
		}
	}
	phase = "P4_INSTALL_ROOT_VERIFY"
	if err = p.validateInstalledRoot(ctx, maxDB); err != nil {
		return apkPublication{}, err
	}
	if err = w.verify(); err != nil {
		return published, err
	}
	if err = workerResourcesAbsent(r); err != nil {
		return published, err
	}
	dest, err = apkRevisionDir(managedRoot, r, true)
	if err != nil {
		return published, err
	}
	if err = noAPKRevisionMounts(managedRoot, dest); err != nil {
		return published, err
	}
	phase = "P4_INSTALL_PUBLISH"
	published, err = publishAPKTree(ctx, managedRoot, r, w.target, budget, plan, func() error {
		if e := releaseAPKWorkspace(w); e != nil {
			return e
		}
		released = true
		return nil
	})
	if err != nil {
		if diagnosticErr := recordAPKPublicationFailure(managedRoot, r.Session, err); diagnosticErr != nil {
			err = errors.Join(err, fmt.Errorf("P4_WORKER_DIAGNOSTIC_UNAVAILABLE: %w", diagnosticErr))
		}
	}
	return published, err
}

// A preceding native stage must not redirect the next worker's key bind into
// a symlink or foreign directory. The private stage mount is checked separately.
func checkAPKWorkerTargets(root string, mapping Mapping) error {
	for _, name := range []string{"etc", "etc/apk", "etc/apk/keys"} {
		path := filepath.Join(root, name)
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || resolved != path {
			return errors.New("P4_WORKER_UNSAFE_KEY_TARGET")
		}
		st, err := os.Lstat(path)
		if err != nil {
			return err
		}
		s, ok := st.Sys().(*syscall.Stat_t)
		if !ok || !st.IsDir() || s.Uid != mapping.Base || s.Gid != mapping.Base || st.Mode().Perm()&0022 != 0 {
			return errors.New("P4_WORKER_UNSAFE_KEY_TARGET")
		}
	}
	return nil
}

// Installation receives the larger release-authorized budget. All other
// phases are capped separately; a caller's smaller explicit budget remains.
func apkPhaseResources(r Request, p apkInstallPreparation, args []string) Request {
	ceiling := int64(256 << 20)
	if apkWorkerPhase(p, args) == "install" {
		ceiling = 1 << 30
	}
	if r.Limits.Memory > ceiling {
		r.Limits.Memory = ceiling
	}
	return r
}
