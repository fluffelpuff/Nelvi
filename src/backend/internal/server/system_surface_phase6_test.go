package server

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Phase 6 exercises an actual (untrusted until distribution-pinned) NService
// fixture through the SAME reverse-proxy implementation used by Core. It does
// not substitute for a real Docker/HTTPS/browser/NAR provenance acceptance run.
func startSystemSurfaceFixture(t *testing.T) string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js not installed for opt-in system Surface smoke")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	root, err := filepath.Abs("../../../examples/nservice/system-surface")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "main.mjs")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, node, "main.mjs")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), fmt.Sprintf("NELVI_SERVICE_API_PORT=%d", port))
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = cmd.Wait() })
	origin := fmt.Sprintf("http://127.0.0.1:%d", port)
	for tries := 0; tries < 100; tries++ {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return origin
		}
		time.Sleep(35 * time.Millisecond)
	}
	t.Fatalf("system Surface fixture did not listen: %s", output.String())
	return ""
}

func TestSystemSurfacePhase6RealFixtureHTTPAndWebSocket(t *testing.T) {
	upstream := startSystemSurfaceFixture(t)
	target, err := url.Parse(upstream)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	proxy := surfaceReverseProxy(target, "/ui/", false, transport)
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/view/" {
			proxy.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/asset/") {
			surfaceReverseProxy(target, "/ui/"+strings.TrimPrefix(r.URL.Path, "/asset/"), false, transport).ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/socket" {
			surfaceReverseProxy(target, "/ui/socket", true, transport).ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	}))
	defer bridge.Close()
	req, _ := http.NewRequest("GET", bridge.URL+"/view/", nil)
	req.Header.Set("Cookie", "workspace=SECRET")
	req.Header.Set("Authorization", "Bearer workspace-secret")
	req.Header.Set("Origin", "https://workspace.example.test")
	resp, err := bridge.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	html, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || !bytes.Contains(html, []byte("Nelvi System-Surface-Smoke")) || bytes.Contains(html, []byte("workspace-secret")) {
		t.Fatalf("surface index invalid: %d %s", resp.StatusCode, html)
	}
	asset, err := bridge.Client().Get(bridge.URL + "/asset/smoke.js")
	if err != nil {
		t.Fatal(err)
	}
	script, err := io.ReadAll(asset.Body)
	_ = asset.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if asset.StatusCode != 200 || !bytes.Contains(script, []byte("nelvi.system-surface/v1")) {
		t.Fatalf("JS asset broken: %d %s", asset.StatusCode, script)
	}
	redirect, err := bridge.Client().Get(bridge.URL + "/asset/redirect")
	if err != nil {
		t.Fatal(err)
	}
	_ = redirect.Body.Close()
	if redirect.StatusCode != http.StatusBadGateway || redirect.Header.Get("Location") != "" {
		t.Fatalf("external redirect escaped proxy: %d %+v", redirect.StatusCode, redirect.Header)
	}

	u, _ := url.Parse(bridge.URL)
	conn, err := net.DialTimeout("tcp", u.Host, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, err = fmt.Fprintf(conn, "GET /socket HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\nOrigin: https://surface.example.test\r\nCookie: secret=blocked\r\n\r\n", u.Host)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	reader := bufio.NewReader(conn)
	handshake, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	if handshake.StatusCode != 101 || handshake.Header.Get("Set-Cookie") != "" {
		t.Fatalf("bad websocket upgrade: %d %+v", handshake.StatusCode, handshake.Header)
	}
	// A masked browser-to-service frame with the original smoke payload.
	frame := append([]byte{0x81, 0x84, 1, 2, 3, 4}, []byte{'p' ^ 1, 'i' ^ 2, 'n' ^ 3, 'g' ^ 4}...)
	if _, err := conn.Write(frame); err != nil {
		t.Fatal(err)
	}
	header := make([]byte, 2)
	if _, err := io.ReadFull(reader, header); err != nil {
		t.Fatal(err)
	}
	if header[0] != 0x81 || header[1] != 4 {
		t.Fatalf("invalid WebSocket echo header: %v", header)
	}
	pong := make([]byte, 4)
	if _, err := io.ReadFull(reader, pong); err != nil {
		t.Fatal(err)
	}
	if string(pong) != "pong" {
		t.Fatalf("unexpected WebSocket reply: %q", pong)
	}
}

func TestSystemSurfacePhase6NegativeRoutesAndOrigins(t *testing.T) {
	for _, part := range []string{"../private", "x/../../private", "/absolute", "//evil", "a\\private", "a\nprivate", "a//b", "a/%2e%2e/private"} {
		if validSurfaceRoutePart(part) {
			t.Fatalf("untrusted URL path accepted: %q", part)
		}
	}
	origins := systemUIOrigins{Workspace: "https://workspace.example.test", Surface: "https://surface.example.test"}
	for _, origin := range []string{"", origins.Workspace, "null", "https://surface.example.test.evil.test", "http://surface.example.test", "https://other.example.test"} {
		req := httptest.NewRequest(http.MethodGet, "https://surface.example.test/_nelvi/system-ui/view/route/socket", nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if surfaceRequestOriginAllowed(req, origins, true) {
			t.Errorf("WebSocket origin accepted: %q", origin)
		}
	}
	if !surfaceRequestOriginAllowed(httptest.NewRequest("GET", "https://surface.example.test/resource", nil), origins, false) {
		t.Fatal("safe GET unexpectedly denied")
	}
}
