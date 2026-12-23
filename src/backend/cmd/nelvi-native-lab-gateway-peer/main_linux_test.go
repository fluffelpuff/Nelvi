//go:build linux && nelvi_native_lab

package main

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestLabIdentityAndNetwork(t *testing.T) {
	owner := "native-lab-" + strings.Repeat("a", 24)
	id := identity{ProviderID: "lab-" + owner, SessionID: "session-" + strings.Repeat("b", 24), OrganizationID: owner, UserID: "lab-user-a", AppID: "org.example.native-firefox", ArtifactSHA256: strings.Repeat("c", 64), RevisionSHA256: strings.Repeat("d", 64)}
	if !id.valid() {
		t.Fatal("valid owner rejected")
	}
	for _, change := range []func(*identity){func(v *identity) { v.UserID = "other" }, func(v *identity) { v.ProviderID = "production" }, func(v *identity) { v.SessionID = "../bad" }, func(v *identity) { v.AppID = "other" }} {
		v := id
		change(&v)
		if v.valid() {
			t.Fatal("foreign identity accepted")
		}
	}
	obs := observation{Found: true, Identity: id, Network: &networkEvidence{Epoch: strings.Repeat("e", 64), Namespace: "net:[42]", MappedUID: 65536 + 65532, MappedGID: 65536 + 65532}}
	obs.Status.Phase = "graphics-ready"
	obs.Status.GraphicsReady = true
	obs.Status.ProcessStarted = true
	if _, err := network(obs); err != nil {
		t.Fatal(err)
	}
	obs.Network.MappedGID = 0
	if _, err := network(obs); err == nil {
		t.Fatal("invalid mapping accepted")
	}
}
func TestGatewaySocketIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scope.sock")
	l, e := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	if e = os.Chmod(path, 0600); e != nil {
		t.Fatal(e)
	}
	st, e := os.Lstat(path)
	if e != nil {
		t.Fatal(e)
	}
	s := st.Sys().(*syscall.Stat_t)
	proof := socketEvidence{Device: uint64(s.Dev), Inode: s.Ino}
	if !socketMatches(path, &proof, s.Uid) {
		t.Fatal("valid socket rejected")
	}
	proof.Inode++
	if socketMatches(path, &proof, s.Uid) {
		t.Fatal("foreign inode accepted")
	}
}
