package networkgateway

import (
	"context"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestNativeGatewayPrivateDNSLease(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for _, allowed := range []bool{false, true} {
		l := newNativeEgressLease(ctx, func(context.Context, string) (net.Conn, error) {
			t.Error("DNS unexpectedly dialed TCP")
			return nil, context.Canceled
		})
		if allowed {
			l.resolve = func(_ context.Context, host string) (netip.Addr, error) {
				if host != "example.com" {
					t.Error(host)
				}
				return netip.MustParseAddr("93.184.216.34"), nil
			}
		}
		a, b := net.Pipe()
		_ = a.SetDeadline(time.Now().Add(time.Second))
		done := make(chan error, 1)
		go func() { done <- l.ServeSOCKS(b) }()
		if _, e := a.Write([]byte{5, 1, 0}); e != nil {
			t.Fatal(e)
		}
		var g [2]byte
		if _, e := io.ReadFull(a, g[:]); e != nil || g != [2]byte{5, 0} {
			t.Fatal(g, e)
		}
		req := []byte{5, 0xf0, 0, 3, 11}
		req = append(req, "example.com"...)
		req = append(req, 0, 0)
		if allowed {
			if _, e := a.Write(req); e != nil {
				t.Fatal(e)
			}
		} else {
			if _, e := a.Write(req[:4]); e != nil {
				t.Fatal(e)
			}
		}
		var reply [10]byte
		if _, e := io.ReadFull(a, reply[:]); e != nil {
			t.Fatal(e)
		}
		if allowed {
			if reply != [10]byte{5, 0, 0, 1, 93, 184, 216, 34, 0, 0} {
				t.Fatal(reply)
			}
		} else if reply[1] != 7 {
			t.Fatal("non-session DNS permitted", reply)
		}
		a.Close()
		l.Close()
		if e := <-done; allowed != (e == nil) {
			t.Fatal(e)
		}
	}
}
