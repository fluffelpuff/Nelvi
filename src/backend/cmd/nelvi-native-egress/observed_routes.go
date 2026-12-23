package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"slices"
)

// Collect every explicit IPv4 route in every routing table (including VPN,
// policy-routing and public infrastructure prefixes). A default route is not
// an inventory entry. The managed DinD guard uses this observed local routing
// inventory; unknown upstream NAT aliases cannot be inferred here.
func observedRoutePrefixes(r io.Reader, w io.Writer, exclude ...string) error {
	const max = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil || len(raw) > max {
		return errors.New("route inventory too large")
	}
	var routes []struct {
		Destination string `json:"dst"`
		Device      string `json:"dev"`
	}
	if err = json.Unmarshal(raw, &routes); err != nil || routes == nil {
		return errors.New("invalid observed route inventory")
	}
	seen := make(map[netip.Prefix]bool)
	for _, route := range routes {
		if len(exclude) == 1 && route.Device == exclude[0] {
			continue
		}
		dst := route.Destination
		if dst == "default" || dst == "0.0.0.0/0" {
			continue
		}
		p, err := netip.ParsePrefix(dst)
		if err != nil {
			a, e := netip.ParseAddr(dst)
			if e != nil || !a.Is4() {
				return errors.New("invalid observed route destination")
			}
			p = netip.PrefixFrom(a, 32)
		}
		if !p.Addr().Is4() || p.Bits() == 0 || p != p.Masked() {
			return errors.New("invalid observed route prefix")
		}
		seen[p] = true
		if len(seen) > 4096 {
			return errors.New("too many observed route prefixes")
		}
	}
	prefixes := make([]string, 0, len(seen))
	for p := range seen {
		prefixes = append(prefixes, p.String())
	}
	slices.Sort(prefixes)
	for _, p := range prefixes {
		if _, err = fmt.Fprintln(w, p); err != nil {
			return err
		}
	}
	return nil
}
