package main

import (
	"errors"
	"io"
	"nelvi/internal/networkgateway"
	"net/netip"
)

func renderHostRules(w io.Writer, args []string) error {
	if len(args) < 5 || len(args) > 4100 {
		return errors.New("host-rules: ingress uplink source-ip dns-ip denied-prefix [denied-prefix ...]")
	}
	source, err := netip.ParseAddr(args[2])
	if err != nil {
		return err
	}
	dns, err := netip.ParseAddr(args[3])
	if err != nil {
		return err
	}
	denied := make([]netip.Prefix, 0, len(args)-4)
	for _, raw := range args[4:] {
		p, e := netip.ParsePrefix(raw)
		if e != nil {
			return e
		}
		denied = append(denied, p)
	}
	rules, err := networkgateway.NativeHostRules(args[0], args[1], source, dns, denied)
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, rules)
	return err
}
