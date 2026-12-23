//go:build linux

package networkgateway

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// NativeGatewayDir is a dedicated managed transport directory, not an app
// filesystem. Only trusted system components may mount the directory itself.
// A guest may receive at most its individual socket, never the control socket.
const NativeGatewayDir = "/run/nelvi-native-gateway"
const gatewayControl = "control.sock"
const gatewayGrantLimit = 64 << 10
const gatewayRenew = time.Second
const gatewayExpiry = 4 * time.Second

// NativeGatewayScope is an ephemeral transport binding supplied by the trusted
// controller after canonical authorization. It is not a grant, job record or
// permission model. MappedUID/GID are independently attested by the manager;
// the gateway also checks actual Linux peer credentials for every stream.
// Install scopes use a root-only socket for trusted acquisition, not APK
// scripts. They are never exposed to an application or installation sandbox.
type NativeGatewayScope struct {
	Kind         string         `json:"kind"`
	ID           string         `json:"id"`
	MappedUID    uint32         `json:"mappedUid"`
	MappedGID    uint32         `json:"mappedGid"`
	Denied       []netip.Prefix `json:"denied"`
	Repositories []string       `json:"repositories,omitempty"`
}

// Validate checks the same scope contract used by the gateway listener.
func (s NativeGatewayScope) Validate() error { return s.validate() }

func (s NativeGatewayScope) validate() error {
	if s.MappedGID != s.MappedUID || len(s.Denied) == 0 || len(s.Denied) > 4096 {
		return errors.New("P6_GATEWAY_SCOPE_INVALID")
	}
	for _, p := range s.Denied {
		if !p.IsValid() || !p.Addr().Is4() || p != p.Masked() || p.Bits() == 0 {
			return errors.New("P6_GATEWAY_INVENTORY_INVALID")
		}
	}
	switch s.Kind {
	case "session":
		if s.MappedUID < 65536 || s.MappedUID == ^uint32(0) || !gatewaySessionID.MatchString(s.ID) || len(s.Repositories) != 0 {
			return errors.New("P6_GATEWAY_SESSION_INVALID")
		}
	case "install":
		if s.MappedUID != 0 || !gatewayJobID.MatchString(s.ID) || len(s.Repositories) == 0 || len(s.Repositories) > 64 {
			return errors.New("P6_GATEWAY_INSTALL_INVALID")
		}
		for _, h := range s.Repositories {
			if h != normalizeHost(h) || !nativeDNSName(h) {
				return errors.New("P6_GATEWAY_REPOSITORY_INVALID")
			}
		}
	default:
		return errors.New("P6_GATEWAY_SCOPE_INVALID")
	}
	return nil
}
func (s NativeGatewayScope) socket(dir string) string {
	hash := sha256.Sum256([]byte(s.Kind + "\x00" + s.ID))
	return filepath.Join(dir, "s-"+hex.EncodeToString(hash[:16])+".sock")
}
func (s NativeGatewayScope) allows(authority string) bool {
	if s.Kind == "session" {
		return true
	}
	h, p, e := net.SplitHostPort(authority)
	return e == nil && p == "443" && slices.Contains(s.Repositories, normalizeHost(h)) && nativeDNSName(normalizeHost(h))
}

type gatewayPolicyLoader func(context.Context, NativeGatewayScope) (*NativePublicEgress, error)

func gatewayPolicy(ctx context.Context, s NativeGatewayScope) (*NativePublicEgress, error) {
	dns, guardDenied, socket, verify, err := LoadManagedEgress(ctx)
	if err != nil {
		return nil, err
	}
	// Never replace the canonical guard inventory with a controller snapshot.
	denied := slices.Clone(guardDenied)
	for _, p := range s.Denied {
		if !slices.Contains(denied, p) {
			denied = append(denied, p)
		}
	}
	return NewHostBoundNativePublicEgress(dns, denied, socket, verify)
}

func gatewayDirIdentity(dir string) (os.FileInfo, error) {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return nil, errors.New("P6_GATEWAY_DIRECTORY_INVALID")
	}
	st, e := os.Lstat(dir)
	if e != nil || !st.IsDir() || st.Mode().Perm() != 0700 {
		return nil, errors.New("P6_GATEWAY_DIRECTORY_INVALID")
	}
	uid, gid, e := nativeHostSocketOwner(st)
	if e != nil || uid != 0 || gid != 0 {
		return nil, errors.New("P6_GATEWAY_DIRECTORY_OWNER")
	}
	return st, nil
}
func gatewaySocketIdentity(path string, uid, gid uint32) (os.FileInfo, error) {
	st, e := os.Lstat(path)
	if e != nil || st.Mode()&os.ModeSocket == 0 || st.Mode().Perm() != 0600 {
		return nil, errors.New("P6_GATEWAY_SOCKET_INVALID")
	}
	u, g, e := nativeHostSocketOwner(st)
	if e != nil || u != uid || g != gid {
		return nil, errors.New("P6_GATEWAY_SOCKET_OWNER")
	}
	return st, nil
}
func sameGatewaySocket(path string, initial os.FileInfo, uid, gid uint32) bool {
	current, e := gatewaySocketIdentity(path, uid, gid)
	return e == nil && os.SameFile(initial, current)
}

// No pre-existing path is adopted or removed. The root-owned 0700 directory
// is private to infrastructure; an individual guest socket is passed by a pinned descriptor
// separately. Cleanup is confined to the inode created by this listener.
func gatewayListen(path string, uid, gid uint32) (*net.UnixListener, os.FileInfo, error) {
	l, e := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if e != nil {
		return nil, nil, e
	}
	l.SetUnlinkOnClose(false)
	original, e := os.Lstat(path)
	if e != nil {
		l.Close()
		return nil, nil, e
	}
	fail := func(err error) (*net.UnixListener, os.FileInfo, error) {
		l.Close()
		if cur, er := os.Lstat(path); er == nil && os.SameFile(cur, original) {
			_ = os.Remove(path)
		}
		return nil, nil, err
	}
	if e = os.Chmod(path, 0600); e != nil {
		return fail(e)
	}
	if e = os.Chown(path, int(uid), int(gid)); e != nil {
		return fail(e)
	}
	st, e := gatewaySocketIdentity(path, uid, gid)
	if e != nil || !os.SameFile(st, original) {
		return fail(errors.New("P6_GATEWAY_SOCKET_CHANGED"))
	}
	return l, st, nil
}
func gatewayClose(l *net.UnixListener, path string, st os.FileInfo, uid, gid uint32) {
	_ = l.Close()
	if sameGatewaySocket(path, st, uid, gid) {
		_ = os.Remove(path)
	}
}

// ServeNativeGateway runs the dedicated gateway's Unix-only data/control plane.
// No IP socket or Docker exec is used for ingress. The existing numeric
// egress guard is the only egress path; a missing guard never enables a lease.
func ServeNativeGateway(ctx context.Context, report func(NativeGatewayEvidence)) error {
	return serveNativeGateway(ctx, NativeGatewayDir, gatewayPolicy, report)
}
func serveNativeGateway(ctx context.Context, dir string, load gatewayPolicyLoader, report func(NativeGatewayEvidence)) error {
	if ctx == nil || ctx.Err() != nil || load == nil || report == nil {
		return errors.New("P6_GATEWAY_UNAVAILABLE")
	}
	initial, e := gatewayDirIdentity(dir)
	if e != nil {
		return e
	}
	path := filepath.Join(dir, gatewayControl)
	if existing, err := os.Lstat(path); err == nil {
		st, err := gatewaySocketIdentity(path, 0, 0)
		if err != nil || !os.SameFile(existing, st) {
			return errors.New("P6_GATEWAY_CONTROL_SOCKET_UNSAFE")
		}
		peer, dialErr := net.DialTimeout("unix", path, time.Second)
		if peer != nil {
			_ = peer.Close()
		}
		if !errors.Is(dialErr, syscall.ECONNREFUSED) || !sameGatewaySocket(path, st, 0, 0) {
			return errors.New("P6_GATEWAY_CONTROL_SOCKET_BUSY")
		}
		if err = os.Remove(path); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	l, st, e := gatewayListen(path, 0, 0)
	if e != nil {
		return e
	}
	defer gatewayClose(l, path, st, 0, 0)
	store, e := openGatewayEvidenceStore(dir)
	if e != nil {
		return e
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	// Active transport claims only; no persisted authorization or session store.
	var mu sync.Mutex
	claims := map[string]uint32{}
	claim := func(s NativeGatewayScope) bool {
		mu.Lock()
		defer mu.Unlock()
		key := s.socket(dir)
		if _, ok := claims[key]; ok {
			return false
		}
		for _, uid := range claims {
			if s.Kind == "session" && uid == s.MappedUID {
				return false
			}
		}
		claims[key] = s.MappedUID
		return true
	}
	release := func(s NativeGatewayScope) { mu.Lock(); delete(claims, s.socket(dir)); mu.Unlock() }
	// Loss or replacement of the control directory/socket revokes every scope.
	wg.Add(1)
	go func() {
		defer wg.Done()
		tick := time.NewTicker(gatewayRenew)
		defer tick.Stop()
		lastPrune := time.Now()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				cur, err := gatewayDirIdentity(dir)
				if err != nil || !os.SameFile(initial, cur) || !sameGatewaySocket(path, st, 0, 0) {
					cancel()
					return
				}
				if time.Since(lastPrune) >= time.Minute {
					if store.pruneRetained(time.Now().UTC()) != nil {
						cancel()
						return
					}
					lastPrune = time.Now()
				}
			}
		}
	}()
	for {
		c, err := l.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if verifyNativeHostPeer(c, 0, 0) != nil {
			c.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			serveGatewayScope(ctx, c, dir, load, claim, release, report, store)
		}()
	}
}
func readGatewayScope(r *bufio.Reader) (NativeGatewayScope, error) {
	var s NativeGatewayScope
	line, e := r.ReadSlice('\n')
	if e != nil {
		return s, errors.New("P6_GATEWAY_SCOPE_FRAME_INVALID")
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if e = dec.Decode(&s); e != nil {
		return s, e
	}
	if dec.Decode(new(any)) != io.EOF {
		return s, errors.New("P6_GATEWAY_SCOPE_TRAILING_DATA")
	}
	return s, s.validate()
}

func serveGatewayScope(parent context.Context, c *net.UnixConn, dir string, load gatewayPolicyLoader, claim func(NativeGatewayScope) bool, release func(NativeGatewayScope), report func(NativeGatewayEvidence), store *gatewayEvidenceStore) {
	defer c.Close()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	_ = c.SetDeadline(time.Now().Add(gatewayExpiry))
	r := bufio.NewReaderSize(c, gatewayGrantLimit)
	s, e := readGatewayScope(r)
	if e != nil || !claim(s) {
		_ = nativeWrite(c, []byte{'N'})
		return
	}
	defer release(s)
	evidence := NativeGatewayEvidence{Kind: s.Kind, ID: s.ID, StartedAt: time.Now().UTC(), Reason: "P6_GATEWAY_SCOPE_CHECKPOINT"}
	evidence.ObservedAt = evidence.StartedAt
	if e = store.begin(evidence); e != nil {
		evidence.Final = true
		evidence.Reason = "P10_GATEWAY_EVIDENCE_UNAVAILABLE"
		report(evidence)
		_ = nativeWrite(c, []byte{'V'})
		return
	}
	var allowed, targetDenied, policyFailed, peerRejected, streamFailed atomic.Uint64
	var reason atomic.Pointer[string]
	finish := func(code string) { reason.CompareAndSwap(nil, &code) }
	path := s.socket(dir)
	var listener *net.UnixListener
	var socketIdentity os.FileInfo
	checkpoint := func() NativeGatewayEvidence {
		x := evidence
		x.ObservedAt = time.Now().UTC()
		x.Allowed, x.TargetDenied, x.PolicyFailed = allowed.Load(), targetDenied.Load(), policyFailed.Load()
		x.PeerRejected, x.StreamFailed = peerRejected.Load(), streamFailed.Load()
		return x
	}
	// This defer runs after the accepted stream goroutines have drained.
	// Persist terminal evidence before removing the owned socket.
	defer func() {
		evidence = checkpoint()
		evidence.Final = true
		if v := reason.Load(); v != nil {
			evidence.Reason = *v
		} else {
			evidence.Reason = "P6_GATEWAY_CONTROL_LOST"
		}
		if err := store.update(evidence); err != nil {
			evidence.Reason = "P10_GATEWAY_EVIDENCE_UNAVAILABLE"
		}
		if listener != nil {
			gatewayClose(listener, path, socketIdentity, s.MappedUID, s.MappedGID)
		}
		report(evidence)
	}()
	policy, e := load(ctx, s)
	if e != nil || policy == nil || policy.hostDial == nil || policy.verify == nil || policy.verifyCurrent(ctx) != nil {
		finish("P6_GATEWAY_POLICY_UNAVAILABLE")
		_ = nativeWrite(c, []byte{'P'})
		return
	}
	l, st, e := gatewayListen(path, s.MappedUID, s.MappedGID)
	if e != nil {
		finish("P6_GATEWAY_SOCKET_UNAVAILABLE")
		_ = nativeWrite(c, []byte{'S'})
		return
	}
	listener, socketIdentity = l, st
	lease := newNativeEgressLease(ctx, func(call context.Context, target string) (net.Conn, error) {
		if !s.allows(target) {
			targetDenied.Add(1)
			return nil, errors.New("P6_GATEWAY_TARGET_OR_SCOPE_DENIED")
		}
		if !sameGatewaySocket(path, st, s.MappedUID, s.MappedGID) {
			policyFailed.Add(1)
			return nil, errors.New("P6_GATEWAY_TARGET_OR_SCOPE_DENIED")
		}
		conn, err := policy.DialTCP(call, target)
		if err != nil {
			switch ErrorCode(err) {
			case "NETWORK_NATIVE_TARGET_BLOCKED", "NETWORK_PRIVATE_TARGET_BLOCKED":
				targetDenied.Add(1)
			default:
				policyFailed.Add(1)
			}
		} else {
			allowed.Add(1)
		}
		return conn, err
	})
	if s.Kind == "session" {
		lease.resolve = func(call context.Context, host string) (netip.Addr, error) {
			if !sameGatewaySocket(path, st, s.MappedUID, s.MappedGID) || policy.verifyCurrent(call) != nil {
				policyFailed.Add(1)
				return netip.Addr{}, errors.New("P6_GATEWAY_DNS_SCOPE_DENIED")
			}
			addresses, _, err := policy.resolveTCP(call, net.JoinHostPort(host, "443"))
			if err != nil {
				switch ErrorCode(err) {
				case "NETWORK_NATIVE_TARGET_BLOCKED", "NETWORK_PRIVATE_TARGET_BLOCKED":
					targetDenied.Add(1)
				default:
					policyFailed.Add(1)
				}
				return netip.Addr{}, err
			}
			if len(addresses) == 0 || policy.verifyCurrent(call) != nil || !sameGatewaySocket(path, st, s.MappedUID, s.MappedGID) {
				policyFailed.Add(1)
				return netip.Addr{}, errors.New("P6_GATEWAY_DNS_SCOPE_DENIED")
			}
			allowed.Add(1)
			return addresses[0], nil
		}
	}
	defer lease.Close()
	closeListener := context.AfterFunc(ctx, func() { l.Close() })
	defer closeListener()
	if nativeWrite(c, []byte{'A'}) != nil {
		finish("P6_GATEWAY_ACK_FAILED")
		return
	}
	evidence.Granted = true
	if e = store.update(checkpoint()); e != nil {
		finish("P10_GATEWAY_EVIDENCE_UNAVAILABLE")
		return
	}
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	// No renewals means fail closed, including controller crash or revocation.
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer cancel()
		for {
			if c.SetReadDeadline(time.Now().Add(gatewayExpiry)) != nil {
				finish("P6_GATEWAY_CONTROL_LOST")
				return
			}
			b, err := r.ReadByte()
			if err == nil {
				switch b {
				case 'E':
					finish("P6_GATEWAY_SCOPE_ENDED")
					return
				case 'D':
					finish("P6_GATEWAY_AUTHORITY_LOST")
					return
				case 'I':
					finish("P6_GATEWAY_GUARD_OR_SOCKET_LOST")
					return
				}
			}
			if err != nil || b != 'R' {
				if ctx.Err() == nil {
					finish("P6_GATEWAY_CONTROL_LOST")
				}
				return
			}
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer cancel()
		tick := time.NewTicker(gatewayRenew)
		defer tick.Stop()
		lastCheckpoint := time.Now()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				check, done := context.WithTimeout(ctx, gatewayRenew)
				err := policy.verifyCurrent(check)
				done()
				if err != nil || !sameGatewaySocket(path, st, s.MappedUID, s.MappedGID) {
					if ctx.Err() == nil {
						finish("P6_GATEWAY_GUARD_OR_SOCKET_LOST")
					}
					return
				}
				if time.Since(lastCheckpoint) >= 10*time.Second {
					if err := store.update(checkpoint()); err != nil {
						finish("P10_GATEWAY_EVIDENCE_UNAVAILABLE")
						return
					}
					lastCheckpoint = time.Now()
				}
			}
		}
	}()
	// DNS and TCP streams share authorization, not a connection quota.
	for {
		stream, err := l.AcceptUnix()
		if err != nil {
			if ctx.Err() == nil {
				finish("P6_GATEWAY_LISTENER_LOST")
			}
			return
		}
		if verifyNativeHostPeer(stream, s.MappedUID, s.MappedGID) != nil {
			peerRejected.Add(1)
			stream.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := lease.ServeSOCKS(stream); err != nil && ctx.Err() == nil {
				streamFailed.Add(1)
			}
		}()
	}
}

// NativeGatewayLease is the controller-side lifetime handle. Canceling it
// revokes the remote scope; it is never handed to app code.
type NativeGatewayLease struct {
	path       string
	scope      NativeGatewayScope
	identity   os.FileInfo
	ctx        context.Context
	cancel     context.CancelFunc
	done       chan struct{}
	revoke     chan struct{}
	revokeOnce sync.Once
	loss       atomic.Pointer[string]
}

func (l *NativeGatewayLease) Close() {
	if l != nil && l.cancel != nil && l.done != nil {
		l.cancel()
		<-l.done
	}
}
func (l *NativeGatewayLease) Done() <-chan struct{} { return l.done }
func (l *NativeGatewayLease) SocketPath() string    { return l.path }

// Check verifies the still-live local control handle and pinned endpoint.
// It is not a substitute for the authoritative admission or manager identity.
func (l *NativeGatewayLease) Check() error {
	if l != nil {
		if code := l.loss.Load(); code != nil {
			return errors.New(*code)
		}
	}
	if l == nil || l.ctx == nil || l.identity == nil {
		return errors.New("P6_GATEWAY_LEASE_LOST")
	}
	if l.ctx.Err() != nil {
		return errors.New("P6_GATEWAY_CONTROL_LOST")
	}
	if !sameGatewaySocket(l.path, l.identity, l.scope.MappedUID, l.scope.MappedGID) {
		return errors.New("P6_GATEWAY_GUARD_OR_SOCKET_LOST")
	}
	return nil
}

// Revoke waits for the gateway's owned socket to disappear. The gateway
// closes all streams before removing it. Never remove the socket from the
// controller, nor regard a replacement inode as confirmed cleanup.
func (l *NativeGatewayLease) Revoke(ctx context.Context) error {
	if l == nil || ctx == nil || l.cancel == nil || l.done == nil || l.identity == nil {
		return errors.New("P6_GATEWAY_LEASE_LOST")
	}
	if l.revoke == nil {
		l.cancel()
	} else {
		l.revokeOnce.Do(func() { close(l.revoke) })
	}
	select {
	case <-ctx.Done():
		l.cancel()
		return ctx.Err()
	case <-l.done:
	}
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, e := os.Lstat(l.path); os.IsNotExist(e) {
			return nil
		} else if e != nil || !sameGatewaySocket(l.path, l.identity, l.scope.MappedUID, l.scope.MappedGID) {
			return errors.New("P6_GATEWAY_CLEANUP_UNVERIFIED")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

// OpenNativeGatewayLease requires a live canonical authorization + mapping
// verifier. It must check the exact immutable binding every time, including
// maintenance/revocation. No caller-supplied boolean enables this path.
func OpenNativeGatewayLease(ctx context.Context, s NativeGatewayScope, authorize func(context.Context) error) (*NativeGatewayLease, error) {
	return openNativeGatewayLease(ctx, NativeGatewayDir, s, authorize)
}
func openNativeGatewayLease(parent context.Context, dir string, s NativeGatewayScope, authorize func(context.Context) error) (*NativeGatewayLease, error) {
	if parent == nil || parent.Err() != nil || authorize == nil || s.validate() != nil {
		return nil, errors.New("P6_GATEWAY_AUTHORITY_REQUIRED")
	}
	s.Denied = slices.Clone(s.Denied)
	s.Repositories = slices.Clone(s.Repositories)
	dirID, e := gatewayDirIdentity(dir)
	if e != nil {
		return nil, e
	}
	control := filepath.Join(dir, gatewayControl)
	initial, e := gatewaySocketIdentity(control, 0, 0)
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	success := false
	defer func() {
		if !success {
			cancel()
		}
	}()
	verify := func() error {
		check, done := context.WithTimeout(ctx, 2*time.Second)
		defer done()
		if err := authorize(check); err != nil {
			return fmt.Errorf("P6_GATEWAY_AUTHORITY_LOST: %w", err)
		}
		if check.Err() != nil {
			return check.Err()
		}
		d, err := gatewayDirIdentity(dir)
		if err != nil || !os.SameFile(dirID, d) || !sameGatewaySocket(control, initial, 0, 0) {
			return errors.New("P6_GATEWAY_IDENTITY_CHANGED")
		}
		return nil
	}
	if e = verify(); e != nil {
		return nil, e
	}
	d := net.Dialer{Timeout: gatewayRenew}
	conn, e := d.DialContext(ctx, "unix", control)
	if e != nil {
		return nil, errors.New("P6_GATEWAY_CONNECT_FAILED")
	}
	defer func() {
		if !success {
			conn.Close()
		}
	}()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer func() {
		if !success {
			stop()
		}
	}()
	if verifyNativeHostPeer(conn, 0, 0) != nil || !sameGatewaySocket(control, initial, 0, 0) {
		return nil, errors.New("P6_GATEWAY_PEER_INVALID")
	}
	raw, e := json.Marshal(s)
	if e != nil || len(raw) >= gatewayGrantLimit-1 {
		return nil, errors.New("P6_GATEWAY_SCOPE_FRAME_INVALID")
	}
	_ = conn.SetDeadline(time.Now().Add(gatewayExpiry))
	if e = nativeWrite(conn, append(raw, '\n')); e != nil {
		return nil, e
	}
	var ack [1]byte
	if _, e = io.ReadFull(conn, ack[:]); e != nil {
		return nil, errors.New("P6_GATEWAY_CONTROL_LOST")
	}
	switch ack[0] {
	case 'A':
	case 'P':
		return nil, errors.New("P6_GATEWAY_POLICY_UNAVAILABLE")
	case 'S':
		return nil, errors.New("P6_GATEWAY_SOCKET_UNAVAILABLE")
	case 'V':
		return nil, errors.New("P10_GATEWAY_EVIDENCE_UNAVAILABLE")
	default:
		return nil, errors.New("P6_GATEWAY_SCOPE_DENIED")
	}
	path := s.socket(dir)
	socket, e := gatewaySocketIdentity(path, s.MappedUID, s.MappedGID)
	if e != nil {
		return nil, e
	}
	if e = verify(); e != nil {
		return nil, e
	}
	l := &NativeGatewayLease{path: path, scope: s, identity: socket, ctx: ctx, cancel: cancel, done: make(chan struct{}), revoke: make(chan struct{})}
	success = true
	go func() {
		defer close(l.done)
		defer cancel()
		defer conn.Close()
		defer stop()
		tick := time.NewTicker(gatewayRenew)
		defer tick.Stop()
		send := func(b byte) error {
			if e := conn.SetWriteDeadline(time.Now().Add(gatewayRenew)); e != nil {
				return e
			}
			return nativeWrite(conn, []byte{b})
		}
		lose := func(code string, b byte) { l.loss.CompareAndSwap(nil, &code); _ = send(b) }
		for {
			select {
			case <-ctx.Done():
				return
			case <-l.revoke:
				if send('E') != nil {
					code := "P6_GATEWAY_CONTROL_LOST"
					l.loss.CompareAndSwap(nil, &code)
				}
				return
			case <-tick.C:
				if err := verify(); err != nil {
					if err.Error() == "P6_GATEWAY_IDENTITY_CHANGED" || strings.Contains(err.Error(), "P6_GATEWAY_GUARD_OR_SOCKET_LOST") {
						lose("P6_GATEWAY_GUARD_OR_SOCKET_LOST", 'I')
					} else {
						lose("P6_GATEWAY_AUTHORITY_LOST", 'D')
					}
					return
				}
				if !sameGatewaySocket(path, socket, s.MappedUID, s.MappedGID) {
					lose("P6_GATEWAY_GUARD_OR_SOCKET_LOST", 'I')
					return
				}
				if send('R') != nil {
					code := "P6_GATEWAY_CONTROL_LOST"
					l.loss.CompareAndSwap(nil, &code)
					return
				}
			}
		}
	}()
	return l, nil
}

// NativeGatewayReady verifies the existing private control endpoint without
// creating a scope or granting network access.
func NativeGatewayReady(ctx context.Context) error {
	dir, e := gatewayDirIdentity(NativeGatewayDir)
	if e != nil {
		return e
	}
	path := filepath.Join(NativeGatewayDir, gatewayControl)
	st, e := gatewaySocketIdentity(path, 0, 0)
	if e != nil {
		return e
	}
	d := net.Dialer{Timeout: gatewayRenew}
	conn, e := d.DialContext(ctx, "unix", path)
	if e != nil {
		return e
	}
	defer conn.Close()
	now, e := gatewayDirIdentity(NativeGatewayDir)
	if e != nil || !os.SameFile(dir, now) || !sameGatewaySocket(path, st, 0, 0) || verifyNativeHostPeer(conn, 0, 0) != nil {
		return errors.New("P6_GATEWAY_IDENTITY_CHANGED")
	}
	return ctx.Err()
}
