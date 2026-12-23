package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

// Only the manager passes these three descriptors through runc exec. The
// O_PATH descriptor pins one socket inode, never a directory or a control
// endpoint. The ready and lifetime pipes are private to this relay invocation.
const guestGatewaySocket = "/proc/self/fd/3"

func main() {
	if len(os.Args) != 1 || os.Geteuid() != 65532 || os.Getegid() != 65532 || gatewayListen() != nil {
		os.Exit(1)
	}
}
func gatewayListen() error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	ready := os.NewFile(4, "relay-ready")
	lifetime := os.NewFile(5, "relay-lifetime")
	if ready == nil || lifetime == nil {
		return errors.New("P6_GATEWAY_PROXY_FDS")
	}
	defer ready.Close()
	defer lifetime.Close()
	for _, f := range []*os.File{ready, lifetime} {
		st, e := f.Stat()
		if e != nil || st.Mode()&os.ModeNamedPipe == 0 {
			return errors.New("P6_GATEWAY_PROXY_PIPE")
		}
	}
	go func() { var b [1]byte; _, _ = lifetime.Read(b[:]); cancel() }()
	if _, e := guestGatewayIdentity(guestGatewaySocket); e != nil {
		return e
	}
	apps, e := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1080})
	if e != nil {
		return e
	}
	defer apps.Close()
	if e = verifyLoopback(ctx, apps); e != nil {
		return e
	}
	dnsUDP, e := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1053})
	if e != nil {
		return e
	}
	defer dnsUDP.Close()
	dnsTCP, e := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1053})
	if e != nil {
		return e
	}
	defer dnsTCP.Close()
	if _, e = ready.Write([]byte{'R'}); e != nil {
		return e
	}
	_ = ready.Close()
	done := make(chan error, 2)
	go func() { done <- serveGatewayProxy(ctx, apps, guestGatewaySocket, originalDestination) }()
	go func() { done <- serveDNS(ctx, dnsUDP, dnsTCP, guestGatewaySocket) }()
	first := <-done
	cancel()
	return errors.Join(first, <-done)
}
func relay(a, b net.Conn) {
	done := make(chan struct{}, 2)
	// The wrappers deliberately avoid splice/sendfile fast paths under the
	// manager's default-deny syscall policy.
	go func() { _, _ = io.Copy(struct{ io.Writer }{a}, struct{ io.Reader }{b}); done <- struct{}{} }()
	go func() { _, _ = io.Copy(struct{ io.Writer }{b}, struct{ io.Reader }{a}); done <- struct{}{} }()
	<-done
	_ = a.Close()
	_ = b.Close()
	<-done
}
func guestGatewayIdentity(path string) (os.FileInfo, error) {
	st, e := os.Lstat(path)
	if path == guestGatewaySocket {
		st, e = os.Stat(path)
	}
	if e != nil || st.Mode()&os.ModeSocket == 0 || st.Mode().Perm() != 0600 {
		return nil, errors.New("P6_GATEWAY_PROXY_SOCKET_INVALID")
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid != uint32(os.Geteuid()) || owner.Gid != uint32(os.Getegid()) {
		return nil, errors.New("P6_GATEWAY_PROXY_SOCKET_OWNER")
	}
	return st, nil
}
func serveGatewayProxy(parent context.Context, apps *net.TCPListener, path string, destination func(*net.TCPConn) (netip.AddrPort, error)) error {
	if parent == nil || apps == nil || destination == nil {
		return errors.New("P6_GATEWAY_PROXY_INVALID")
	}
	addr, ok := apps.Addr().(*net.TCPAddr)
	if !ok || !addr.IP.Equal(net.IPv4(127, 0, 0, 1)) {
		return errors.New("P6_GATEWAY_PROXY_NOT_LOOPBACK")
	}
	initial, e := guestGatewayIdentity(path)
	if e != nil {
		return e
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { apps.Close() })
	defer stop()
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	for {
		app, e := apps.AcceptTCP()
		if e != nil {
			if ctx.Err() != nil {
				return nil
			}
			return e
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer app.Close()
			target, e := destination(app)
			if e != nil {
				return
			}
			remote, e := gatewayDial(ctx, path, initial)
			if e != nil {
				return
			}
			defer remote.Close()
			if e = connectDestination(ctx, remote, target); e != nil {
				return
			}
			closeBoth := context.AfterFunc(ctx, func() { app.Close(); remote.Close() })
			defer closeBoth()
			relay(app, remote)
		}()
	}
}

func verifyLoopback(ctx context.Context, apps *net.TCPListener) error {
	d := net.Dialer{Timeout: time.Second}
	c, e := d.DialContext(ctx, "tcp4", apps.Addr().String())
	if e != nil {
		return e
	}
	defer c.Close()
	_ = apps.SetDeadline(time.Now().Add(time.Second))
	peer, e := apps.AcceptTCP()
	_ = apps.SetDeadline(time.Time{})
	if e != nil {
		return e
	}
	return peer.Close()
}
