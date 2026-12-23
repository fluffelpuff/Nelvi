//go:build linux

package main

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// SO_ORIGINAL_DST is provided by conntrack for a locally redirected IPv4 TCP
// connection. No guest-provided HTTP header or proxy configuration is trusted.
func originalDestination(c *net.TCPConn) (netip.AddrPort, error) {
	var b [16]byte
	size := uint32(len(b))
	raw, e := c.SyscallConn()
	if e != nil {
		return netip.AddrPort{}, e
	}
	var errno syscall.Errno
	if e = raw.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall6(syscall.SYS_GETSOCKOPT, fd, syscall.SOL_IP, 80, uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&size)), 0)
	}); e != nil {
		return netip.AddrPort{}, e
	}
	if errno != 0 {
		return netip.AddrPort{}, errno
	}
	if size != 16 || binary.NativeEndian.Uint16(b[:2]) != syscall.AF_INET {
		return netip.AddrPort{}, errors.New("P6_RELAY_ORIGINAL_DESTINATION")
	}
	target := netip.AddrPortFrom(netip.AddrFrom4([4]byte{b[4], b[5], b[6], b[7]}), binary.BigEndian.Uint16(b[2:4]))
	if !target.Addr().IsGlobalUnicast() || target.Addr().IsPrivate() || target.Addr().IsLoopback() || (target.Port() != 80 && target.Port() != 443) {
		return netip.AddrPort{}, errors.New("P6_RELAY_DESTINATION_DENIED")
	}
	return target, nil
}

func writeFull(w io.Writer, b []byte) error {
	n, e := w.Write(b)
	if e == nil && n != len(b) {
		return io.ErrShortWrite
	}
	return e
}
func gatewayDial(ctx context.Context, path string, initial os.FileInfo) (net.Conn, error) {
	current, e := guestGatewayIdentity(path)
	if e != nil || !os.SameFile(initial, current) {
		return nil, errors.New("P6_RELAY_SOCKET_CHANGED")
	}
	d := net.Dialer{Timeout: 2 * time.Second}
	remote, e := d.DialContext(ctx, "unix", path)
	if e != nil {
		return nil, e
	}
	current, e = guestGatewayIdentity(path)
	if e != nil || !os.SameFile(initial, current) {
		remote.Close()
		return nil, errors.New("P6_RELAY_SOCKET_CHANGED")
	}
	return remote, nil
}
func gatewayRequest(ctx context.Context, c net.Conn, request []byte) ([4]byte, error) {
	var addr [4]byte
	deadline := time.Now().Add(10 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = c.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	if e := writeFull(c, []byte{5, 1, 0}); e != nil {
		return addr, e
	}
	var greeting [2]byte
	if _, e := io.ReadFull(c, greeting[:]); e != nil || greeting != [2]byte{5, 0} {
		return addr, errors.New("P6_RELAY_GATEWAY_GREETING")
	}
	if e := writeFull(c, request); e != nil {
		return addr, e
	}
	var reply [10]byte
	if _, e := io.ReadFull(c, reply[:]); e != nil || reply[0] != 5 || reply[1] != 0 || reply[2] != 0 || reply[3] != 1 || ctx.Err() != nil {
		return addr, errors.New("P6_RELAY_GATEWAY_DENIED")
	}
	copy(addr[:], reply[4:8])
	if e := c.SetDeadline(time.Time{}); e != nil {
		return addr, e
	}
	return addr, nil
}
func connectDestination(ctx context.Context, remote net.Conn, target netip.AddrPort) error {
	if !target.IsValid() || !target.Addr().Is4() || (target.Port() != 80 && target.Port() != 443) {
		return errors.New("P6_RELAY_DESTINATION_DENIED")
	}
	a := target.Addr().As4()
	port := target.Port()
	_, e := gatewayRequest(ctx, remote, []byte{5, 1, 0, 1, a[0], a[1], a[2], a[3], byte(port >> 8), byte(port)})
	return e
}
func gatewayResolve(ctx context.Context, path string, initial os.FileInfo, name string) ([4]byte, error) {
	var empty [4]byte
	if len(name) == 0 || len(name) > 253 {
		return empty, errors.New("P6_RELAY_DNS_NAME")
	}
	c, e := gatewayDial(ctx, path, initial)
	if e != nil {
		return empty, e
	}
	defer c.Close()
	req := append([]byte{5, 0xf0, 0, 3, byte(len(name))}, name...)
	req = append(req, 0, 0)
	a, e := gatewayRequest(ctx, c, req)
	ip := netip.AddrFrom4(a)
	if e != nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() {
		return empty, errors.New("P6_RELAY_DNS_DENIED")
	}
	return a, nil
}

// The local resolver is deliberately not a recursive DNS server. Only a
// single IN question is accepted. A records come from the canonical gateway;
// unsupported types (including AAAA) cannot create another network path.
const maxDNSPacket = 1232

func dnsReply(ctx context.Context, query []byte, resolve func(context.Context, string) ([4]byte, error)) []byte {
	if len(query) < 12 || len(query) > maxDNSPacket {
		return nil
	}
	flags := binary.BigEndian.Uint16(query[2:4])
	if flags&0xf800 != 0 || binary.BigEndian.Uint16(query[4:6]) != 1 || binary.BigEndian.Uint16(query[6:8]) != 0 || binary.BigEndian.Uint16(query[8:10]) != 0 {
		return nil
	}
	pos := 12
	labels := []string{}
	size := 0
	for {
		if pos >= len(query) {
			return nil
		}
		n := int(query[pos])
		pos++
		if n == 0 {
			break
		}
		if n > 63 || pos+n > len(query) {
			return nil
		}
		label := query[pos : pos+n]
		for _, b := range label {
			if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '-') {
				return nil
			}
		}
		if label[0] == '-' || label[n-1] == '-' {
			return nil
		}
		labels = append(labels, string(label))
		size += n + 1
		pos += n
		if size > 254 {
			return nil
		}
	}
	if len(labels) == 0 || pos+4 > len(query) {
		return nil
	}
	typ := binary.BigEndian.Uint16(query[pos:])
	class := binary.BigEndian.Uint16(query[pos+2:])
	pos += 4
	// Ignore only a well-formed EDNS OPT record, not arbitrary trailing data.
	additional := binary.BigEndian.Uint16(query[10:12])
	if additional == 0 {
		if pos != len(query) {
			return nil
		}
	} else if additional == 1 {
		if len(query) < pos+11 || query[pos] != 0 || binary.BigEndian.Uint16(query[pos+1:]) != 41 || pos+11+int(binary.BigEndian.Uint16(query[pos+9:])) != len(query) {
			return nil
		}
	} else {
		return nil
	}
	reply := append([]byte(nil), query[:pos]...)
	binary.BigEndian.PutUint16(reply[2:4], 0x8080|(flags&0x0100))
	for i := 6; i < 12; i++ {
		reply[i] = 0
	}
	if class != 1 {
		reply[3] |= 5
		return reply
	}
	if typ != 1 {
		return reply
	}
	a, e := resolve(ctx, strings.ToLower(strings.Join(labels, ".")))
	if e != nil || ctx.Err() != nil {
		reply[3] |= 2
		return reply
	}
	binary.BigEndian.PutUint16(reply[6:8], 1)
	return append(reply, 0xc0, 0x0c, 0, 1, 0, 1, 0, 0, 0, 15, 0, 4, a[0], a[1], a[2], a[3])
}

func serveDNS(parent context.Context, udp *net.UDPConn, tcp *net.TCPListener, path string) error {
	initial, e := guestGatewayIdentity(path)
	if e != nil {
		return e
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { udp.Close(); tcp.Close() })
	defer stop()
	resolve := func(call context.Context, name string) ([4]byte, error) {
		return gatewayResolve(call, path, initial, name)
	}
	var workers sync.WaitGroup
	defer func() { cancel(); udp.Close(); tcp.Close(); workers.Wait() }()
	errorsCh := make(chan error, 2)
	workers.Add(2)
	go func() {
		defer workers.Done()
		for {
			var b [maxDNSPacket + 1]byte
			n, peer, e := udp.ReadFromUDP(b[:])
			if e != nil {
				errorsCh <- e
				return
			}
			if n > maxDNSPacket || !peer.IP.Equal(net.IPv4(127, 0, 0, 1)) {
				continue
			}
			q := append([]byte(nil), b[:n]...)
			workers.Add(1)
			go func() {
				defer workers.Done()
				call, done := context.WithTimeout(ctx, 10*time.Second)
				defer done()
				if reply := dnsReply(call, q, resolve); len(reply) > 0 && ctx.Err() == nil {
					_, _ = udp.WriteToUDP(reply, peer)
				}
			}()
		}
	}()
	go func() {
		defer workers.Done()
		for {
			c, e := tcp.AcceptTCP()
			if e != nil {
				errorsCh <- e
				return
			}
			if !c.RemoteAddr().(*net.TCPAddr).IP.Equal(net.IPv4(127, 0, 0, 1)) {
				c.Close()
				continue
			}
			workers.Add(1)
			go func() {
				defer workers.Done()
				defer c.Close()
				stop := context.AfterFunc(ctx, func() { c.Close() })
				defer stop()
				_ = c.SetDeadline(time.Now().Add(10 * time.Second))
				var lenbuf [2]byte
				if _, e := io.ReadFull(c, lenbuf[:]); e != nil {
					return
				}
				n := int(binary.BigEndian.Uint16(lenbuf[:]))
				if n < 12 || n > maxDNSPacket {
					return
				}
				q := make([]byte, n)
				if _, e := io.ReadFull(c, q); e != nil {
					return
				}
				call, done := context.WithTimeout(ctx, 10*time.Second)
				defer done()
				reply := dnsReply(call, q, resolve)
				if len(reply) > 0 && ctx.Err() == nil {
					binary.BigEndian.PutUint16(lenbuf[:], uint16(len(reply)))
					_ = writeFull(c, append(lenbuf[:], reply...))
				}
			}()
		}
	}()
	select {
	case <-ctx.Done():
		return nil
	case e := <-errorsCh:
		if ctx.Err() != nil {
			return nil
		}
		return e
	}
}
