package networkgateway

import (
	"net/netip"
	"strings"
	"testing"
)

func TestNativeHostRules(t *testing.T) {
	source := netip.MustParseAddr("10.99.0.2")
	dns := netip.MustParseAddr("1.1.1.1")
	denied := []netip.Prefix{netip.MustParsePrefix("8.8.8.8/32"), netip.MustParsePrefix("10.0.0.0/8")}
	rules, err := NativeHostRules("nelvi-in", "wan0", source, dns, denied)
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{
		"create table inet nelvi_native_egress", `input_guard iifname "nelvi-in" counter drop`,
		`output_guard oifname "nelvi-in" counter drop`, `postrouting_guard iifname "nelvi-in" jump outbound`,
		`forward_guard oifname "nelvi-in" counter drop`, "ct status dnat counter drop",
		"ct original ip daddr @denied4 counter drop", "ip daddr @denied4 counter drop",
		"ct original ip saddr != 10.99.0.2 counter drop", "meta nfproto != ipv4 counter drop",
		`oifname != "wan0" counter drop`, "ip daddr 1.1.1.1 udp dport 53 accept",
		"ip daddr 1.1.1.1 tcp dport 53 accept", "tcp dport { 80, 443 } accept", "8.8.8.8/32", "169.254.0.0/16",
	} {
		if !strings.Contains(rules, required) {
			t.Errorf("missing %s", required)
		}
	}
	if strings.Index(rules, "ct status dnat counter drop") > strings.Index(rules, "tcp dport { 80, 443 } accept") || !strings.HasSuffix(rules, "outbound counter drop\n") {
		t.Fatal("unsafe order/default")
	}
	for _, tc := range []struct {
		in, out     string
		source, dns netip.Addr
		deny        []netip.Prefix
	}{
		{"a\";flush ruleset", "wan0", source, dns, denied}, {"lo", "wan0", source, dns, denied}, {"wan0", "wan0", source, dns, denied},
		{"a", "wan0", dns, dns, denied}, {"a", "wan0", source, netip.MustParseAddr("8.8.8.8"), denied}, {"a", "wan0", source, dns, nil},
		{"a", "wan0", source, dns, []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")}}, {"a", "wan0", source, dns, []netip.Prefix{netip.MustParsePrefix("8.8.8.8/24")}},
	} {
		if _, e := NativeHostRules(tc.in, tc.out, tc.source, tc.dns, tc.deny); e == nil {
			t.Errorf("accepted invalid config %+v", tc)
		}
	}
	reversed := []netip.Prefix{denied[1], denied[0]}
	other, e := NativeHostRules("nelvi-in", "wan0", source, dns, reversed)
	if e != nil || other != rules {
		t.Fatal("nondeterministic rules")
	}
}
