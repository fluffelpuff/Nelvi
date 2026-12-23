package networkgateway

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"time"
)

// NativePublicEgress is the destination policy for a future controller-owned
// native transport. It is not a network sandbox or an authorization layer.
// A trusted caller must establish the isolated transport, supply a complete
// deny inventory (including public-facing infrastructure) and enforce leases.
// No native container is connected to this policy in this DEV workstand.
type NativePublicEgress struct {
	resolver         Resolver
	denied           []netip.Prefix
	verify           func(context.Context) error
	hostDial         func(context.Context, netip.AddrPort) (net.Conn, error)
	hostSocketVerify func() error
}

// Conservative IPv4-only policy. IPv6, including NAT64 and transition
// addresses, is not supported until the topology can enforce it end-to-end.
var nativeSpecialIPv4 = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("224.0.0.0/3"),
}

func nativePublicIPv4(addr netip.Addr, denied []netip.Prefix) bool {
	// Do not unmap IPv4-mapped IPv6: only native IPv4 is supported.
	if !addr.Is4() || blockedAddr(addr) {
		return false
	}
	for _, prefix := range nativeSpecialIPv4 {
		if prefix.Contains(addr) {
			return false
		}
	}
	for _, prefix := range denied {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

// NewNativePublicEgress uses a controller-selected numeric DNS endpoint,
// never app input, Docker's embedded resolver or the default resolver's dial
// path. The endpoint must itself satisfy the public destination policy.
// A nonempty inventory is required but its completeness cannot be proven here.
func NewNativePublicEgress(dns netip.AddrPort, denied []netip.Prefix) (*NativePublicEgress, error) {
	if len(denied) == 0 || len(denied) > 4096 {
		return nil, fail("NETWORK_NATIVE_INVENTORY_REQUIRED", "native deny inventory required", false, nil)
	}
	copyDenied := append([]netip.Prefix(nil), denied...)
	for _, prefix := range copyDenied {
		if !prefix.IsValid() || !prefix.Addr().Is4() || prefix != prefix.Masked() {
			return nil, fail("NETWORK_NATIVE_INVENTORY_REQUIRED", "invalid native deny inventory", false, nil)
		}
	}
	if dns.Port() != 53 || !nativePublicIPv4(dns.Addr(), copyDenied) {
		return nil, fail("NETWORK_NATIVE_DNS_BLOCKED", "native DNS endpoint blocked", false, nil)
	}
	resolver := &net.Resolver{PreferGo: true, StrictErrors: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		switch network {
		case "udp", "udp4":
			network = "udp4"
		case "tcp", "tcp4":
			network = "tcp4"
		default:
			return nil, fail("NETWORK_NATIVE_DNS_BLOCKED", "unsupported DNS transport", false, nil)
		}
		return nil, fail("NETWORK_NATIVE_HOST_GUARD_REQUIRED", "native host-bound DNS transport unavailable", false, nil)
	}}
	return &NativePublicEgress{resolver: resolver, denied: copyDenied}, nil
}

func nativeDNSName(host string) bool {
	if len(host) > 253 || !strings.Contains(host, ".") || isLocalHostname(host) {
		return false
	}
	for _, suffix := range []string{"local", "internal", "lan", "home", "corp", "test", "invalid", "example", "onion", "arpa"} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return false
		}
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, ch := range label {
			if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-') {
				return false
			}
		}
	}
	// Reject ambiguous legacy numeric address forms instead of resolving them.
	last := labels[len(labels)-1]
	for _, ch := range last {
		if ch >= 'a' && ch <= 'z' {
			return true
		}
	}
	return false
}

// resolveTCP accepts only explicit web TCP destinations in the initial
// contract. DNS is absolute, every returned address must pass, and the
// returned numeric addresses are the only addresses a future verified host transport may dial.
func (p *NativePublicEgress) resolveTCP(ctx context.Context, authority string) ([]netip.Addr, string, error) {
	if p == nil || p.resolver == nil || len(p.denied) == 0 {
		return nil, "", fail("NETWORK_NATIVE_INVENTORY_REQUIRED", "native egress not configured", false, nil)
	}
	host, port, err := net.SplitHostPort(authority)
	if err != nil || (port != "80" && port != "443") || host == "" || strings.TrimSpace(host) != host {
		return nil, "", fail("NETWORK_NATIVE_TARGET_BLOCKED", "native TCP destination blocked", false, nil)
	}
	var addresses []netip.Addr
	if addr, err := netip.ParseAddr(host); err == nil {
		addresses = []netip.Addr{addr}
	} else {
		host = normalizeHost(host)
		if !nativeDNSName(host) {
			return nil, "", fail("NETWORK_NATIVE_TARGET_BLOCKED", "native DNS name blocked", false, nil)
		}
		addresses, err = p.resolver.LookupNetIP(ctx, "ip4", host+".")
		if err != nil || len(addresses) == 0 || len(addresses) > 64 {
			return nil, "", fail("NETWORK_DNS_FAILED", "native DNS lookup failed", true, nil)
		}
	}
	for _, addr := range addresses {
		if !nativePublicIPv4(addr, p.denied) {
			return nil, "", fail("NETWORK_PRIVATE_TARGET_BLOCKED", "native destination blocked", false, nil)
		}
	}
	return addresses, port, nil
}

// DialTCP validates a numeric or DNS destination but keeps socket creation disabled until a verified host path exists. It never accepts an alternate
// protocol. This is intentionally not exposed through any HTTP or runtime API.
func (p *NativePublicEgress) DialTCP(ctx context.Context, authority string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := p.verifyCurrent(ctx); err != nil {
		return nil, err
	}
	addresses, port, err := p.resolveTCP(ctx, authority)
	if err != nil {
		return nil, err
	}
	// Port is canonical and checked before any outbound connection.
	if err := p.verifyCurrent(ctx); err != nil {
		return nil, err
	}
	// A local numeric dial is not a host-isolated transport. Until the
	// dedicated path is provisioned and verified, never open this socket.
	if p.hostDial == nil {
		return nil, fail("NETWORK_NATIVE_HOST_GUARD_REQUIRED", "native host-bound TCP transport unavailable", false, nil)
	}
	var number uint16 = 80
	if port == "443" {
		number = 443
	}
	for _, addr := range addresses {
		if err := p.verifyCurrent(ctx); err != nil {
			return nil, err
		}
		conn, err := p.hostDial(ctx, netip.AddrPortFrom(addr, number))
		if err != nil {
			continue
		}
		if err := p.verifyCurrent(ctx); err != nil {
			conn.Close()
			return nil, err
		}
		return conn, nil
	}
	return nil, fail("NETWORK_NATIVE_HOST_DIAL_FAILED", "native host connection unavailable", true, nil)
}

// NewGuardedNativePublicEgress adds a trusted live inventory/authorization
// check to the existing policy. A failed check blocks DNS and TCP, including
// a connection established during a topology change. It is not a NAT guard.
func NewGuardedNativePublicEgress(dns netip.AddrPort, denied []netip.Prefix, verify func(context.Context) error) (*NativePublicEgress, error) {
	if verify == nil {
		return nil, fail("NETWORK_NATIVE_INVENTORY_REQUIRED", "native live inventory check required", false, nil)
	}
	p, err := NewNativePublicEgress(dns, denied)
	if err != nil {
		return nil, err
	}
	p.verify = verify
	return p, nil
}
func (p *NativePublicEgress) verifyCurrent(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if p != nil && p.verify != nil && p.verify(ctx) != nil {
		return fail("NETWORK_NATIVE_INVENTORY_REQUIRED", "native live inventory unavailable", false, nil)
	}
	return ctx.Err()
}
