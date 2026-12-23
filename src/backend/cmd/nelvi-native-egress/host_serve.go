package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"

	"nelvi/internal/networkgateway"
)

// host-serve is a DEV host-side mode of the existing agent, not a public
// service. The supervisor creates its dedicated namespace and owns the
// firewall. Only a private Unix socket is exposed, never a TCP listener.
func hostServe(args []string) error {
	if len(args) < 4 || len(args) > 4099 || os.Geteuid() == 0 || !filepath.IsAbs(args[0]) || filepath.Clean(args[0]) != args[0] {
		return errors.New("invalid native host socket configuration")
	}
	source, err := netip.ParseAddr(args[1])
	if err != nil {
		return err
	}
	dns, err := netip.ParseAddr(args[2])
	if err != nil {
		return err
	}
	denied := make([]netip.Prefix, 0, len(args)-3)
	for _, raw := range args[3:] {
		p, e := netip.ParsePrefix(raw)
		if e != nil {
			return e
		}
		denied = append(denied, p)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	lease, err := networkgateway.NewNativeHostSocketLease(ctx, source, netip.AddrPortFrom(dns, 53), denied)
	if err != nil {
		return err
	}
	defer lease.Close()
	// Never unlink or replace an existing socket. The supervisor owns its directory.
	if _, err = os.Lstat(args[0]); !os.IsNotExist(err) {
		return errors.New("native host socket already exists")
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: args[0], Net: "unix"})
	if err != nil {
		return err
	}
	defer listener.Close()
	if err = os.Chmod(args[0], 0660); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { listener.Close(); lease.Close() })
	defer stop()
	var wg sync.WaitGroup
	defer func() { lease.Close(); wg.Wait() }()
	for {
		c, e := listener.AcceptUnix()
		if e != nil {
			if ctx.Err() != nil {
				return nil
			}
			return e
		}
		wg.Add(1)
		go func() { defer wg.Done(); _ = lease.ServeSOCKS(c) }()
	}
}
