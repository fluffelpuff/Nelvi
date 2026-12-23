package networkgateway

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"time"
)

// NewHostBoundNativePublicEgress reuses the destination policy and sends only
// validated numeric addresses through a private, operator-provisioned Unix
// socket. The caller must prove the socket's provenance and live outer-host
// firewall before using this adapter. This is not a production enable switch.
// DNS uses TCP through the same socket; no local DNS or TCP fallback exists.
func NewHostBoundNativePublicEgress(dns netip.AddrPort, denied []netip.Prefix, socket string, verify func(context.Context) error) (*NativePublicEgress, error) {
	return newHostBoundNativePublicEgress(dns, denied, socket, verify, 65532)
}

func newHostBoundNativePublicEgress(dns netip.AddrPort, denied []netip.Prefix, socket string, verify func(context.Context) error, expectedUID uint32) (*NativePublicEgress, error) {
	if !filepath.IsAbs(socket) || filepath.Clean(socket) != socket || verify == nil {
		return nil, errors.New("native host transport requires a private absolute socket and live guard")
	}
	initial, err := os.Lstat(socket)
	if err != nil || initial.Mode()&os.ModeSocket == 0 || initial.Mode().Perm()&0007 != 0 {
		return nil, errors.New("native host socket missing or not private")
	}
	uid, gid, err := nativeHostSocketOwner(initial)
	if err != nil || uid != expectedUID {
		return nil, errors.New("native host agent owner mismatch")
	}
	checkSocket := func() error {
		current, err := os.Lstat(socket)
		if err != nil || !os.SameFile(initial, current) || current.Mode() != initial.Mode() {
			return errors.New("native host socket identity changed")
		}
		currentUID, currentGID, err := nativeHostSocketOwner(current)
		if err != nil || currentUID != uid || currentGID != gid {
			return errors.New("native host socket ownership changed")
		}
		return nil
	}
	p, err := NewGuardedNativePublicEgress(dns, denied, func(ctx context.Context) error {
		if err := checkSocket(); err != nil {
			return err
		}
		return verify(ctx)
	})
	if err != nil {
		return nil, err
	}
	p.hostSocketVerify = checkSocket
	p.hostDial = func(ctx context.Context, address netip.AddrPort) (net.Conn, error) {
		if err := checkSocket(); err != nil {
			return nil, err
		}
		return nativeHostSOCKSDial(ctx, socket, address, uid, gid, checkSocket)
	}
	p.resolver = &net.Resolver{PreferGo: true, StrictErrors: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		// A Unix stream is intentionally not a net.PacketConn. Go's resolver
		// uses DNS-over-TCP framing for a stream even when it initially asks UDP.
		switch network {
		case "udp", "udp4", "tcp", "tcp4":
		default:
			return nil, errors.New("unsupported native DNS transport")
		}
		if err := p.verifyCurrent(ctx); err != nil {
			return nil, err
		}
		c, err := p.hostDial(ctx, dns)
		if err != nil {
			return nil, err
		}
		if err = p.verifyCurrent(ctx); err != nil {
			c.Close()
			return nil, err
		}
		return nativeHostStream{c}, nil
	}}
	return p, nil
}

func nativeHostSOCKSDial(ctx context.Context, socket string, address netip.AddrPort, uid, gid uint32, checkSocket func() error) (net.Conn, error) {
	if !address.Addr().Is4() || address.Port() == 0 {
		return nil, errors.New("invalid native host target")
	}
	d := net.Dialer{}
	c, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			c.Close()
		}
	}()
	if err = verifyNativeHostPeer(c, uid, gid); err != nil {
		return nil, err
	}
	if err = checkSocket(); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	deadline := time.Now().Add(10 * time.Second)
	if end, exists := ctx.Deadline(); exists && end.Before(deadline) {
		deadline = end
	}
	if err = c.SetDeadline(deadline); err != nil {
		return nil, err
	}
	if err = nativeWrite(c, []byte{5, 1, 0}); err != nil {
		return nil, err
	}
	var greeting [2]byte
	if _, err = io.ReadFull(c, greeting[:]); err != nil {
		return nil, err
	}
	if greeting != [2]byte{5, 0} {
		return nil, errors.New("native host negotiation refused")
	}
	ip := address.Addr().As4()
	request := [10]byte{5, 1, 0, 1, ip[0], ip[1], ip[2], ip[3]}
	binary.BigEndian.PutUint16(request[8:], address.Port())
	if err = nativeWrite(c, request[:]); err != nil {
		return nil, err
	}
	var reply [10]byte
	if _, err = io.ReadFull(c, reply[:]); err != nil {
		return nil, err
	}
	if reply != [10]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0} {
		return nil, errors.New("native host connection refused")
	}
	if err = c.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	if !stop() || ctx.Err() != nil {
		return nil, errors.New("native host connection canceled")
	}
	ok = true
	return nativeHostStream{c}, nil
}

// NewNativeHostSocketLease is the other end of the same private SOCKS
// contract. It must be launched only inside the dedicated routed namespace
// by the host supervisor. The namespace's source IP is bound explicitly;
// the host kernel firewall is the authority on NAT and routing. It never
// resolves a hostname or accepts an app-chosen DNS server.
func NewNativeHostSocketLease(ctx context.Context, source netip.Addr, dns netip.AddrPort, denied []netip.Prefix) (*NativeEgressLease, error) {
	if ctx == nil || ctx.Err() != nil || !source.Is4() || !source.IsPrivate() || !source.IsGlobalUnicast() {
		return nil, errors.New("invalid native host source")
	}
	p, err := NewNativePublicEgress(dns, denied)
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IP(source.AsSlice())}}
	return newNativeEgressLease(ctx, func(ctx context.Context, target string) (net.Conn, error) {
		a, err := netip.ParseAddrPort(target)
		if err != nil || !nativePublicIPv4(a.Addr(), p.denied) || (a.Port() != 80 && a.Port() != 443 && a != dns) {
			return nil, errors.New("native host target blocked")
		}
		return dialer.DialContext(ctx, "tcp4", a.String())
	}), nil
}

// Hide UnixConn's PacketConn methods: DNS must use stream framing.
type nativeHostStream struct{ net.Conn }

// VerifyHostSocket checks the same immutable socket identity used by all
// connections. The controller monitor invokes it even during idle streams.
// This is not a substitute for outer-host firewall attestation.
func (p *NativePublicEgress) VerifyHostSocket() error {
	if p == nil || p.hostSocketVerify == nil {
		return errors.New("native host socket not configured")
	}
	return p.hostSocketVerify()
}
