package servicecontroller

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
)

// This is an observed deny inventory, NOT proof of host routing or NAT
// isolation. The controller namespace cannot inspect the DinD routing guard.
// Its root-owned generation supplies the observed DinD ingress inventory.
// Never enable public-internet sessions on the strength of this snapshot alone.
func (c *DockerController) nativeEgressInventory(ctx context.Context, ingress []netip.Prefix) ([]netip.Prefix, error) {
	if ctx.Err() != nil || len(ingress) == 0 || len(ingress) > 4096 {
		return nil, errors.New("native ingress inventory required")
	}
	local, err := net.InterfaceAddrs()
	if err != nil {
		return nil, errors.New("native local address inventory unavailable")
	}
	addrs := make([]string, 0, len(local))
	for _, a := range local {
		addrs = append(addrs, a.String())
	}
	return c.nativeObservedInventory(ctx, ingress, addrs)
}

func (c *DockerController) nativeObservedInventory(ctx context.Context, ingress []netip.Prefix, local []string) ([]netip.Prefix, error) {
	if len(ingress) == 0 || len(ingress) > 4096 || len(local) > 4096 {
		return nil, errors.New("native ingress inventory required")
	}
	denied := map[netip.Prefix]bool{}
	add := func(p netip.Prefix) error {
		if !p.IsValid() || !p.Addr().Is4() || p != p.Masked() || p.Bits() == 0 {
			return errors.New("invalid native IPv4 inventory")
		}
		denied[p] = true
		if len(denied) > 4096 {
			return errors.New("native inventory limit")
		}
		return nil
	}
	for _, p := range ingress {
		if err := add(p); err != nil {
			return nil, err
		}
	}
	parse := func(raw string, host bool) error {
		if raw == "" {
			return errors.New("missing native inventory address")
		}
		p, err := netip.ParsePrefix(raw)
		if err != nil || p.Addr().Is4In6() {
			return errors.New("invalid native inventory address")
		}
		if p.Addr().Is6() {
			return nil
		}
		if host {
			if err := add(netip.PrefixFrom(p.Addr(), 32)); err != nil {
				return err
			}
		}
		return add(p.Masked())
	}
	ipv4 := false
	for _, raw := range local {
		p, e := netip.ParsePrefix(raw)
		if e == nil && p.Addr().Is4() {
			ipv4 = true
		}
		if err := parse(raw, true); err != nil {
			return nil, err
		}
	}
	if !ipv4 {
		return nil, errors.New("native local IPv4 inventory missing")
	}
	list := func() ([]string, error) {
		raw, err := c.runner.Run(ctx, c.cfg.TempDir, "network", "ls", "--no-trunc", "--quiet")
		if err != nil || ctx.Err() != nil || len(raw) > 1<<20 {
			return nil, errors.New("native Docker network inventory unavailable")
		}
		ids := strings.Fields(string(raw))
		if len(ids) == 0 || len(ids) > 256 {
			return nil, errors.New("native Docker network inventory limit")
		}
		slices.Sort(ids)
		for i, id := range ids {
			if !containerIDPattern.MatchString(id) || (i > 0 && ids[i-1] == id) {
				return nil, errors.New("invalid Docker network identity")
			}
		}
		return ids, nil
	}
	ids, err := list()
	if err != nil {
		return nil, err
	}
	raw, err := c.runner.Run(ctx, c.cfg.TempDir, append([]string{"network", "inspect"}, ids...)...)
	if err != nil || ctx.Err() != nil || len(raw) > 8<<20 {
		return nil, errors.New("native Docker network inspection unavailable")
	}
	var networks []struct {
		ID     string `json:"Id"`
		Driver string
		IPAM   struct {
			Config []struct {
				Subnet, Gateway    string
				AuxiliaryAddresses map[string]string `json:"AuxiliaryAddresses"`
			}
		}
		Containers map[string]struct{ IPv4Address string }
	}
	if json.Unmarshal(raw, &networks) != nil || len(networks) != len(ids) {
		return nil, errors.New("incomplete Docker network inspection")
	}
	observed := make([]string, 0, len(networks))
	bridge := false
	address := func(raw string) error {
		a, e := netip.ParseAddr(raw)
		if e != nil || a.Is4In6() {
			return errors.New("invalid Docker network address")
		}
		if a.Is4() {
			return add(netip.PrefixFrom(a, 32))
		}
		return nil
	}
	for _, n := range networks {
		observed = append(observed, n.ID)
		switch n.Driver {
		case "bridge":
			bridge = true
			if len(n.IPAM.Config) == 0 {
				return nil, errors.New("Docker bridge lacks IPAM inventory")
			}
		case "host", "null":
			if len(n.IPAM.Config) != 0 {
				return nil, errors.New("unexpected host/null IPAM inventory")
			}
		default:
			return nil, errors.New("unsupported Docker network driver")
		}
		for _, ipam := range n.IPAM.Config {
			if err := parse(ipam.Subnet, false); err != nil {
				return nil, err
			}
			if ipam.Gateway != "" {
				if err := address(ipam.Gateway); err != nil {
					return nil, err
				}
			}
			for _, a := range ipam.AuxiliaryAddresses {
				if err := address(a); err != nil {
					return nil, err
				}
			}
		}
		for id, ep := range n.Containers {
			if !containerIDPattern.MatchString(id) {
				return nil, errors.New("invalid Docker network endpoint")
			}
			if ep.IPv4Address == "" {
				if n.Driver == "bridge" {
					return nil, errors.New("missing bridge endpoint IPv4")
				}
				continue
			}
			if err := parse(ep.IPv4Address, true); err != nil {
				return nil, err
			}
		}
	}
	slices.Sort(observed)
	if !bridge || !slices.Equal(ids, observed) {
		return nil, errors.New("incomplete Docker network identity")
	}
	after, err := list()
	if err != nil || !slices.Equal(ids, after) {
		return nil, errors.New("Docker network inventory changed during inspection")
	}
	out := make([]netip.Prefix, 0, len(denied))
	for p := range denied {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b netip.Prefix) int { return strings.Compare(a.String(), b.String()) })
	return out, nil
}
