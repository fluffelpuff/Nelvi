package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestP6GatewayLoopbackProxy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.sock")
	gateway, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer gateway.Close()
	if err = os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	apps, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer apps.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- serveGatewayProxy(ctx, apps, path, func(*net.TCPConn) (netip.AddrPort, error) { return netip.MustParseAddrPort("93.184.216.34:443"), nil })
	}()
	app, err := net.DialTimeout("tcp4", apps.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	_ = gateway.SetDeadline(time.Now().Add(time.Second))
	peer, err := gateway.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	_ = peer.SetDeadline(time.Now().Add(time.Second))
	_ = app.SetDeadline(time.Now().Add(time.Second))
	mockGatewayRequest(t, peer, []byte{5, 1, 0, 1, 93, 184, 216, 34, 1, 187}, [4]byte{})
	if _, err = app.Write([]byte("test")); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 4)
	if _, err = io.ReadFull(peer, b); err != nil || string(b) != "test" {
		t.Fatal(string(b), err)
	}
	if _, err = peer.Write([]byte("back")); err != nil {
		t.Fatal(err)
	}
	if _, err = io.ReadFull(app, b); err != nil || string(b) != "back" {
		t.Fatal(string(b), err)
	}
	peer.Close()
	if _, err = app.Read(b); err == nil {
		t.Fatal("gateway disconnect not propagated")
	}
	cancel()
	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("proxy shutdown blocked")
	}
}

// Exercise the real relay with a non-root identity, exact inherited O_PATH
// socket and lifetime pipes. The child cannot traverse the gateway directory.
func TestP6GatewayFDChild(t *testing.T) {
	if os.Getenv("NELVI_TEST_RELAY_CHILD") != "1" {
		return
	}
	if os.Geteuid() != 65532 || os.Getegid() != 65532 {
		t.Fatal("wrong relay identity")
	}
	if _, err := os.Stat(os.Getenv("NELVI_TEST_PRIVATE_SOCKET")); !os.IsPermission(err) {
		t.Fatalf("private directory accessible: %v", err)
	}
	if err := gatewayListen(); err != nil {
		t.Fatal(err)
	}
}
func TestP6GatewayInheritedScopeAndLifetime(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires mapped test credentials")
	}
	probe, e := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1080})
	if e != nil {
		t.Skip("loopback test port occupied")
	}
	probe.Close()
	dnsProbe, e := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1053})
	if e != nil {
		t.Skip("DNS test port occupied")
	}
	dnsProbe.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, "scope.sock")
	gateway, e := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if e != nil {
		t.Fatal(e)
	}
	defer gateway.Close()
	if e = os.Chmod(path, 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.Chown(path, 65532, 65532); e != nil {
		t.Fatal(e)
	}
	fd, e := syscall.Open(path, 0x200000|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if e != nil {
		t.Fatal(e)
	}
	socket := os.NewFile(uintptr(fd), "scope")
	defer socket.Close()
	rr, rw, e := os.Pipe()
	if e != nil {
		t.Fatal(e)
	}
	defer rr.Close()
	defer rw.Close()
	lr, lw, e := os.Pipe()
	if e != nil {
		t.Fatal(e)
	}
	defer lr.Close()
	defer lw.Close()
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	raw, e := os.ReadFile(exe)
	if e != nil {
		t.Fatal(e)
	}
	tmp, e := os.MkdirTemp("", "nelvi-relay-test-")
	if e != nil {
		t.Fatal(e)
	}
	defer os.RemoveAll(tmp)
	if e = os.Chmod(tmp, 0755); e != nil {
		t.Fatal(e)
	}
	testBinary := filepath.Join(tmp, "relay-test")
	if e = os.WriteFile(testBinary, raw, 0755); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, testBinary, "-test.run=^TestP6GatewayFDChild$")
	cmd.Env = append(os.Environ(), "NELVI_TEST_RELAY_CHILD=1", "NELVI_TEST_PRIVATE_SOCKET="+path)
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65532, Gid: 65532, NoSetGroups: true}}
	cmd.ExtraFiles = []*os.File{socket, rw, lr}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	rw.Close()
	lr.Close()
	_ = rr.SetReadDeadline(time.Now().Add(3 * time.Second))
	var b [1]byte
	if _, e = io.ReadFull(rr, b[:]); e != nil || b[0] != 'R' {
		t.Fatalf("relay readiness %q: %v", b, e)
	}
	query := dnsTestQuery(1)
	app, e := net.DialTimeout("tcp4", "127.0.0.1:1053", time.Second)
	if e != nil {
		t.Fatal(e)
	}
	defer app.Close()
	_ = app.SetDeadline(time.Now().Add(2 * time.Second))
	_ = gateway.SetDeadline(time.Now().Add(2 * time.Second))
	if e = writeFull(app, append([]byte{0, byte(len(query))}, query...)); e != nil {
		t.Fatal(e)
	}
	peer, e := gateway.AcceptUnix()
	if e != nil {
		t.Fatalf("exact fd not reachable: %v", e)
	}
	defer peer.Close()
	_ = peer.SetDeadline(time.Now().Add(2 * time.Second))
	req := append([]byte{5, 0xf0, 0, 3, 11}, "example.com"...)
	req = append(req, 0, 0)
	mockGatewayRequest(t, peer, req, [4]byte{93, 184, 216, 34})
	var sz [2]byte
	if _, e = io.ReadFull(app, sz[:]); e != nil {
		t.Fatal(e)
	}
	reply := make([]byte, binary.BigEndian.Uint16(sz[:]))
	if _, e = io.ReadFull(app, reply); e != nil || len(reply) < 4 || !bytes.Equal(reply[len(reply)-4:], []byte{93, 184, 216, 34}) {
		t.Fatal("DNS response", e)
	}
	app2, e := net.DialTimeout("tcp4", "127.0.0.1:1053", time.Second)
	if e != nil {
		t.Fatal(e)
	}
	defer app2.Close()
	_ = app2.SetDeadline(time.Now().Add(2 * time.Second))
	if e = writeFull(app2, append([]byte{0, byte(len(query))}, query...)); e != nil {
		t.Fatal(e)
	}
	peer2, e := gateway.AcceptUnix()
	if e != nil {
		t.Fatal(e)
	}
	defer peer2.Close()
	_ = peer2.SetDeadline(time.Now().Add(2 * time.Second))
	lw.Close()
	if _, e = app2.Read(b[:]); e == nil {
		t.Fatal("relay stream survived revocation")
	}
	if e = cmd.Wait(); e != nil {
		t.Fatal(e)
	}
}

func mockGatewayRequest(t *testing.T, peer net.Conn, request []byte, addr [4]byte) {
	t.Helper()
	greeting := make([]byte, 3)
	if _, e := io.ReadFull(peer, greeting); e != nil || !bytes.Equal(greeting, []byte{5, 1, 0}) {
		t.Fatal(greeting, e)
	}
	if e := writeFull(peer, []byte{5, 0}); e != nil {
		t.Fatal(e)
	}
	got := make([]byte, len(request))
	if _, e := io.ReadFull(peer, got); e != nil || !bytes.Equal(got, request) {
		t.Fatal(got, e)
	}
	if e := writeFull(peer, []byte{5, 0, 0, 1, addr[0], addr[1], addr[2], addr[3], 0, 0}); e != nil {
		t.Fatal(e)
	}
}
func dnsTestQuery(typ byte) []byte {
	return append([]byte{0x12, 0x34, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 7}, append([]byte("example"), 3, 'c', 'o', 'm', 0, 0, typ, 0, 1)...)
}
func TestGuestDNSProtocol(t *testing.T) {
	calls := 0
	resolve := func(_ context.Context, name string) ([4]byte, error) {
		calls++
		if name != "example.com" {
			t.Fatal(name)
		}
		return [4]byte{93, 184, 216, 34}, nil
	}
	q := dnsTestQuery(1)
	reply := dnsReply(context.Background(), q, resolve)
	if len(reply) != len(q)+16 || binary.BigEndian.Uint16(reply[6:8]) != 1 || !bytes.Equal(reply[len(reply)-4:], []byte{93, 184, 216, 34}) || calls != 1 {
		t.Fatal(reply)
	}
	reply = dnsReply(context.Background(), dnsTestQuery(28), resolve)
	if len(reply) != len(q) || binary.BigEndian.Uint16(reply[6:8]) != 0 || calls != 1 {
		t.Fatal("unexpected AAAA result", reply)
	}
	for _, bad := range [][]byte{q[:12], append(append([]byte(nil), q...), 1), append([]byte{0, 0, 0x80}, q[3:]...)} {
		if dnsReply(context.Background(), bad, resolve) != nil {
			t.Fatal("invalid query accepted")
		}
	}
}
func TestDirectRelaySocketDenied(t *testing.T) {
	l, e := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	c, e := net.DialTimeout("tcp4", l.Addr().String(), time.Second)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	peer, e := l.AcceptTCP()
	if e != nil {
		t.Fatal(e)
	}
	defer peer.Close()
	if _, e = originalDestination(peer); e == nil {
		t.Fatal("direct loopback accepted as redirected connection")
	}
}

func TestNativeRelayParallelTCPAndDNS(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.sock")
	gateway, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer gateway.Close()
	if err = os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	apps, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer apps.Close()
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	tcp, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 2)
	go func() {
		done <- serveGatewayProxy(ctx, apps, path, func(*net.TCPConn) (netip.AddrPort, error) { return netip.MustParseAddrPort("93.184.216.34:443"), nil })
	}()
	go func() { done <- serveDNS(ctx, udp, tcp, path) }()
	accept := func() net.Conn {
		t.Helper()
		_ = gateway.SetDeadline(time.Now().Add(4 * time.Second))
		p, e := gateway.AcceptUnix()
		if e != nil {
			t.Fatal(e)
		}
		_ = p.SetDeadline(time.Now().Add(5 * time.Second))
		t.Cleanup(func() { p.Close() })
		return p
	}
	var clients, peers []net.Conn
	for i := 0; i < 16; i++ {
		c, e := net.DialTimeout("tcp4", apps.Addr().String(), time.Second)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { c.Close() })
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		p := accept()
		mockGatewayRequest(t, p, []byte{5, 1, 0, 1, 93, 184, 216, 34, 1, 187}, [4]byte{})
		clients = append(clients, c)
		peers = append(peers, p)
	}
	// Keep 16 DNS requests pending concurrently across both transports.
	q := dnsTestQuery(1)
	var dnsClients, dnsPeers []net.Conn
	for i := 0; i < 16; i++ {
		var c net.Conn
		var e error
		if i%2 == 0 {
			c, e = net.DialTimeout("udp4", udp.LocalAddr().String(), time.Second)
		} else {
			c, e = net.DialTimeout("tcp4", tcp.Addr().String(), time.Second)
		}
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { c.Close() })
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		wire := q
		if i%2 != 0 {
			wire = append([]byte{0, byte(len(q))}, q...)
		}
		if e = writeFull(c, wire); e != nil {
			t.Fatal(e)
		}
		dnsClients = append(dnsClients, c)
		dnsPeers = append(dnsPeers, accept())
	}
	for _, p := range dnsPeers {
		req := append([]byte{5, 0xf0, 0, 3, 11}, "example.com"...)
		req = append(req, 0, 0)
		mockGatewayRequest(t, p, req, [4]byte{93, 184, 216, 34})
	}
	for i, c := range dnsClients {
		buf := make([]byte, len(q)+16)
		if i%2 != 0 {
			var size [2]byte
			if _, e := io.ReadFull(c, size[:]); e != nil || int(binary.BigEndian.Uint16(size[:])) != len(buf) {
				t.Fatal("DNS TCP length", e)
			}
		}
		if _, e := io.ReadFull(c, buf); e != nil || !bytes.Equal(buf[len(buf)-4:], []byte{93, 184, 216, 34}) {
			t.Fatal("DNS reply", e)
		}
	}
	for i, c := range clients {
		if e := writeFull(c, []byte("ping")); e != nil {
			t.Fatal(e)
		}
		b := make([]byte, 4)
		if _, e := io.ReadFull(peers[i], b); e != nil || string(b) != "ping" {
			t.Fatal("TCP interrupted", e)
		}
	}
	cancel()
	for i := 0; i < 2; i++ {
		select {
		case e := <-done:
			if e != nil {
				t.Fatal(e)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("relay cleanup blocked")
		}
	}
}
