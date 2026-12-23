//go:build linux && nelvi_native_lab

// Root-only lab adapter to the existing Gateway lease and manager controls.
// This process lives inside the isolated lab Native Runtime, not the Native
// App Container. It has no network interface or Docker socket of its own.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"sync/atomic"
	"syscall"
	"time"

	"nelvi/internal/networkgateway"
)

type identity struct {
	ProviderID     string `json:"providerId"`
	SessionID      string `json:"sessionId"`
	OrganizationID string `json:"organizationId"`
	UserID         string `json:"userId"`
	AppID          string `json:"appId"`
	ArtifactSHA256 string `json:"artifactSha256"`
	RevisionSHA256 string `json:"revisionSha256"`
}
type networkEvidence struct {
	Epoch, Namespace     string
	MappedUID, MappedGID uint32
}
type socketEvidence struct{ Device, Inode uint64 }
type observation struct {
	Found           bool
	Identity        identity
	Network         *networkEvidence
	GatewaySocket   *socketEvidence
	GatewayAttached bool
	Status          struct {
		Phase                                          string
		ProcessStarted, GraphicsReady, CleanupComplete bool
	}
}
type request struct {
	Identity identity
	Denied   []netip.Prefix
}

var sessionPattern = regexp.MustCompile(`^session-[a-f0-9]{24}$`)
var organizationPattern = regexp.MustCompile(`^native-lab-[a-f0-9]{24}$`)
var hashPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
var namespacePattern = regexp.MustCompile(`^net:\[[0-9]+\]$`)

func (id identity) valid() bool {
	return sessionPattern.MatchString(id.SessionID) && organizationPattern.MatchString(id.OrganizationID) && id.ProviderID == "lab-"+id.OrganizationID && id.UserID == "lab-user-a" && id.AppID == "org.example.native-firefox" && hashPattern.MatchString(id.ArtifactSHA256) && hashPattern.MatchString(id.RevisionSHA256)
}
func action(ctx context.Context, id identity, name string) (observation, error) {
	var o observation
	raw, e := json.Marshal(struct {
		Action   string   `json:"action"`
		Identity identity `json:"identity"`
	}{name, id})
	if e != nil {
		return o, e
	}
	// Reuse the existing root-peer implementation (SO_PEERCRED and fixed paths).
	cmd := exec.CommandContext(ctx, "/usr/local/bin/nelvi-native-lab-peer", "post", "/_nelvi/runtime/v1/sessions/"+id.SessionID+"/actions", "application/json")
	cmd.Stdin = bytes.NewReader(raw)
	data, e := cmd.Output()
	if e != nil || len(data) > 1<<20 || json.Unmarshal(data, &o) != nil || !o.Found || o.Identity != id {
		return observation{}, errors.New("lab Gateway manager action failed: " + name)
	}
	return o, nil
}
func network(o observation) (networkEvidence, error) {
	if o.Network == nil || !o.Status.ProcessStarted || !o.Status.GraphicsReady || o.Status.CleanupComplete || o.Status.Phase != "graphics-ready" {
		return networkEvidence{}, errors.New("lab Gateway session not ready")
	}
	n := *o.Network
	if !hashPattern.MatchString(n.Epoch) || !namespacePattern.MatchString(n.Namespace) || n.MappedUID != n.MappedGID || n.MappedUID < 65536+65532 || n.MappedUID%65536 != 65532 || n.MappedUID == ^uint32(0) {
		return networkEvidence{}, errors.New("lab Gateway mapping invalid")
	}
	return n, nil
}
func socketMatches(path string, s *socketEvidence, uid uint32) bool {
	if s == nil || s.Inode == 0 {
		return false
	}
	st, e := os.Lstat(path)
	if e != nil || st.Mode()&os.ModeSocket == 0 || st.Mode().Perm() != 0600 {
		return false
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	return ok && sys.Uid == uid && sys.Gid == uid && uint64(sys.Dev) == s.Device && sys.Ino == s.Inode
}
func run(ctx context.Context, r request) error {
	if !r.Identity.valid() {
		return errors.New("lab Gateway identity invalid")
	}
	id := r.Identity
	check, cancel := context.WithTimeout(ctx, 5*time.Second)
	o, e := action(check, id, "native-gateway-network")
	cancel()
	if e != nil {
		return e
	}
	n, e := network(o)
	if e != nil {
		return e
	}
	if o.GatewaySocket != nil || o.GatewayAttached {
		return errors.New("lab Gateway already owned")
	}
	var pinned atomic.Pointer[socketEvidence]
	var attached atomic.Bool
	verify := func(ctx context.Context) error {
		o, e := action(ctx, id, "native-gateway-network")
		if e != nil {
			return e
		}
		current, e := network(o)
		if e != nil || current != n {
			return errors.New("lab Gateway session identity changed")
		}
		if p := pinned.Load(); p != nil && (o.GatewaySocket == nil || *o.GatewaySocket != *p) {
			return errors.New("lab Gateway socket identity changed")
		}
		if attached.Load() && !o.GatewayAttached {
			return errors.New("lab Gateway relay lost")
		}
		return ctx.Err()
	}
	lease, e := networkgateway.OpenNativeGatewayLease(ctx, networkgateway.NativeGatewayScope{Kind: "session", ID: id.SessionID, MappedUID: n.MappedUID, MappedGID: n.MappedGID, Denied: r.Denied}, verify)
	if e != nil {
		return e
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_ = lease.Revoke(cleanup)
		// Only detach a relay we actually attempted to attach. A rejected second
		// lease must never interfere with an existing valid connection.
		if pinned.Load() != nil {
			_, _ = action(cleanup, id, "native-gateway-detach")
		}
	}()
	check, cancel = context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	o, e = action(check, id, "native-gateway-network")
	if e != nil {
		return e
	}
	current, e := network(o)
	if e != nil || current != n || lease.Check() != nil || !socketMatches(lease.SocketPath(), o.GatewaySocket, n.MappedUID) {
		return errors.New("lab Gateway socket unverified")
	}
	pinned.Store(o.GatewaySocket)
	o, e = action(check, id, "native-gateway-attach")
	if e != nil {
		return e
	}
	if current, e = network(o); e != nil || current != n || !o.GatewayAttached || o.GatewaySocket == nil || *o.GatewaySocket != *pinned.Load() {
		return errors.New("lab Gateway relay unverified")
	}
	attached.Store(true)
	if e = verify(check); e != nil {
		return e
	}
	if e = lease.Check(); e != nil {
		return e
	}
	cancel()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-lease.Done():
		return errors.New("lab Gateway lease ended")
	}
}
func main() {
	if os.Geteuid() != 0 || os.Getegid() != 0 || len(os.Args) != 2 || len(os.Args[1]) > 65536 {
		fmt.Fprintln(os.Stderr, "invalid lab Gateway invocation")
		os.Exit(1)
	}
	var r request
	if json.Unmarshal([]byte(os.Args[1]), &r) != nil {
		fmt.Fprintln(os.Stderr, "invalid lab Gateway request")
		os.Exit(1)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if e := run(ctx, r); e != nil {
		if r.Identity.valid() {
			_ = os.WriteFile("/run/nelvi-lab-egress-"+r.Identity.SessionID+".log", []byte(e.Error()+"\n"), 0600)
		}
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
