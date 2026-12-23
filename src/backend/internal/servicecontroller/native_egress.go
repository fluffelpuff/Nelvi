package servicecontroller

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"sync"
	"time"

	"nelvi/internal/networkgateway"
	"nelvi/internal/runtimeprovider"
)

// A private adapter for the authorized post-commit session lifecycle.
// A trusted caller must provide a complete topology policy and an authorization
// check against Core's canonical session (including the current login).
// Never derive that check or policy from the container or browser.
type nativeEgressTransport struct {
	controller *DockerController
	session    runtimeprovider.Session
	container  string
	ctx        context.Context
	cancel     context.CancelFunc
	lease      *networkgateway.NativeEgressLease
	authorize  func(context.Context, runtimeprovider.Session) error
	hostVerify func(context.Context) error
	workers    chan struct{}
	checks     chan struct{}
	ingress    []netip.Prefix
	inventory  []netip.Prefix
	workerMu   sync.Mutex
	workerWG   sync.WaitGroup
	draining   bool
}

func nativeEgressMatches(s runtimeprovider.Session, n *nativeInspection, pin string) bool {
	if s.Native == nil || s.Native.Spec.Network != "public-internet" || s.State != runtimeprovider.SessionRunning || n == nil || !n.State.Running || n.State.Paused || !validNativeImageID(pin) || n.Image != pin || n.HostConfig.NetworkMode != "none" {
		return false
	}
	l := n.Config.Labels
	return l[nativeNetworkLabel] == "public-internet" && l[componentLabel] == nativeInstalledComponent && l[instanceIDLabel] == s.ID && l[serviceIDLabel] == s.AppID && l[organizationIDLabel] == s.OrganizationID && l[userIDLabel] == s.UserID && l[nativeArtifactLabel] == s.Native.ArtifactSHA256 && l[nativeImageLabel] == s.Native.Spec.Image && l[nativeCPUlabel] == strconv.FormatUint(s.Native.Spec.CPUMilli, 10) && l[nativeMemoryLabel] == strconv.FormatUint(s.Native.Spec.MemoryMiB, 10) && l[nativePIDsLabel] == strconv.FormatUint(s.Native.Spec.PIDs, 10)
}

func (c *DockerController) newNativeEgressTransport(parent context.Context, s runtimeprovider.Session, dns netip.AddrPort, ingress []netip.Prefix, authorize func(context.Context, runtimeprovider.Session) error) (*nativeEgressTransport, error) {
	return c.newNativeEgressTransportWithHost(parent, s, dns, ingress, authorize, "", nil)
}

// The lifecycle must supply an independently verified host path. No production
// caller may substitute an operator flag or the local Docker inventory for it.
func (c *DockerController) newNativeEgressTransportWithHost(parent context.Context, s runtimeprovider.Session, dns netip.AddrPort, ingress []netip.Prefix, authorize func(context.Context, runtimeprovider.Session) error, socket string, hostVerify func(context.Context) error) (*nativeEgressTransport, error) {
	if (socket == "") != (hostVerify == nil) {
		return nil, errors.New("native host transport guard required")
	}
	if parent == nil || parent.Err() != nil || authorize == nil || !nativeSessionID.MatchString(s.ID) || s.Native == nil || s.Native.Spec.Network != "public-internet" || s.State != runtimeprovider.SessionRunning {
		return nil, errors.New("native egress authorization required")
	}
	normalized, err := runtimeprovider.NormalizeSession(s)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	if !c.claimNativeEgress(normalized.ID, cancel) {
		cancel()
		return nil, errors.New("native egress lease already owned")
	}
	owned := false
	defer func() {
		if !owned {
			cancel()
			c.releaseNativeEgress(normalized.ID)
		}
	}()
	binding := *normalized.Native
	normalized.Native = &binding
	t := &nativeEgressTransport{controller: c, session: normalized, ctx: ctx, cancel: cancel, authorize: authorize, workers: make(chan struct{}, 8), checks: make(chan struct{}, 1), ingress: append([]netip.Prefix(nil), ingress...), hostVerify: hostVerify}
	// Snapshot observed local and Docker networks before constructing the lease.
	// This cannot attest outer-host NAT or routing; production callers remain disabled.
	snapshotCtx, stopSnapshot := context.WithTimeout(ctx, 2*time.Second)
	if err := c.lockNativeOperation(snapshotCtx); err != nil {
		stopSnapshot()
		cancel()
		return nil, err
	}
	err = c.nativeReady(snapshotCtx)
	if err == nil {
		t.inventory, err = c.nativeEgressInventory(snapshotCtx, t.ingress)
	}
	stopSnapshot()
	c.mu.Unlock()
	if err != nil {
		cancel()
		return nil, err
	}
	verify := func(checkCtx context.Context) error {
		_, err := t.checkContext(checkCtx)
		if err != nil {
			t.close()
		}
		return err
	}
	var policy *networkgateway.NativePublicEgress
	if socket != "" {
		policy, err = networkgateway.NewHostBoundNativePublicEgress(dns, t.inventory, socket, verify)
	} else {
		policy, err = networkgateway.NewGuardedNativePublicEgress(dns, t.inventory, verify)
	}
	if err != nil {
		cancel()
		return nil, err
	}
	if socket != "" {
		t.hostVerify = func(ctx context.Context) error {
			if err := policy.VerifyHostSocket(); err != nil {
				return err
			}
			return hostVerify(ctx)
		}
	}
	t.lease, err = networkgateway.NewNativeEgressLease(ctx, policy)
	if err != nil {
		cancel()
		return nil, err
	}
	id, err := t.check()
	if err != nil {
		t.close()
		return nil, err
	}
	t.container = id
	owned = true
	go func() {
		poolDone := make(chan struct{})
		go func() {
			defer close(poolDone)
			runNativeEgressPool(t.ctx, cap(t.workers), t.runWorker)
		}()
		t.monitor()
		<-poolDone
		t.drainWorkers()
		c.releaseNativeEgress(normalized.ID)
	}()
	return t, nil
}
func (t *nativeEgressTransport) close()                 { t.cancel(); t.lease.Close() }
func (t *nativeEgressTransport) check() (string, error) { return t.checkContext(t.ctx) }
func (t *nativeEgressTransport) checkContext(parent context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	// A timed-out authority check revokes existing streams even if a future
	// authorization implementation fails to return promptly.
	stopTimeout := context.AfterFunc(ctx, t.close)
	defer func() { stopTimeout(); cancel() }()
	// Serialize this lease's own worker and monitor checks. A timeout still revokes the lease.
	select {
	case t.checks <- struct{}{}:
		defer func() { <-t.checks }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if t.hostVerify != nil && t.hostVerify(ctx) != nil {
		return "", errors.New("native host guard unavailable")
	}
	expected := t.session
	binding := *expected.Native
	expected.Native = &binding
	if ctx.Err() != nil || t.authorize(ctx, expected) != nil {
		return "", errors.New("native egress authorization lost")
	}
	c := t.controller
	if err := c.lockNativeOperation(ctx); err != nil {
		return "", err
	}
	defer c.mu.Unlock()
	if err := c.nativeReady(ctx); err != nil {
		return "", err
	}
	current, err := c.nativeEgressInventory(ctx, t.ingress)
	if err != nil || !slices.Equal(current, t.inventory) {
		return "", errors.New("native egress topology changed or unavailable")
	}
	n, err := c.nativeInspect(ctx, t.session.ID)
	if err != nil {
		return "", err
	}
	if ctx.Err() != nil || !nativeEgressMatches(t.session, n, c.nativeImagePin(ctx, t.session.Native.Spec.Image)) {
		return "", errors.New("native egress container identity mismatch")
	}
	if t.container != "" && t.container != n.ID {
		return "", errors.New("native egress container changed")
	}
	return n.ID, nil
}
func (t *nativeEgressTransport) monitor() {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	defer t.close()
	for {
		select {
		case <-t.ctx.Done():
			return
		case <-tick.C:
			if _, err := t.check(); err != nil {
				return
			}
		}
	}
}

// One worker per private Docker exec stream. The lease owns the bounded pool.
// The app cannot choose a Docker
// command, host socket, target container or policy.
func (t *nativeEgressTransport) runWorker(slot int) error {
	if !t.admitWorker() {
		return errors.New("native egress lease closing")
	}
	defer t.workerWG.Done()
	select {
	case t.workers <- struct{}{}:
	default:
		return errors.New("native egress worker limit")
	}
	defer func() { <-t.workers }()
	// The immutable container ID has been inspected before starting the pool.
	// The monitor and the gateway's live policy checks independently revoke it.
	// Do not queue eight expensive topology scans for idle workers.
	id := t.container
	if !containerIDPattern.MatchString(id) || t.ctx.Err() != nil {
		return errors.New("native egress container unavailable")
	}
	runner, ok := t.controller.runner.(execRunner)
	if !ok {
		return errors.New("native egress private transport unavailable")
	}
	if err := os.MkdirAll(runner.configDir, 0700); err != nil {
		return err
	}
	// Close stdin first so the remote exec exits, rather than killing only
	// the local Docker CLI on lease cancellation. The socket and upstream
	// stream are revoked immediately by t.ctx and the lease.
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.ctx))
	defer cancel()
	cmd := exec.CommandContext(ctx, runner.binary, dockerCLIArgs(runner.host, "exec", "-i", "--env", "GOMAXPROCS=1", id, "/usr/local/bin/nelvi-native-egress", "bridge", strconv.Itoa(slot))...)
	cmd.WaitDelay = time.Second
	cmd.Dir = t.controller.cfg.TempDir
	cmd.Env = append(os.Environ(), "DOCKER_CONFIG="+runner.configDir)
	stderr := &nativeBridgeDiagnostics{}
	cmd.Stderr = stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer out.Close()
	if err = cmd.Start(); err != nil {
		log.Printf("native egress worker start failed: session=%s slot=%d", t.session.ID, slot)
		return err
	}
	pipe := &nativeEgressPipe{Reader: out, Writer: in, closeFn: func() { _ = in.Close(); _ = out.Close() }}
	err = serveNativeEgressWorker(t.ctx, pipe, t.lease.ServeSOCKS)
	_ = pipe.Close()
	waitErr := waitNativeEgressExec(cmd, cancel)
	exit := -1
	if cmd.ProcessState != nil {
		exit = cmd.ProcessState.ExitCode()
	}
	diagnostic := stderr.code()
	revoked := t.ctx.Err() != nil
	if (!revoked && (waitErr != nil || err != nil || stderr.total > 0)) || (revoked && ((exit > 0 && exit != 137) || (diagnostic != "none" && diagnostic != "unclassified"))) {
		log.Printf("native egress worker ended: session=%s slot=%d exit=%d diagnostic=%s stderrBytes=%d streamFailed=%t revoked=%t", t.session.ID, slot, exit, diagnostic, stderr.total, err != nil, revoked)
	}
	if waitErr != nil {
		return waitErr
	}
	return err
}

// Reap the local exec before another worker can occupy its slot. If Docker
// loses the stream, the container-side slot lock also fences replacements.
func waitNativeEgressExec(cmd *exec.Cmd, cancel context.CancelFunc) error {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		cancel()
		return <-done
	}
}

// Idle exec workers must not consume the SOCKS attempt budget or handshake
// deadline. Only the first application byte enters the gateway protocol.
func serveNativeEgressWorker(ctx context.Context, pipe *nativeEgressPipe, serve func(io.ReadWriteCloser) error) error {
	stop := context.AfterFunc(ctx, func() { _ = pipe.Close() })
	defer stop()
	defer pipe.Close()
	var first [1]byte
	if _, err := io.ReadFull(pipe.Reader, first[:]); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// The cancellation callback only closes the underlying pipes; it never
	// mutates the reader. Replay the byte without dropping or duplicating it.
	return serve(&nativeEgressPipe{Reader: io.MultiReader(bytes.NewReader(first[:]), pipe.Reader), Writer: pipe.Writer, closeFn: func() { _ = pipe.Close() }})
}

// Bound replacement rate even when docker exec or the listener is failing.
// There are no detached workers; the lease claim survives until all exit.
func nativeEgressRetryDelay(failures int) time.Duration {
	if failures <= 0 {
		return 250 * time.Millisecond
	}
	return min(time.Second<<min(failures-1, 5), 30*time.Second)
}

func runNativeEgressPool(ctx context.Context, count int, run func(int) error) {
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			// Avoid simultaneous cold exec bursts in a resource-limited app.
			start := time.NewTimer(time.Duration(slot) * 100 * time.Millisecond)
			select {
			case <-ctx.Done():
				start.Stop()
				return
			case <-start.C:
			}
			failures := 0
			for ctx.Err() == nil {
				if err := run(slot); err != nil {
					failures = min(failures+1, 6)
				} else {
					failures = 0
				}
				timer := time.NewTimer(nativeEgressRetryDelay(failures))
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
		}(i)
	}
	wg.Wait()
}

type nativeEgressPipe struct {
	io.Reader
	io.Writer
	once    sync.Once
	closeFn func()
}

func (p *nativeEgressPipe) Close() error { p.once.Do(p.closeFn); return nil }

// A claim is an ephemeral transport resource, not another session registry.
// It stays reserved until all admitted workers have actually exited.
func (c *DockerController) claimNativeEgress(id string, cancel context.CancelFunc) bool {
	c.nativeEgressMu.Lock()
	defer c.nativeEgressMu.Unlock()
	if _, exists := c.nativeEgressClaims[id]; exists {
		return false
	}
	if c.nativeEgressClaims == nil {
		c.nativeEgressClaims = make(map[string]context.CancelFunc)
	}
	c.nativeEgressClaims[id] = cancel
	return true
}

// Cancel synchronously before a suspend or terminate operation, even if the
// Docker action itself fails. Do not wait under the lifecycle mutex.
func (c *DockerController) revokeNativeEgress(id string) {
	c.nativeEgressMu.Lock()
	defer c.nativeEgressMu.Unlock()
	if cancel := c.nativeEgressClaims[id]; cancel != nil {
		cancel()
	}
}
func (c *DockerController) releaseNativeEgress(id string) {
	c.nativeEgressMu.Lock()
	defer c.nativeEgressMu.Unlock()
	delete(c.nativeEgressClaims, id)
}
func (t *nativeEgressTransport) admitWorker() bool {
	t.workerMu.Lock()
	defer t.workerMu.Unlock()
	if t.draining || t.ctx.Err() != nil {
		return false
	}
	t.workerWG.Add(1)
	return true
}
func (t *nativeEgressTransport) drainWorkers() {
	t.workerMu.Lock()
	t.draining = true
	t.workerMu.Unlock()
	t.workerWG.Wait()
}
