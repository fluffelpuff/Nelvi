package runtimeprovider

import (
	"bufio"
	"io"
	"nelvi/internal/ws"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNativeStreamProxyBinaryAndCredentialBoundary(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fixed/stream" || r.Header.Get("Authorization") != "Bearer private" || r.Header.Get("Cookie") != "" || r.Header.Get("Origin") != "" || r.Header.Get("X-Nelvi-User-ID") != "" || r.URL.RawQuery != "" {
			t.Error("unsafe upstream request")
			http.Error(w, "denied", 403)
			return
		}
		c, e := ws.UpgradeBinary(w, r, ws.OriginPolicy{AllowMissingOrigin: true})
		if e != nil {
			t.Error(e)
			return
		}
		defer c.Close()
		b, e := c.ReadBinary()
		if e != nil {
			t.Error(e)
			return
		}
		if e = c.WriteBinary(b); e != nil {
			t.Error(e)
		}
	}))
	defer upstream.Close()
	proxy, e := NativeStreamProxy(upstream.URL, "/fixed/stream", "Bearer private", nil)
	if e != nil {
		t.Fatal(e)
	}
	server := httptest.NewServer(proxy)
	defer server.Close()
	conn, e := net.Dial("tcp", strings.TrimPrefix(server.URL, "http://"))
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	_, e = io.WriteString(conn, "GET /ignored HTTP/1.1\r\nHost: example\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Protocol: binary\r\nCookie: session=secret\r\nAuthorization: Bearer browser\r\nOrigin: https://example\r\nX-Nelvi-User-ID: fake\r\n\r\n")
	if e != nil {
		t.Fatal(e)
	}
	reader := bufio.NewReader(conn)
	res, e := http.ReadResponse(reader, &http.Request{Method: "GET"})
	if e != nil {
		t.Fatal(e)
	}
	if res.StatusCode != 101 || res.Header.Get("Sec-WebSocket-Protocol") != "binary" {
		t.Fatalf("handshake %v", res.Status)
	}
	// Masked binary payload, including NUL and invalid UTF-8.
	data := []byte{0, 0xff, 0x81, 0x12}
	frame := []byte{0x82, 0x84, 1, 2, 3, 4}
	for i, b := range data {
		frame = append(frame, b^byte(i+1))
	}
	if _, e = conn.Write(frame); e != nil {
		t.Fatal(e)
	}
	reply := make([]byte, 6)
	if _, e = io.ReadFull(reader, reply); e != nil {
		t.Fatal(e)
	}
	if reply[0] != 0x82 || reply[1] != 4 || string(reply[2:]) != string(data) {
		t.Fatalf("binary reply %x", reply)
	}
}
