package networkgateway

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
)

type nativeTestResolver struct {
	answers       []netip.Addr
	calls         int
	name, network string
	err           error
}

func (r *nativeTestResolver) LookupNetIP(_ context.Context, network, name string) ([]netip.Addr, error) {
	r.calls++
	r.name = name
	r.network = network
	return r.answers, r.err
}
func TestNativeEgressDestinationPolicy(t *testing.T) {
	r := &nativeTestResolver{}
	p := &NativePublicEgress{resolver: r, denied: []netip.Prefix{netip.MustParsePrefix("8.8.8.0/24")}}
	for _, target := range []string{"127.0.0.1:80", "10.0.0.1:443", "172.16.0.1:443", "192.168.1.1:443", "169.254.169.254:80", "100.64.0.1:443", "198.18.0.1:443", "192.0.0.9:443", "192.0.2.1:443", "198.51.100.1:443", "203.0.113.1:443", "240.0.0.1:443", "224.0.0.1:443", "8.8.8.8:443", "[::ffff:1.1.1.1]:443", "[2606:4700:4700::1111]:443", "[fe80::1%eth0]:443", "localhost:80", "core:443", "host.docker.internal:443", "foo.local:443", "x.home.arpa:443", "127.1:443", "2130706433:443", "0x7f000001:443", "x..com:443", "a.com:0443", "a.com:22", "a.com:53", "a.com:0", "a.com:65536", "user@a.com:443", " a.com:443"} {
		if _, _, err := p.resolveTCP(context.Background(), target); err == nil {
			t.Errorf("allowed %q", target)
		}
	}
	if r.calls != 0 {
		t.Fatalf("blocked targets resolved: %d", r.calls)
	}
	addresses, port, err := p.resolveTCP(context.Background(), "1.1.1.1:443")
	if err != nil || port != "443" || len(addresses) != 1 || addresses[0].String() != "1.1.1.1" {
		t.Fatalf("public literal: %v %s %v", addresses, port, err)
	}
}
func TestNativeEgressDNSAllAnswersAndAbsoluteName(t *testing.T) {
	r := &nativeTestResolver{answers: []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("10.1.2.3")}}
	p := &NativePublicEgress{resolver: r, denied: []netip.Prefix{netip.MustParsePrefix("8.8.8.0/24")}}
	if _, _, err := p.resolveTCP(context.Background(), "WWW.Example.COM:443"); ErrorCode(err) != "NETWORK_PRIVATE_TARGET_BLOCKED" {
		t.Fatalf("mixed result: %v", err)
	}
	if r.calls != 1 || r.name != "www.example.com." || r.network != "ip4" {
		t.Fatalf("unexpected DNS query: %+v", r)
	}
	r.answers = []netip.Addr{netip.MustParseAddr("1.1.1.1")}
	a, _, err := p.resolveTCP(context.Background(), "www.example.com:443")
	if err != nil || len(a) != 1 || a[0] != r.answers[0] {
		t.Fatalf("public DNS: %v %v", a, err)
	}
	r.answers = []netip.Addr{netip.MustParseAddr("8.8.8.8")}
	if _, _, err = p.resolveTCP(context.Background(), "www.example.com:443"); ErrorCode(err) != "NETWORK_PRIVATE_TARGET_BLOCKED" {
		t.Fatalf("rebound to denied address: %v", err)
	}
	r.err = errors.New("lookup failed")
	if _, _, err = p.resolveTCP(context.Background(), "www.example.com:443"); ErrorCode(err) != "NETWORK_DNS_FAILED" {
		t.Fatalf("DNS error: %v", err)
	}
}
func TestNativeEgressRequiresTrustedConfiguration(t *testing.T) {
	deny := []netip.Prefix{netip.MustParsePrefix("8.8.8.0/24")}
	for _, dns := range []string{"127.0.0.1:53", "8.8.8.8:53", "100.64.0.1:53", "1.1.1.1:443", "[::1]:53"} {
		if _, err := NewNativePublicEgress(netip.MustParseAddrPort(dns), deny); err == nil {
			t.Errorf("accepted resolver %s", dns)
		}
	}
	if _, err := NewNativePublicEgress(netip.MustParseAddrPort("1.1.1.1:53"), nil); err == nil {
		t.Fatal("missing inventory accepted")
	}
	p, err := NewNativePublicEgress(netip.MustParseAddrPort("1.1.1.1:53"), deny)
	if err != nil {
		t.Fatal(err)
	}
	deny[0] = netip.MustParsePrefix("9.9.9.0/24")
	if _, _, err = p.resolveTCP(context.Background(), "8.8.8.8:443"); err == nil {
		t.Fatal("mutable inventory")
	}
	var disabled *NativePublicEgress
	if _, err = disabled.DialTCP(context.Background(), "1.1.1.1:443"); err == nil {
		t.Fatal("disabled policy dialed")
	}
}

func TestNativeGuardStopsBeforeDNSAndAfterResolution(t *testing.T) {
	deny := []netip.Prefix{netip.MustParsePrefix("8.8.8.0/24")}
	dns := netip.MustParseAddrPort("1.1.1.1:53")
	if _, err := NewGuardedNativePublicEgress(dns, deny, nil); err == nil {
		t.Fatal("missing guard accepted")
	}
	for _, failAt := range []int{1, 2} {
		count := 0
		p, err := NewGuardedNativePublicEgress(dns, deny, func(context.Context) error {
			count++
			if count >= failAt {
				return errors.New("inventory changed")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		r := &nativeTestResolver{answers: []netip.Addr{netip.MustParseAddr("1.1.1.1")}}
		p.resolver = r
		if conn, err := p.DialTCP(context.Background(), "www.example.com:443"); ErrorCode(err) != "NETWORK_NATIVE_INVENTORY_REQUIRED" || conn != nil {
			t.Fatalf("guard %d: %v", failAt, err)
		}
		if r.calls != failAt-1 {
			t.Fatalf("unexpected DNS calls %d", r.calls)
		}
	}
}

func TestNativeHostBoundaryRequiredBeforeSocket(t *testing.T) {
	p, err := NewGuardedNativePublicEgress(netip.MustParseAddrPort("1.1.1.1:53"), []netip.Prefix{netip.MustParsePrefix("8.8.8.8/32")}, func(context.Context) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if conn, err := p.DialTCP(context.Background(), "1.1.1.1:443"); conn != nil || ErrorCode(err) != "NETWORK_NATIVE_HOST_GUARD_REQUIRED" {
		t.Fatalf("unguarded TCP: %v %v", conn, err)
	}
	resolver, ok := p.resolver.(*net.Resolver)
	if !ok {
		t.Fatal("missing numeric resolver")
	}
	for _, network := range []string{"udp4", "tcp4"} {
		if conn, err := resolver.Dial(context.Background(), network, "1.1.1.1:53"); conn != nil || ErrorCode(err) != "NETWORK_NATIVE_HOST_GUARD_REQUIRED" {
			t.Fatalf("unguarded DNS %s: %v %v", network, conn, err)
		}
	}
}
