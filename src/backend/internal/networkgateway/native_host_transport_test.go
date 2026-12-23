package networkgateway

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func TestNativeHostTransportNumericOnlyAndGuard(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux peer credentials required")
	}
	socket := filepath.Join(t.TempDir(), "host.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := os.Chmod(socket, 0660); err != nil {
		t.Fatal(err)
	}
	targets := make(chan string, 8)
	go func() {
		for {
			c, e := listener.Accept()
			if e != nil {
				return
			}
			go func() {
				defer c.Close()
				target, e := nativeSOCKSTarget(c)
				if e != nil {
					return
				}
				targets <- target
				if nativeSOCKSReply(c, 0) != nil {
					return
				}
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	var revoked atomic.Bool
	p, err := newHostBoundNativePublicEgress(netip.MustParseAddrPort("1.1.1.1:53"), []netip.Prefix{netip.MustParsePrefix("8.8.8.0/24")}, socket, func(context.Context) error {
		if revoked.Load() {
			return errors.New("guard revoked")
		}
		return nil
	}, uint32(os.Geteuid()))
	if err != nil {
		t.Fatal(err)
	}
	p.resolver = &nativeTestResolver{answers: []netip.Addr{netip.MustParseAddr("1.2.3.4")}}
	conn, err := p.DialTCP(context.Background(), "www.example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	select {
	case got := <-targets:
		if got != "1.2.3.4:443" {
			t.Fatal(got)
		}
	case <-time.After(time.Second):
		t.Fatal("no private dial")
	}
	conn.SetDeadline(time.Now().Add(time.Second))
	if _, err = conn.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	var reply [5]byte
	if _, err = io.ReadFull(conn, reply[:]); err != nil || string(reply[:]) != "hello" {
		t.Fatalf("relay %q %v", reply, err)
	}
	for _, target := range []string{"8.8.8.8:443", "127.0.0.1:80", "1.2.3.4:53"} {
		if c, e := p.DialTCP(context.Background(), target); e == nil || c != nil {
			t.Fatal("blocked target allowed", target)
		}
	}
	revoked.Store(true)
	if c, e := p.DialTCP(context.Background(), "1.2.3.4:443"); e == nil || c != nil {
		t.Fatal("revoked guard allowed")
	}
	select {
	case got := <-targets:
		t.Fatal("unexpected socket dial", got)
	default:
	}
}

func TestNativeHostDNSStreamAndFailClosed(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux peer credentials required")
	}
	socket := filepath.Join(t.TempDir(), "dns.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := os.Chmod(socket, 0660); err != nil {
		t.Fatal(err)
	}
	targets := make(chan string, 1)
	go func() {
		c, e := listener.Accept()
		if e != nil {
			return
		}
		defer c.Close()
		target, e := nativeSOCKSTarget(c)
		if e != nil {
			return
		}
		targets <- target
		_ = nativeSOCKSReply(c, 0)
		_, _ = io.Copy(io.Discard, c)
	}()
	dns := netip.MustParseAddrPort("1.1.1.1:53")
	denied := []netip.Prefix{netip.MustParsePrefix("8.8.8.0/24")}
	verify := func(context.Context) error { return nil }
	p, err := newHostBoundNativePublicEgress(dns, denied, socket, verify, uint32(os.Geteuid()))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := p.resolver.(*net.Resolver).Dial(context.Background(), "udp", "127.0.0.53:53")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, ok := conn.(net.PacketConn); ok {
		t.Fatal("DNS must use TCP framing")
	}
	select {
	case got := <-targets:
		if got != dns.String() {
			t.Fatal(got)
		}
	case <-time.After(time.Second):
		t.Fatal("no DNS dial")
	}
	for _, path := range []string{"relative.sock", "/tmp/../bad.sock"} {
		if _, e := newHostBoundNativePublicEgress(dns, denied, path, verify, uint32(os.Geteuid())); e == nil {
			t.Fatal("invalid socket accepted")
		}
	}
	if _, e := newHostBoundNativePublicEgress(dns, denied, socket, nil, uint32(os.Geteuid())); e == nil {
		t.Fatal("missing guard accepted")
	}
	listener.Close()
	if c, e := p.DialTCP(context.Background(), "1.2.3.4:443"); e == nil || c != nil {
		t.Fatal("fallback used after socket loss")
	}
}

func TestNativeHostSocketLeaseBlocksInvalidTargets(t *testing.T) {
	ctx := context.Background()
	dns := netip.MustParseAddrPort("1.1.1.1:53")
	denied := []netip.Prefix{netip.MustParsePrefix("8.8.8.0/24")}
	lease, err := NewNativeHostSocketLease(ctx, netip.MustParseAddr("10.253.253.2"), dns, denied)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	for _, target := range []string{"localhost:80", "www.example.com:443", "127.0.0.1:80", "8.8.8.8:443", "1.2.3.4:53", "1.2.3.4:22", "[::1]:443"} {
		if c, e := lease.dial(ctx, target); e == nil || c != nil {
			t.Fatal("invalid host target accepted", target)
		}
	}
}

func TestNativeHostSocketReplacementFailsClosed(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux peer credentials required")
	}
	socket := filepath.Join(t.TempDir(), "host.sock")
	original, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer original.Close()
	if err = os.Chmod(socket, 0660); err != nil {
		t.Fatal(err)
	}
	dns := netip.MustParseAddrPort("1.1.1.1:53")
	deny := []netip.Prefix{netip.MustParsePrefix("8.8.8.0/24")}
	p, err := newHostBoundNativePublicEgress(dns, deny, socket, func(context.Context) error { return nil }, uint32(os.Geteuid()))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(socket, socket+".old"); err != nil {
		t.Fatal(err)
	}
	original.SetUnlinkOnClose(false)
	replacement, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.Close()
	if err = os.Chmod(socket, 0660); err != nil {
		t.Fatal(err)
	}
	if c, err := p.DialTCP(context.Background(), "1.2.3.4:443"); err == nil || c != nil {
		t.Fatal("replacement socket accepted")
	}
	if p.VerifyHostSocket() == nil {
		t.Fatal("monitor accepted replaced socket")
	}
	if os.Geteuid() != 65532 {
		if _, err = NewHostBoundNativePublicEgress(dns, deny, socket, func(context.Context) error { return nil }); err == nil {
			t.Fatal("non-agent owner accepted")
		}
	}
	if err = os.Chmod(socket, 0666); err != nil {
		t.Fatal(err)
	}
	if _, err = newHostBoundNativePublicEgress(dns, deny, socket, func(context.Context) error { return nil }, uint32(os.Geteuid())); err == nil {
		t.Fatal("public socket accepted")
	}
}

func TestNativeHostPeerCredentialMismatch(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux peer credentials required")
	}
	socket := filepath.Join(t.TempDir(), "peer.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	c, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err = verifyNativeHostPeer(c, uint32(os.Geteuid()), uint32(os.Getegid())); err != nil {
		t.Fatal(err)
	}
	if err = verifyNativeHostPeer(c, uint32(os.Geteuid())+1, uint32(os.Getegid())); err == nil {
		t.Fatal("incorrect uid accepted")
	}
	if err = verifyNativeHostPeer(c, uint32(os.Geteuid()), uint32(os.Getegid())+1); err == nil {
		t.Fatal("incorrect gid accepted")
	}
}
