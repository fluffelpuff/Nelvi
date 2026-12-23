package ws

import (
	"bufio"
	"errors"
	"net"
	"net/http/httptest"
	"testing"
	"time"
)

func TestOriginPolicy(t *testing.T) {
	request := httptest.NewRequest("GET", "http://127.0.0.1:8080/ws", nil)
	request.Host = "127.0.0.1:8080"
	request.Header.Set("Origin", "http://127.0.0.1:8080")
	if !originAllowed(request, OriginPolicy{}) {
		t.Fatal("same origin should be accepted")
	}

	request.Header.Set("Origin", "tauri://localhost")
	if originAllowed(request, OriginPolicy{}) {
		t.Fatal("unlisted desktop origin accepted")
	}
	if !originAllowed(request, OriginPolicy{AllowedOrigins: []string{"tauri://localhost"}}) {
		t.Fatal("listed desktop origin rejected")
	}

	request.Header.Set("Origin", "file://")
	if originAllowed(request, OriginPolicy{}) {
		t.Fatal("unlisted file desktop origin accepted")
	}
	if !originAllowed(request, OriginPolicy{AllowedOrigins: []string{"file://"}}) {
		t.Fatal("exact allowlisted file desktop origin rejected")
	}

	// The official native app origin must only pass when the canonical server
	// supplies its exact allowlist entry. Never weaken originAllowed generally.
	request.Header.Set("Origin", "nelvi://app")
	if originAllowed(request, OriginPolicy{}) {
		t.Fatal("native origin was accepted without explicit allowlisting")
	}
	if !originAllowed(request, OriginPolicy{AllowedOrigins: []string{"nelvi://app"}}) {
		t.Fatal("official Nelvi native origin was rejected despite allowlisting")
	}
	request.Header.Set("Origin", "https://untrusted.example")
	if originAllowed(request, OriginPolicy{AllowedOrigins: []string{"nelvi://app"}}) {
		t.Fatal("browser origin was accepted as native")
	}
	request.Header.Set("Origin", "nelvi://untrusted")
	if originAllowed(request, OriginPolicy{AllowedOrigins: []string{"nelvi://app"}}) {
		t.Fatal("other native origin accepted")
	}

	request.Header.Del("Origin")
	if originAllowed(request, OriginPolicy{AllowMissingOrigin: false}) {
		t.Fatal("missing origin accepted against policy")
	}
	if !originAllowed(request, OriginPolicy{AllowMissingOrigin: true}) {
		t.Fatal("native client without origin rejected")
	}
}

func TestFailedWriteClosesConnection(t *testing.T) {
	server, peer := net.Pipe()
	c := &Conn{conn: server, reader: bufio.NewReader(server), writer: bufio.NewWriter(server)}
	// A failed write may have put half a frame on the wire, so the
	// connection must not be reused for the next frame.
	_ = peer.Close()
	if err := c.WriteText([]byte("hello")); err == nil {
		t.Fatal("write to a closed peer succeeded")
	}
	if err := c.WriteText([]byte("again")); !errors.Is(err, ErrClosed) {
		t.Fatalf("write after a failed write = %v, want ErrClosed", err)
	}
}

func TestReadTimeoutEndsSilentConnection(t *testing.T) {
	server, peer := net.Pipe()
	defer peer.Close()
	c := &Conn{conn: server, reader: bufio.NewReader(server), writer: bufio.NewWriter(server)}
	c.SetReadTimeout(20 * time.Millisecond)
	started := time.Now()
	if _, err := c.ReadText(); err == nil {
		t.Fatal("silent connection did not time out")
	}
	if time.Since(started) > time.Second {
		t.Fatalf("read timeout ignored: %s", time.Since(started))
	}
}
