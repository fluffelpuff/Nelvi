package networkgateway

import (
	"context"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func nativeTestWrite(t *testing.T, c net.Conn, b []byte) {
	t.Helper()
	if _, err := c.Write(b); err != nil {
		t.Fatal(err)
	}
}
func nativeTestRead(t *testing.T, c net.Conn, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := io.ReadFull(c, b); err != nil {
		t.Fatal(err)
	}
	return b
}
func nativeTestHello(t *testing.T, c net.Conn) {
	t.Helper()
	nativeTestWrite(t, c, []byte{5, 1, 0})
	if string(nativeTestRead(t, c, 2)) != "\x05\x00" {
		t.Fatal("wrong handshake")
	}
}
func nativeTestDomain(name string, port uint16) []byte {
	return append(append([]byte{5, 1, 0, 3, byte(len(name))}, []byte(name)...), byte(port>>8), byte(port))
}
func TestNativeSOCKSRelayAndCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	remote, upstream := net.Pipe()
	defer remote.Close()
	_ = remote.SetDeadline(time.Now().Add(3 * time.Second))
	lease := newNativeEgressLease(ctx, func(_ context.Context, authority string) (net.Conn, error) {
		if authority != "public.example.com:443" {
			t.Errorf("wrong target %q", authority)
		}
		return upstream, nil
	})
	defer lease.Close()
	client, stream := net.Pipe()
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(3 * time.Second))
	done := make(chan error, 1)
	go func() { done <- lease.ServeSOCKS(stream) }()
	nativeTestHello(t, client)
	nativeTestWrite(t, client, nativeTestDomain("public.example.com", 443))
	if nativeTestRead(t, client, 10)[1] != 0 {
		t.Fatal("connect failed")
	}
	go func() { _, _ = remote.Write([]byte("response")) }()
	if string(nativeTestRead(t, client, 8)) != "response" {
		t.Fatal("response not relayed")
	}
	go func() { _, _ = client.Write([]byte("request")) }()
	if string(nativeTestRead(t, remote, 7)) != "request" {
		t.Fatal("request not relayed")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancel did not terminate both relay workers")
	}
	if _, err := client.Read(make([]byte, 1)); err == nil {
		t.Fatal("client still open")
	}
	if _, err := remote.Read(make([]byte, 1)); err == nil {
		t.Fatal("upstream still open")
	}
}
func TestNativeSOCKSRejectsPrivateAndUnsupported(t *testing.T) {
	policy := &NativePublicEgress{resolver: &nativeTestResolver{answers: []netip.Addr{netip.MustParseAddr("10.0.0.8")}}, denied: []netip.Prefix{netip.MustParsePrefix("8.8.8.0/24")}}
	lease, err := NewNativeEgressLease(context.Background(), policy)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	for _, tc := range []struct {
		name    string
		request []byte
		reply   byte
	}{
		{"loopback", []byte{5, 1, 0, 1, 127, 0, 0, 1, 0, 80}, 2},
		{"DNS internal", nativeTestDomain("public.example.com", 443), 2},
		{"infra public", []byte{5, 1, 0, 1, 8, 8, 8, 8, 1, 187}, 2},
		{"port", nativeTestDomain("public.example.com", 22), 2},
		{"UDP", []byte{5, 3, 0, 1}, 7}, {"BIND", []byte{5, 2, 0, 1}, 7}, {"IPv6", []byte{5, 1, 0, 4}, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, stream := net.Pipe()
			defer client.Close()
			_ = client.SetDeadline(time.Now().Add(time.Second))
			done := make(chan error, 1)
			go func() { done <- lease.ServeSOCKS(stream) }()
			nativeTestHello(t, client)
			nativeTestWrite(t, client, tc.request)
			if nativeTestRead(t, client, 10)[1] != tc.reply {
				t.Fatal("wrong failure reply")
			}
			if err := <-done; err == nil {
				t.Fatal("request accepted")
			}
		})
	}
}
func TestNativeSOCKSRevokesIncompleteHandshake(t *testing.T) {
	l := newNativeEgressLease(context.Background(), func(context.Context, string) (net.Conn, error) { t.Error("unexpected dial"); return nil, io.EOF })
	defer l.Close()
	c, s := net.Pipe()
	defer c.Close()
	done := make(chan error, 1)
	go func() { done <- l.ServeSOCKS(s) }()
	nativeTestWrite(t, c, []byte{5})
	l.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("unexpected success")
		}
	case <-time.After(time.Second):
		t.Fatal("handshake survived revocation")
	}
}
func TestNativeSOCKSRejectsUnauthenticatedMethodMismatch(t *testing.T) {
	l := newNativeEgressLease(context.Background(), func(context.Context, string) (net.Conn, error) { t.Error("unexpected dial"); return nil, io.EOF })
	defer l.Close()
	c, s := net.Pipe()
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(time.Second))
	done := make(chan error, 1)
	go func() { done <- l.ServeSOCKS(s) }()
	nativeTestWrite(t, c, []byte{5, 1, 2})
	if string(nativeTestRead(t, c, 2)) != "\x05\xff" {
		t.Fatal("unsupported method accepted")
	}
	if err := <-done; err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatal(err)
	}
}

func TestNativeSOCKSConcurrentTrafficAndDNSWithoutBudgets(t *testing.T) {
	l := newNativeEgressLease(context.Background(), func(context.Context, string) (net.Conn, error) {
		a, b := net.Pipe()
		go func() { defer b.Close(); _, _ = io.Copy(b, b) }()
		return a, nil
	})
	defer l.Close()
	l.resolve = func(context.Context, string) (netip.Addr, error) { return netip.MustParseAddr("1.1.1.1"), nil }
	open := func(req []byte) (net.Conn, <-chan error) {
		c, s := net.Pipe()
		t.Cleanup(func() { c.Close() })
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		done := make(chan error, 1)
		go func() { done <- l.ServeSOCKS(s) }()
		nativeTestHello(t, c)
		nativeTestWrite(t, c, req)
		if nativeTestRead(t, c, 10)[1] != 0 {
			t.Fatal("authorized connection rejected")
		}
		return c, done
	}
	var clients []net.Conn
	var results []<-chan error
	for i := 0; i < 24; i++ {
		c, d := open(nativeTestDomain("public.example.com", 443))
		clients = append(clients, c)
		results = append(results, d)
	}
	req := nativeTestDomain("public.example.com", 0)
	req[1] = 0xf0
	for i := 0; i < 150; i++ {
		c, d := open(req)
		c.Close()
		if e := <-d; e != nil {
			t.Fatal(e)
		}
	}
	for _, c := range clients {
		nativeTestWrite(t, c, []byte("ping"))
		if string(nativeTestRead(t, c, 4)) != "ping" {
			t.Fatal("stream interrupted")
		}
	}
	l.Close()
	for i, d := range results {
		select {
		case <-d:
		case <-time.After(time.Second):
			t.Fatal("stream survived revocation")
		}
		if _, e := clients[i].Read(make([]byte, 1)); e == nil {
			t.Fatal("revoked stream still open")
		}
	}
}
