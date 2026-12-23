package sandbox

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// directProcess is the manager-owned execution handle. Its child cannot start
// application code until the manager has independently checked the kernel
// identity, limits, and stacked filter. Construction uses no OCI binary;
// network evidence reuses the trusted manager's namespace inspection.
// Both production Native Guests and APK workers use this construction primitive.
type directProcess struct {
	cmd             *exec.Cmd
	gate            *os.File
	group           *directCgroup
	request         Request
	device          string
	startTime       string
	guestPID        int
	done            chan struct{}
	waitErr         error
	started         bool
	worker          bool
	workerCaps      uint64
	control         *os.File
	nwcControl      *net.UnixConn
	nwcPeer         graphicsPeerIdentity
	nwcEpoch        uint64
	supervisorStart string
	networkProof    string
	exit            syscall.WaitStatus
	exitErr         error
}

func prepareDirectProcess(ctx context.Context, r Request, device, root string, env []string, output *os.File) (*directProcess, error) {
	if env == nil && (r.Limits.Memory <= 0 || r.Limits.CPUQuota <= 0) {
		return nil, errors.New("P3_RESOURCE_ALLOCATOR_REQUIRED")
	}
	if err := r.validate(); err != nil {
		return nil, err
	}
	if root != filepath.Join(managedRoot, "sessions", r.Session, "rootfs") {
		return nil, errors.New("NATIVE_DIRECT_ROOT_BINDING")
	}
	if err := privateDir(root); err != nil {
		return nil, err
	}
	spec := directInitSpec{Root: root, Mapping: r.Mapping, Session: r.Session, Graphical: r.Graphical, GraphicsProtocol: r.GraphicsProtocol, PublicInternet: r.PublicInternet, Policy: r.Seccomp}
	if r.PersistentProfile {
		if r.Provider == nil || !r.Provider.matches(bindingFor(r)) {
			return nil, errors.New("NATIVE_DIRECT_PROFILE_BINDING")
		}
		spec.ProfileKey = profileOwnerFor(r.Provider).key()
	}
	raw, err := config(r, device)
	if err != nil {
		return nil, err
	}
	var canonical struct{ Process struct{ Args, Env []string } }
	if err = json.Unmarshal(raw, &canonical); err != nil {
		return nil, err
	}
	spec.Args, spec.Env = canonical.Process.Args, canonical.Process.Env
	// Only the existing disposable probe supplies a non-product environment.
	if env != nil {
		if r.Graphical || r.PersistentProfile || r.PublicInternet || r.App != "nelvi.direct-probe" {
			return nil, errors.New("NATIVE_DIRECT_ENV_OVERRIDE")
		}
		spec.Env = env
	}
	return prepareDirectLaunch(ctx, r, spec, device, output)
}

func prepareDirectLaunch(ctx context.Context, r Request, spec directInitSpec, device string, output *os.File) (_ *directProcess, result error) {
	if os.Getpid() != 1 || os.Geteuid() != 0 || output == nil {
		return nil, errors.New("NATIVE_DIRECT_MANAGER_IDENTITY")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, ok := ctx.Deadline(); !ok {
		return nil, errors.New("NATIVE_DIRECT_DEADLINE_REQUIRED")
	}
	if err := spec.validate(); err != nil {
		return nil, err
	}
	group, err := prepareDirectCgroup(r, device)
	if err != nil {
		return nil, err
	}
	defer func() {
		if result != nil {
			result = errors.Join(result, group.removeEmpty())
		}
	}()
	attrs, err := directChildAttrs(r.Mapping, group)
	if err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	p, err := launchDirectInit(ctx, exe, spec, attrs, output)
	if err != nil {
		return nil, err
	}
	p.group, p.request, p.device, p.worker = group, r, device, spec.Worker
	if spec.Worker {
		p.workerCaps = apkWorkerCapabilityMask(spec.Args)
	}
	defer func() {
		if result != nil {
			stop, cancel := context.WithTimeout(context.Background(), sessionCleanupBudget)
			defer cancel()
			result = errors.Join(result, p.killAndWait(stop))
		}
	}()
	p.startTime, err = processStart(p.guestPID)
	if err != nil {
		return nil, err
	}
	for {
		if err = verifyNestedSeccomp(p.cmd.Process.Pid); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return nil, errors.Join(ctx.Err(), err)
		case <-p.done:
			return nil, errors.New("NATIVE_DIRECT_SUPERVISOR_EXITED")
		case <-time.After(5 * time.Millisecond):
		}
	}
	if err = p.verifyBeforeStart(ctx); err != nil {
		return nil, err
	}
	if r.PublicInternet {
		n, e := openGuestNetwork(p.guestPID)
		if e != nil {
			return nil, e
		}
		_, e = n.run(ctx, "", "ip", "link", "set", "lo", "up")
		n.close()
		if e != nil {
			return nil, e
		}
		p.networkProof, err = configureGuestNetwork(ctx, p.guestPID)
		if err != nil {
			return nil, err
		}
	}
	return p, nil
}

// Recheck kernel evidence at the actual release barrier, not only after
// clone. The supervisor must remain the manager's exact child and the
// mapped guest must remain its only child. No PID-only adoption is allowed.
func (p *directProcess) verifyBeforeStart(ctx context.Context) error {
	if p == nil || p.group == nil || p.cmd == nil || p.cmd.Process == nil {
		return errors.New("NATIVE_DIRECT_PROCESS_REQUIRED")
	}
	select {
	case <-p.done:
		return errors.New("NATIVE_DIRECT_SUPERVISOR_EXITED")
	default:
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	supervisor := p.cmd.Process.Pid
	if start, e := processStart(supervisor); e != nil || start != p.supervisorStart {
		return errors.New("NATIVE_DIRECT_SUPERVISOR_IDENTITY")
	}
	if err := checkAPKWorkerChild(supervisor); err != nil {
		return err
	}
	pid, err := directGuestPID(supervisor)
	if err != nil || pid != p.guestPID {
		return errors.New("NATIVE_DIRECT_CHILD_IDENTITY")
	}
	current, err := processStart(pid)
	if err != nil || current != p.startTime {
		return errors.New("NATIVE_DIRECT_PID_IDENTITY")
	}
	if err = p.group.verifyMember(supervisor); err != nil {
		return err
	}
	if err = p.group.verifyMember(pid); err != nil {
		return err
	}
	if err = verifyDirectCredentials(supervisor, 0); err != nil {
		return err
	}
	if err = verifyNestedSeccomp(supervisor); err != nil {
		return err
	}
	uid := p.request.Mapping.Base + directGuestUID
	var caps uint64
	if p.worker {
		uid = p.request.Mapping.Base
		caps = p.workerCaps
	}
	if err = verifyDirectCredentials(pid, uid, caps); err != nil {
		return err
	}
	if err = verifyCreatedIdentity(p.request, Created{PID: pid}); err != nil {
		return err
	}
	if err = verifyNestedSeccomp(pid); err != nil {
		return err
	}
	if err = verifyLimits(cgroupRoot, p.request, p.device); err != nil {
		return err
	}
	if p.networkProof != "" {
		return verifyGuestNetwork(ctx, pid, p.networkProof)
	}
	return verifyDisconnectedNetwork(ctx, pid)
}

// launchDirectInit is shared by the kernel test and manager construction. The
// manager always supplies cgroup-bound attributes from directChildAttrs.
func launchDirectInit(ctx context.Context, exe string, spec directInitSpec, attrs *syscall.SysProcAttr, output *os.File) (_ *directProcess, result error) {
	if err := spec.validate(); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(spec)
	if err != nil || len(raw) > directInitLimit {
		return nil, errors.New("NATIVE_DIRECT_INIT_BOUND")
	}
	configR, configW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer configR.Close()
	defer configW.Close()
	readyR, readyW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer readyR.Close()
	defer readyW.Close()
	gateR, gateW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer gateR.Close()
	defer func() {
		if result != nil {
			_ = gateW.Close()
		}
	}()
	control, guestControl, err := directRelayPair()
	if err != nil {
		return nil, err
	}
	defer guestControl.Close()
	defer func() {
		if result != nil {
			_ = control.Close()
		}
	}()
	graphics, guestGraphics, err := makeDirectNWCControl(spec.GraphicsProtocol == "nelvi-ngs-v1")
	if err != nil {
		return nil, err
	}
	defer guestGraphics.Close()
	defer func() {
		if result != nil && graphics != nil {
			_ = graphics.Close()
		}
	}()
	statusR, statusW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer statusW.Close()
	defer func() {
		if result != nil {
			_ = statusR.Close()
		}
	}()
	cmd := exec.Command(exe, directInitArg)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C", "GOMAXPROCS=1"}
	cmd.Stdin = nil
	cmd.Stdout = output
	cmd.Stderr = output
	cmd.ExtraFiles = []*os.File{configR, readyW, gateR, guestControl, statusW, guestGraphics}
	cmd.SysProcAttr = attrs
	if err = cmd.Start(); err != nil {
		return nil, fmt.Errorf("NATIVE_DIRECT_CLONE: %w", err)
	}
	_ = configR.Close()
	_ = readyW.Close()
	_ = gateR.Close()
	_ = guestControl.Close()
	_ = guestGraphics.Close()
	_ = statusW.Close()
	p := &directProcess{cmd: cmd, gate: gateW, done: make(chan struct{}), control: control, nwcControl: graphics}
	go func() { p.waitErr = cmd.Wait(); p.exit, p.exitErr = directReadExit(statusR, cmd); close(p.done) }()
	defer func() {
		if result != nil {
			stop, cancel := context.WithTimeout(context.Background(), sessionCleanupBudget)
			defer cancel()
			result = errors.Join(result, p.killAndWait(stop))
		}
	}()
	// Pipe deadlines keep an incomplete bootstrap from blocking the manager.
	deadline, ok := ctx.Deadline()
	if !ok {
		return nil, errors.New("NATIVE_DIRECT_DEADLINE_REQUIRED")
	}
	if err = configW.SetWriteDeadline(deadline); err != nil {
		return nil, err
	}
	if _, err = configW.Write(raw); err != nil {
		return nil, err
	}
	if err = configW.Close(); err != nil {
		return nil, err
	}
	if err = readyR.SetReadDeadline(deadline); err != nil {
		return nil, err
	}
	if err = readDirectInitReady(readyR); err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	for {
		if err = verifyDirectCredentials(p.cmd.Process.Pid, 0); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return nil, errors.Join(ctx.Err(), err)
		case <-p.done:
			return nil, errors.New("NATIVE_DIRECT_SUPERVISOR_EXITED")
		case <-time.After(5 * time.Millisecond):
		}
	}
	p.supervisorStart, err = processStart(p.cmd.Process.Pid)
	if err != nil {
		return nil, err
	}
	p.guestPID, err = directGuestPID(p.cmd.Process.Pid)
	if err != nil {
		return nil, err
	}
	return p, nil
}

// The only allowed child of the freshly created, trusted PID-1 supervisor
// is its mapped bootstrap. It is still blocked on the start pipe here.
func directGuestPID(supervisor int) (int, error) {
	tasks, err := os.ReadDir(fmt.Sprintf("/proc/%d/task", supervisor))
	if err != nil {
		return 0, err
	}
	found := map[int]bool{}
	for _, task := range tasks {
		raw, e := os.ReadFile(fmt.Sprintf("/proc/%d/task/%s/children", supervisor, task.Name()))
		if e != nil {
			return 0, e
		}
		for _, s := range strings.Fields(string(raw)) {
			pid, e := strconv.Atoi(s)
			if e != nil || pid <= 0 {
				return 0, errors.New("NATIVE_DIRECT_CHILD_PID")
			}
			found[pid] = true
		}
	}
	if len(found) != 1 {
		return 0, errors.New("NATIVE_DIRECT_CHILD_COUNT")
	}
	for pid := range found {
		return pid, nil
	}
	return 0, errors.New("NATIVE_DIRECT_CHILD_MISSING")
}

func verifyDirectCredentials(pid int, uid uint32, caps ...uint64) error {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return err
	}
	return checkDirectCredentials(string(raw), uid, caps...)
}

func checkDirectCredentials(raw string, uid uint32, caps ...uint64) error {
	var mask uint64
	if len(caps) > 0 {
		mask = caps[0]
	}
	fields := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		key, val, ok := strings.Cut(line, ":")
		if ok {
			if _, present := fields[key]; present {
				return errors.New("NATIVE_DIRECT_CREDENTIALS_AMBIGUOUS")
			}
			fields[key] = strings.Join(strings.Fields(val), " ")
		}
	}
	identity := strings.TrimSpace(strings.Repeat(fmt.Sprintf("%d ", uid), 4))
	if fields["Uid"] != identity || fields["Gid"] != identity {
		return errors.New("NATIVE_DIRECT_MAPPED_IDENTITY")
	}
	for _, key := range []string{"CapInh", "CapPrm", "CapEff", "CapBnd", "CapAmb"} {
		v, e := strconv.ParseUint(fields[key], 16, 64)
		want := uint64(0)
		if key == "CapPrm" || key == "CapEff" || key == "CapBnd" {
			want = mask
		}
		if e != nil || v != want {
			return fmt.Errorf("NATIVE_DIRECT_CAPABILITY: %s", key)
		}
	}
	groups, present := fields["Groups"]
	if fields["NoNewPrivs"] != "1" || fields["Seccomp"] != "2" || !present || groups != "" {
		return errors.New("NATIVE_DIRECT_CREDENTIALS")
	}
	return nil
}

func (p *directProcess) start(ctx context.Context) error {
	if p == nil || p.gate == nil || p.started {
		return errors.New("NATIVE_DIRECT_START_STATE")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.group != nil {
		if err := p.verifyBeforeStart(ctx); err != nil {
			return err
		}
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return errors.New("NATIVE_DIRECT_DEADLINE_REQUIRED")
	}
	if err := p.gate.SetWriteDeadline(deadline); err != nil {
		return err
	}
	if _, err := p.gate.Write([]byte{1}); err != nil {
		return err
	}
	err := p.gate.Close()
	p.gate = nil
	p.started = true
	return err
}
func (p *directProcess) wait(ctx context.Context) error {
	if p == nil || p.done == nil {
		return errors.New("NATIVE_DIRECT_PROCESS_REQUIRED")
	}
	select {
	case <-p.done:
		return errors.Join(p.waitErr, p.exitErr)
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (p *directProcess) killAndWait(ctx context.Context) error {
	if p.nwcControl != nil {
		_ = p.nwcControl.Close()
		p.nwcControl = nil
	}
	if p.control != nil {
		_ = p.control.Close()
		p.control = nil
	}
	if p.gate != nil {
		_ = p.gate.Close()
		p.gate = nil
	}
	select {
	case <-p.done:
		return nil
	default:
	}
	// os.Process.Kill uses the exact owned child handle; no global PID search.
	if err := p.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	select {
	case <-p.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (p *directProcess) stop(ctx context.Context) error {
	if p == nil || p.group == nil {
		return errors.New("NATIVE_DIRECT_CGROUP_REQUIRED")
	}
	if err := p.group.verify(); err != nil {
		return err
	}
	if err := p.killAndWait(ctx); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(p.group.dir, "cgroup.kill"), []byte("1"), 0); err != nil {
		return err
	}
	if err := waitEmpty(ctx, p.group.dir); err != nil {
		return err
	}
	return p.group.removeEmpty()
}

// prepareDirectAPKProcess consumes the existing verified APK worker spec. It
// uses the same launch barrier and cgroup ownership as Native Guests. No
// application or external caller can supply a worker command or policy.
func prepareDirectAPKProcess(ctx context.Context, r Request, p apkInstallPreparation, w apkWorkspace, args []string, device string, output *os.File) (_ *directProcess, result error) {
	r = apkPhaseResources(r, p, args)
	r, err := canonicalAPKWorkerRequest(r)
	if err != nil {
		return nil, err
	}
	if os.Getpid() != 1 || os.Geteuid() != 0 || output == nil {
		return nil, errors.New("NATIVE_DIRECT_MANAGER_IDENTITY")
	}
	if err := w.verify(); err != nil {
		return nil, err
	}
	if err := checkAPKWorkerTargets(w.target, w.mapping); err != nil {
		return nil, err
	}
	if err := verifyAPKWorkerRoot(); err != nil {
		return nil, err
	}
	raw, err := apkWorkerConfig(r, p, w, args, device)
	if err != nil {
		return nil, err
	}
	spec, err := directAPKInitSpec(r, raw)
	if err != nil {
		return nil, err
	}
	return prepareDirectLaunch(ctx, r, spec, device, output)
}

// The persisted worker contract is pretty-printed JSON. Strip only JSON
// whitespace before comparing the exact release-owned policy; do not
// accept reordered, substituted, duplicated, or additional policy fields.
func directAPKInitSpec(r Request, raw []byte) (directInitSpec, error) {
	var canonical struct {
		Process struct {
			Args, Env    []string
			Capabilities map[string][]string
		}
		Linux struct{ Seccomp json.RawMessage }
	}
	if err := json.Unmarshal(raw, &canonical); err != nil {
		return directInitSpec{}, fmt.Errorf("NATIVE_DIRECT_WORKER_SPEC: %w", err)
	}
	var policy bytes.Buffer
	if err := json.Compact(&policy, canonical.Linux.Seccomp); err != nil {
		return directInitSpec{}, fmt.Errorf("NATIVE_DIRECT_WORKER_SPEC: %w", err)
	}
	want := apkWorkerCapabilityNames(apkWorkerCapabilityMask(canonical.Process.Args))
	if len(canonical.Process.Capabilities) != 5 {
		return directInitSpec{}, errors.New("NATIVE_DIRECT_WORKER_CAP_POLICY")
	}
	for _, key := range []string{"bounding", "effective", "permitted", "inheritable", "ambient"} {
		got, ok := canonical.Process.Capabilities[key]
		expected := want
		if key == "inheritable" || key == "ambient" {
			expected = []string{}
		}
		if !ok || got == nil || !slices.Equal(got, expected) {
			return directInitSpec{}, errors.New("NATIVE_DIRECT_WORKER_CAP_POLICY")
		}
	}
	spec := directInitSpec{Root: apkWorkerRoot, Session: r.Session, Mapping: r.Mapping, Args: canonical.Process.Args, Env: canonical.Process.Env, Policy: policy.Bytes(), Worker: true}
	if err := spec.validate(); err != nil {
		return directInitSpec{}, err
	}
	return spec, nil
}

func directReadExit(f *os.File, cmd *exec.Cmd) (syscall.WaitStatus, error) {
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 5))
	if err != nil {
		return 0, err
	}
	supervisor, e := directCommandStatus(cmd)
	if e != nil {
		return 0, e
	}
	if len(raw) == 0 { // an exact manager-owned child killed during setup/cleanup
		if supervisor.Signaled() || (supervisor.Exited() && supervisor.ExitStatus() != 0) {
			return supervisor, nil
		}
		return 0, errors.New("NATIVE_DIRECT_EXIT_REPORT_MISSING")
	}
	if len(raw) != 4 {
		return 0, errors.New("NATIVE_DIRECT_EXIT_REPORT_INVALID")
	}
	st := syscall.WaitStatus(binary.LittleEndian.Uint32(raw))
	if uint32(st) > 0xffff || (!st.Exited() && !st.Signaled()) {
		return 0, errors.New("NATIVE_DIRECT_EXIT_REPORT_INVALID")
	}
	expected := st.ExitStatus()
	if st.Signaled() {
		expected = 128 + int(st.Signal())
	}
	if !supervisor.Exited() || supervisor.ExitStatus() != expected {
		return 0, errors.New("NATIVE_DIRECT_EXIT_REPORT_MISMATCH")
	}
	return st, nil
}

func (p *directProcess) liveIdentity() error {
	if p == nil || p.cmd == nil || p.cmd.Process == nil || p.group == nil {
		return errors.New("NATIVE_DIRECT_PROCESS_REQUIRED")
	}
	select {
	case <-p.done:
		return errors.New("NATIVE_DIRECT_SUPERVISOR_EXITED")
	default:
	}
	supervisor := p.cmd.Process.Pid
	if start, e := processStart(supervisor); e != nil || start != p.supervisorStart {
		return errors.New("NATIVE_DIRECT_SUPERVISOR_IDENTITY")
	}
	if err := checkAPKWorkerChild(supervisor); err != nil {
		return err
	}
	if start, e := processStart(supervisor); e != nil || start != p.supervisorStart {
		return errors.New("NATIVE_DIRECT_SUPERVISOR_IDENTITY")
	}
	if start, e := processStart(p.guestPID); e != nil || start != p.startTime {
		return errors.New("NATIVE_DIRECT_PID_IDENTITY")
	}
	raw, e := os.ReadFile(fmt.Sprintf("/proc/%d/status", p.guestPID))
	if e != nil {
		return e
	}
	found := false
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "PPid:") {
			if found || strings.TrimSpace(strings.TrimPrefix(line, "PPid:")) != strconv.Itoa(supervisor) {
				return errors.New("NATIVE_DIRECT_CHILD_IDENTITY")
			}
			found = true
		}
	}
	if !found {
		return errors.New("NATIVE_DIRECT_CHILD_IDENTITY")
	}
	if e = p.group.verifyMember(supervisor); e != nil {
		return e
	}
	if e = p.group.verifyMember(p.guestPID); e != nil {
		return e
	}
	return verifyCreatedIdentity(p.request, Created{PID: p.guestPID})
}
func (p *directProcess) state(ctx context.Context, bundle string) (Created, error) {
	state := Created{ID: p.request.Session, Bundle: bundle, NetworkProof: p.networkProof}
	if err := ctx.Err(); err != nil {
		return Created{}, err
	}
	if err := p.group.verify(); err != nil {
		return Created{}, err
	}
	select {
	case <-p.done:
		state.Status = "stopped"
		return state, p.exitErr
	default:
	}
	if err := p.liveIdentity(); err != nil {
		return Created{}, err
	}
	state.PID = p.guestPID
	state.Status = "created"
	if p.started {
		raw, e := os.ReadFile(filepath.Join(p.group.dir, "cgroup.events"))
		if e != nil {
			return Created{}, e
		}
		switch {
		case pauseEventsMatch(string(raw), "0"):
			state.Status = "running"
		case pauseEventsMatch(string(raw), "1"):
			state.Status = "paused"
		default:
			return Created{}, errors.New("NATIVE_DIRECT_FREEZE_EVIDENCE")
		}
	}
	return state, nil
}
func (p *directProcess) terminate() error {
	if err := p.liveIdentity(); err != nil {
		return err
	}
	guest, err := os.FindProcess(p.guestPID)
	if err != nil {
		return err
	}
	defer guest.Release()
	if err = p.liveIdentity(); err != nil {
		return err
	}
	return guest.Signal(syscall.SIGTERM)
}
func (p *directProcess) killGroup() error {
	if err := p.group.verify(); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(p.group.dir, "cgroup.kill"), []byte("1"), 0)
}
func (p *directProcess) setFrozen(ctx context.Context, paused bool) error {
	if err := p.liveIdentity(); err != nil {
		return err
	}
	want := "0"
	if paused {
		want = "1"
	}
	if err := os.WriteFile(filepath.Join(p.group.dir, "cgroup.freeze"), []byte(want), 0); err != nil {
		return err
	}
	for {
		if err := p.group.verify(); err != nil {
			return err
		}
		raw, e := os.ReadFile(filepath.Join(p.group.dir, "cgroup.events"))
		if e != nil {
			return e
		}
		if pauseEventsMatch(string(raw), want) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.done:
			return errors.New("NATIVE_DIRECT_SUPERVISOR_EXITED")
		case <-time.After(5 * time.Millisecond):
		}
	}
}
