//go:build linux

package networkgateway

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func gatewayTestScope(kind, id string, uid uint32) NativeGatewayScope {
	s := NativeGatewayScope{Kind: kind, ID: id, MappedUID: uid, MappedGID: uid, Denied: []netip.Prefix{netip.MustParsePrefix("8.8.8.0/24")}}
	if kind == "install" {
		s.Repositories = []string{"packages.example.com"}
		s.MappedUID, s.MappedGID = 0, 0
	}
	return s
}
func TestP6ScopeRules(t *testing.T) {
	s := gatewayTestScope("install", "job-1", 131068)
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"packages.example.com:443", "PACKAGES.EXAMPLE.COM:443"} {
		if !s.allows(target) {
			t.Fatal(target)
		}
	}
	for _, target := range []string{"packages.example.com:80", "other.example.com:443", "1.1.1.1:443", "packages.example.com.evil.com:443", "[::1]:443"} {
		if s.allows(target) {
			t.Fatal(target)
		}
	}
	badJob := s
	badJob.MappedUID, badJob.MappedGID = 131068, 131068
	for _, bad := range []NativeGatewayScope{gatewayTestScope("session", "../escape", 131068), badJob, gatewayTestScope("unknown", "job-1", 131068)} {
		if bad.validate() == nil {
			t.Fatal("invalid scope accepted")
		}
	}
	s.Repositories = []string{"localhost"}
	if s.validate() == nil {
		t.Fatal("local repo accepted")
	}
	for _, raw := range []string{`{"kind":"session","extra":true}` + "\n", strings.Repeat("a", gatewayGrantLimit) + "\n", `{} {}` + "\n"} {
		if _, e := readGatewayScope(bufio.NewReaderSize(strings.NewReader(raw), gatewayGrantLimit)); e == nil {
			t.Fatal("invalid frame accepted")
		}
	}
}

// Real Unix sockets and real kernel credentials, but a synthetic upstream.
// A hardlink to the individual socket models exposure of only that inode;
// it is NOT a Docker/OCI mount or network-namespace test.
func TestP6GatewayGuestHelper(t *testing.T) {
	path := os.Getenv("NELVI_P6_TEST_GUEST_SOCKET")
	if path == "" {
		return
	}
	if os.Getenv("NELVI_P6_TEST_GUEST_MODE") == "parallel" {
		var clients []net.Conn
		for i := 0; i < 24; i++ {
			c, err := net.DialTimeout("unix", path, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(5 * time.Second))
			nativeTestHello(t, c)
			nativeTestWrite(t, c, nativeTestDomain("www.example.com", 443))
			if nativeTestRead(t, c, 10)[1] != 0 {
				t.Fatal("parallel stream denied")
			}
			clients = append(clients, c)
		}
		for i := 0; i < 150; i++ {
			c, err := net.DialTimeout("unix", path, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			_ = c.SetDeadline(time.Now().Add(5 * time.Second))
			nativeTestHello(t, c)
			req := nativeTestDomain("www.example.com", 0)
			req[1] = 0xf0
			nativeTestWrite(t, c, req)
			if nativeTestRead(t, c, 10)[1] != 0 {
				c.Close()
				t.Fatal("DNS denied during TCP traffic")
			}
			c.Close()
		}
		for _, c := range clients {
			nativeTestWrite(t, c, []byte("ping"))
			if string(nativeTestRead(t, c, 4)) != "ping" {
				t.Fatal("TCP interrupted")
			}
		}
		return
	}
	c, e := net.DialTimeout("unix", path, 2*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(12 * time.Second))
	mode := os.Getenv("NELVI_P6_TEST_GUEST_MODE")
	if mode == "wrong-gid" {
		_, _ = c.Write([]byte{5, 1, 0})
		var b [1]byte
		if _, e = c.Read(b[:]); e == nil {
			t.Fatal("wrong peer accepted")
		}
		return
	}
	nativeTestHello(t, c)
	target := os.Getenv("NELVI_P6_TEST_GUEST_TARGET")
	nativeTestWrite(t, c, nativeTestDomain(target, 443))
	reply := nativeTestRead(t, c, 10)
	if mode == "denied" {
		if reply[1] != 2 {
			t.Fatal("target not denied")
		}
		return
	}
	if reply[1] != 0 {
		t.Fatal("scope connect failed", reply)
	}
	nativeTestWrite(t, c, []byte("ping"))
	if string(nativeTestRead(t, c, 4)) != "ping" {
		t.Fatal("relay failed")
	}
	if mode == "hold" {
		fmt.Println("P6_CONNECTED")
		var b [1]byte
		_, e = c.Read(b[:])
		if e == nil {
			t.Fatal("unexpected payload")
		}
		if ne, ok := e.(net.Error); ok && ne.Timeout() {
			t.Fatal("revocation timed out")
		}
	}
}

type gatewayFixture struct {
	dir, outer, binary string
	ctx                context.Context
	stop               context.CancelFunc
	guard              atomic.Bool
	dials              atomic.Int64
	evidence           chan NativeGatewayEvidence
}

func newGatewayFixture(t *testing.T) *gatewayFixture {
	t.Helper()
	if os.Geteuid() != 0 || os.Getegid() != 0 {
		t.Skip("requires root for actual mapped credential fixtures")
	}
	outer, e := os.MkdirTemp("", "np6-")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { os.RemoveAll(outer) })
	if e = os.Chmod(outer, 0755); e != nil {
		t.Fatal(e)
	}
	dir := filepath.Join(outer, "gateway")
	if e = os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	raw, e := os.ReadFile(os.Args[0])
	if e != nil {
		t.Fatal(e)
	}
	binary := filepath.Join(outer, "guest")
	if e = os.WriteFile(binary, raw, 0755); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	f := &gatewayFixture{dir: dir, outer: outer, binary: binary, ctx: ctx, stop: cancel, evidence: make(chan NativeGatewayEvidence, 16)}
	f.guard.Store(true)
	done := make(chan error, 1)
	go func() {
		done <- serveNativeGateway(ctx, dir, func(_ context.Context, s NativeGatewayScope) (*NativePublicEgress, error) {
			p := &NativePublicEgress{denied: s.Denied, resolver: &nativeTestResolver{answers: []netip.Addr{netip.MustParseAddr("1.1.1.1")}}, verify: func(context.Context) error {
				if !f.guard.Load() {
					return errors.New("guard failed")
				}
				return nil
			}}
			p.hostDial = func(_ context.Context, _ netip.AddrPort) (net.Conn, error) {
				f.dials.Add(1)
				a, b := net.Pipe()
				go func() {
					defer b.Close()
					buf := make([]byte, 128)
					for {
						n, e := b.Read(buf)
						if e != nil {
							return
						}
						if _, e = b.Write(buf[:n]); e != nil {
							return
						}
					}
				}()
				return a, nil
			}
			return p, nil
		}, func(e NativeGatewayEvidence) { f.evidence <- e })
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("gateway shutdown blocked")
		}
	})
	waitGateway(t, func() bool { _, e := gatewaySocketIdentity(filepath.Join(dir, gatewayControl), 0, 0); return e == nil })
	return f
}
func waitGateway(t *testing.T, check func() bool) {
	t.Helper()
	until := time.Now().Add(5 * time.Second)
	for time.Now().Before(until) {
		if check() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("gateway condition timeout")
}
func (f *gatewayFixture) open(t *testing.T, s NativeGatewayScope, authorize func(context.Context) error) *NativeGatewayLease {
	t.Helper()
	l, e := openNativeGatewayLease(f.ctx, f.dir, s, authorize)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(l.Close)
	return l
}
func (f *gatewayFixture) guest(t *testing.T, l *NativeGatewayLease, s NativeGatewayScope, mode, target string, gid uint32) *exec.Cmd {
	t.Helper()
	alias := filepath.Join(f.outer, fmt.Sprintf("guest-%d-%s.sock", s.MappedUID, mode))
	if e := os.Link(l.SocketPath(), alias); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { os.Remove(alias) })
	cmd := exec.Command(f.binary, "-test.run=^TestP6GatewayGuestHelper$", "-test.v")
	cmd.Env = append(os.Environ(), "NELVI_P6_TEST_GUEST_SOCKET="+alias, "NELVI_P6_TEST_GUEST_MODE="+mode, "NELVI_P6_TEST_GUEST_TARGET="+target)
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: s.MappedUID, Gid: gid, NoSetGroups: false}}
	return cmd
}
func runGatewayGuest(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("guest: %v %s", e, b)
	}
}
func holdGatewayGuest(t *testing.T, cmd *exec.Cmd) <-chan error {
	t.Helper()
	out, e := cmd.StdoutPipe()
	if e != nil {
		t.Fatal(e)
	}
	cmd.Stderr = cmd.Stdout
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		s := bufio.NewScanner(out)
		var log strings.Builder
		for s.Scan() {
			line := s.Text()
			log.WriteString(line + "\n")
			if line == "P6_CONNECTED" {
				close(ready)
			}
		}
		e := cmd.Wait()
		if e != nil {
			e = fmt.Errorf("%w: %s", e, log.String())
		}
		done <- e
	}()
	select {
	case <-ready:
	case e := <-done:
		t.Fatalf("guest before ready: %v", e)
	case <-time.After(5 * time.Second):
		t.Fatal("guest readiness timeout")
	}
	return done
}
func TestP6GatewayScopesRevocationAndGuardFailure(t *testing.T) {
	f := newGatewayFixture(t)
	a := gatewayTestScope("session", "session-aaaaaaaaaaaaaaaaaaaaaaaa", 131068)
	b := gatewayTestScope("install", "job-b", 196604)
	var allowed atomic.Bool
	allowed.Store(true)
	auth := func(context.Context) error {
		if !allowed.Load() {
			return errors.New("revoked")
		}
		return nil
	}
	l := f.open(t, a, auth)
	peer := f.open(t, b, func(context.Context) error { return nil })
	if _, e := openNativeGatewayLease(f.ctx, f.dir, a, auth); e == nil {
		t.Fatal("duplicate scope accepted")
	}
	duplicate := a
	duplicate.ID = "session-dddddddddddddddddddddddd"
	if _, e := openNativeGatewayLease(f.ctx, f.dir, duplicate, auth); e == nil {
		t.Fatal("duplicate mapping accepted")
	}
	runGatewayGuest(t, f.guest(t, l, a, "wrong-gid", "www.example.com", a.MappedGID+1))
	if f.dials.Load() != 0 {
		t.Fatal("wrong GID reached upstream")
	}
	runGatewayGuest(t, f.guest(t, peer, b, "denied", "other.example.com", b.MappedGID))
	if f.dials.Load() != 0 {
		t.Fatal("unapproved install target dialed")
	}
	runGatewayGuest(t, f.guest(t, peer, b, "allowed", "packages.example.com", b.MappedGID))
	if f.dials.Load() != 1 {
		t.Fatal("expected scoped install relay")
	}
	done := holdGatewayGuest(t, f.guest(t, l, a, "hold", "www.example.com", a.MappedGID))
	allowed.Store(false)
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("session stream survived revocation")
	}
	cleanup, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	if e := l.Revoke(cleanup); e != nil {
		t.Fatal(e)
	}
	runGatewayGuest(t, f.guest(t, peer, b, "allowed-after", "packages.example.com", b.MappedGID))
	peerDone := holdGatewayGuest(t, f.guest(t, peer, b, "hold", "packages.example.com", b.MappedGID))
	f.guard.Store(false)
	select {
	case e := <-peerDone:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stream survived guard failure")
	}
	waitGateway(t, func() bool { _, e := os.Lstat(peer.SocketPath()); return os.IsNotExist(e) })
	if _, e := openNativeGatewayLease(f.ctx, f.dir, a, func(context.Context) error { return nil }); e == nil {
		t.Fatal("unhealthy guard granted scope")
	}
	// Each granted scope emits exactly one bounded terminal decision record.
	// The failed guard preflight emits its own non-granted record.
	seen := map[string]NativeGatewayEvidence{}
	for i := 0; i < 3; i++ {
		select {
		case e := <-f.evidence:
			if e.ObservedAt.Before(e.StartedAt) || e.Reason == "" || !e.Final || e.ValidateFor(e.Kind, e.ID) != nil {
				t.Fatalf("invalid scope evidence: %+v", e)
			}
			if !e.Granted {
				if e.ID != a.ID || e.Reason != "P6_GATEWAY_POLICY_UNAVAILABLE" || e.Allowed != 0 {
					t.Fatalf("unexpected denied scope: %+v", e)
				}
				continue
			}
			if _, ok := seen[e.ID]; ok {
				t.Fatalf("duplicate scope record: %+v", e)
			}
			seen[e.ID] = e
		case <-time.After(5 * time.Second):
			t.Fatal("missing scope evidence")
		}
	}
	if e := seen[a.ID]; e.Allowed != 1 || e.PeerRejected != 1 || e.Reason != "P6_GATEWAY_AUTHORITY_LOST" {
		t.Fatalf("session evidence: %+v", e)
	}
	if e := seen[b.ID]; e.Allowed != 3 || e.TargetDenied != 1 || e.Reason != "P6_GATEWAY_GUARD_OR_SOCKET_LOST" {
		t.Fatalf("install evidence: %+v", e)
	}
	stored, err := readNativeGatewayEvidence(f.dir, b.Kind, b.ID)
	if err != nil || stored == nil || *stored != seen[b.ID] {
		t.Fatalf("missing durable terminal evidence: %+v %v", stored, err)
	}
}
func TestP6GatewayRequiresAuthorityAndDoesNotAdoptSocket(t *testing.T) {
	f := newGatewayFixture(t)
	s := gatewayTestScope("session", "session-cccccccccccccccccccccccc", 262140)
	if _, e := openNativeGatewayLease(f.ctx, f.dir, s, nil); e == nil {
		t.Fatal("missing authority accepted")
	}
	if _, e := openNativeGatewayLease(f.ctx, f.dir, s, func(context.Context) error { return errors.New("denied") }); e == nil {
		t.Fatal("denied authority accepted")
	}
	if e := os.WriteFile(s.socket(f.dir), []byte("foreign"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := openNativeGatewayLease(f.ctx, f.dir, s, func(context.Context) error { return nil }); e == nil {
		t.Fatal("adopted foreign path")
	}
	if b, e := os.ReadFile(s.socket(f.dir)); e != nil || string(b) != "foreign" {
		t.Fatal("foreign path modified")
	}
}

func TestP6PinnedAPKSource(t *testing.T) {
	f := newGatewayFixture(t)
	s := gatewayTestScope("install", "job-pinned", 0)
	l := f.open(t, s, func(context.Context) error { return nil })
	id := strings.Repeat("a", 64)
	for _, raw := range []string{"http://packages.example.com/a.apk", "https://other.example.com/a.apk", "https://packages.example.com:8443/a.apk", "https://user@packages.example.com/a.apk", "https://1.1.1.1/a.apk", "https://packages.example.com/a.apk?token=x"} {
		if _, e := l.NativeAPKBlobSource(map[string]string{id: raw}); e == nil {
			t.Fatal("bad source", raw)
		}
	}
	pinned := map[string]string{id: "https://packages.example.com/a.apk"}
	source, e := l.NativeAPKBlobSource(pinned)
	if e != nil {
		t.Fatal(e)
	}
	pinned[id] = "https://other.example.com/a.apk"
	ctx, cancel := context.WithTimeout(f.ctx, 2*time.Second)
	defer cancel()
	if r, e := source(ctx, strings.Repeat("b", 64)); e == nil {
		r.Close()
		t.Fatal("unknown digest fetched")
	}
	if r, e := source(f.ctx, id); e == nil {
		r.Close()
		t.Fatal("deadline omitted")
	}
	// The synthetic upstream echoes TLS handshake bytes, which cannot be
	// accepted as a verified HTTPS response. It still proves the SOCKS path is
	// reached without a direct dial or environment proxy.
	if r, e := source(ctx, id); e == nil {
		r.Close()
		t.Fatal("unverified TLS accepted")
	}
	if f.dials.Load() != 1 {
		t.Fatalf("pinned source did not use private gateway: %d", f.dials.Load())
	}
	l.Close()
	if r, e := source(ctx, id); e == nil {
		r.Close()
		t.Fatal("revoked source used")
	}
}
func TestP6GatewayExplicitRevokeVersusDisconnect(t *testing.T) {
	f := newGatewayFixture(t)
	for _, tc := range []struct {
		id, want string
		revoke   bool
	}{{"job-graceful", "P6_GATEWAY_SCOPE_ENDED", true}, {"job-disconnect", "P6_GATEWAY_CONTROL_LOST", false}} {
		s := gatewayTestScope("install", tc.id, 0)
		l := f.open(t, s, func(context.Context) error { return nil })
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if tc.revoke {
			if e := l.Revoke(ctx); e != nil {
				cancel()
				t.Fatal(e)
			}
		} else {
			l.Close()
		}
		select {
		case e := <-f.evidence:
			if e.Reason != tc.want || !e.Final || e.ValidateFor(s.Kind, s.ID) != nil {
				cancel()
				t.Fatal(e)
			}
		case <-ctx.Done():
			cancel()
			t.Fatal("missing terminal evidence")
		}
		cancel()
		if l.Check() == nil {
			t.Fatal("revoked lease still usable")
		}
	}
}

func TestNativeGatewayParallelTCPAndDNS(t *testing.T) {
	f := newGatewayFixture(t)
	s := gatewayTestScope("session", "session-bbbbbbbbbbbbbbbbbbbbbbbb", 131068)
	l := f.open(t, s, func(context.Context) error { return nil })
	runGatewayGuest(t, f.guest(t, l, s, "parallel", "www.example.com", s.MappedGID))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if e := l.Revoke(ctx); e != nil {
		t.Fatal(e)
	}
	select {
	case e := <-f.evidence:
		if e.Allowed != 174 || e.BudgetRejected != 0 || !e.Final {
			t.Fatalf("unexpected evidence: %+v", e)
		}
	case <-ctx.Done():
		t.Fatal("missing terminal evidence")
	}
}
