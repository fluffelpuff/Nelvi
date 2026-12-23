package networkgateway

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

// NativeHostRules renders an atomic nftables table for a dedicated, routed
// egress link. Install it in the owned DinD routing namespace before
// providing a route to that link. It is
// not safe to apply to a shared Docker bridge or the existing control network.
// Rendering rules does not attest their installation, routing, or completeness
// of the public infrastructure inventory and must never enable a lease.
func NativeHostRules(ingress, uplink string, source, dns netip.Addr, denied []netip.Prefix) (string, error) {
	if !nativeHostInterface.MatchString(ingress) || !nativeHostInterface.MatchString(uplink) || ingress == uplink || ingress == "lo" || uplink == "lo" || !source.Is4() || !source.IsPrivate() || !source.IsGlobalUnicast() {
		return "", errors.New("invalid dedicated native egress interface or source")
	}
	if len(denied) == 0 || len(denied) > 4096 || !nativePublicIPv4(dns, denied) {
		return "", errors.New("native host infrastructure inventory or DNS unavailable")
	}
	prefixes := make(map[netip.Prefix]bool)
	for _, prefix := range append(append([]netip.Prefix(nil), nativeSpecialIPv4...), denied...) {
		if !prefix.IsValid() || !prefix.Addr().Is4() || prefix != prefix.Masked() || prefix.Bits() == 0 {
			return "", errors.New("invalid native host infrastructure prefix")
		}
		prefixes[prefix] = true
	}
	items := make([]string, 0, len(prefixes))
	for p := range prefixes {
		items = append(items, p.String())
	}
	slices.Sort(items)
	const table = "inet nelvi_native_egress"
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	// create, not add: an existing table is never silently reused or replaced.
	line("create table %s", table)
	line("add set %s denied4 { type ipv4_addr; flags interval; auto-merge; }", table)
	line("add element %s denied4 { %s }", table, strings.Join(items, ", "))
	for _, hook := range []string{"input", "output", "forward", "postrouting"} {
		line("add chain %s %s_guard { type filter hook %s priority 300; policy accept; }", table, hook, hook)
	}
	line("add chain %s outbound", table)
	// No host services, including a published service DNATed to the host.
	line("add rule %s input_guard iifname %q counter drop", table, ingress)
	line("add rule %s output_guard oifname %q counter drop", table, ingress)
	line("add rule %s forward_guard iifname %q ip saddr != %s counter drop", table, ingress, source)
	line("add rule %s forward_guard iifname %q jump outbound", table, ingress)
	line("add rule %s forward_guard oifname %q iifname %q ct direction reply ct state established accept", table, ingress, uplink)
	line("add rule %s forward_guard oifname %q counter drop", table, ingress)
	// Check again after the normal NAT priorities, including SNAT. The
	// original source remains available from conntrack, unlike ip saddr.
	line("add rule %s postrouting_guard iifname %q jump outbound", table, ingress)
	line("add rule %s outbound meta nfproto != ipv4 counter drop", table)
	line("add rule %s outbound ct state { invalid, untracked } counter drop", table)
	line("add rule %s outbound ct direction != original counter drop", table)
	line("add rule %s outbound ct original ip saddr != %s counter drop", table, source)
	line("add rule %s outbound ct status dnat counter drop", table)
	line("add rule %s outbound ct original ip daddr @denied4 counter drop", table)
	line("add rule %s outbound ip daddr @denied4 counter drop", table)
	line("add rule %s outbound oifname != %q counter drop", table, uplink)
	line("add rule %s outbound ip daddr %s udp dport 53 accept", table, dns)
	line("add rule %s outbound ip daddr %s tcp dport 53 accept", table, dns)
	line("add rule %s outbound tcp dport { 80, 443 } accept", table)
	line("add rule %s outbound counter drop", table)
	return b.String(), nil
}

var nativeHostInterface = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.-]{0,14}$`)
