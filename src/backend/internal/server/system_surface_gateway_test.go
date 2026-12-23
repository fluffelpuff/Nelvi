package server

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"nelvi/internal/config"
	"nelvi/internal/distribution"
)

func TestSystemSurfaceTransportOriginsAreSeparateAndHTTPS(t *testing.T) {
	cases := []struct {
		ws, ui string
		want   bool
	}{
		{"https://workspace.example.test", "https://surface.example.test", true},
		{"https://workspace.example.test", "https://workspace.example.test", false},
		{"http://localhost:8080", "http://surface.localhost:8080", false},
		{"https://workspace.example.test", "http://surface.example.test", false},
		{"https://workspace.example.test", "https://surface.example.test/a", false},
		{"https://workspace.example.test", "https://a@surface.example.test", false},
		{"https://workspace.example.test", "https://surface.example.test/?q=1", false},
	}
	for _, tt := range cases {
		_, ok := configuredSystemUIOrigins(config.Config{WorkspacePublicOrigin: tt.ws, SystemUIOrigin: tt.ui})
		if ok != tt.want {
			t.Errorf("origins %s %s enabled=%v, want %v", tt.ws, tt.ui, ok, tt.want)
		}
	}
}
func TestSystemSurfaceGatewayFailsClosedWithoutTrustAndOrigin(t *testing.T) {
	s, _, _ := fileTestServer(t)
	s.cfg.SystemUIOrigin = "https://surface.example.test"
	s.cfg.WorkspacePublicOrigin = "https://workspace.example.test"
	for _, tt := range []struct {
		host, route, method string
		want                int
	}{
		{"workspace.example.test", systemSurfaceGatewayPrefix + "bootstrap", "POST", 404},
		{"surface.example.test", systemSurfaceGatewayPrefix + "bootstrap", "GET", 403},
		{"surface.example.test", systemSurfaceGatewayPrefix + "view/" + strings.Repeat("a", 64) + "/", "GET", 403},
		{"surface.example.test", systemSurfaceGatewayPrefix + "view/" + strings.Repeat("a", 64) + "/../secret", "GET", http.StatusTemporaryRedirect},
	} {
		req := httptest.NewRequest(tt.method, "https://"+tt.host+tt.route, nil)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != tt.want {
			t.Errorf("%s %s: got %d expected %d", tt.method, tt.route, rec.Code, tt.want)
		}
	}
}
func TestSurfaceCookieAndMethodPolicies(t *testing.T) {
	if !surfaceMethodAllowed(distribution.SystemUISurface{}, "GET") || surfaceMethodAllowed(distribution.SystemUISurface{}, "POST") || !surfaceMethodAllowed(distribution.SystemUISurface{Methods: []string{"POST"}}, "POST") {
		t.Fatal("surface method policy broken")
	}
	if !validSurfaceRoutePart("bundle.js") || !validSurfaceRoutePart("assets/editor/app.js") || validSurfaceRoutePart("../secret") || validSurfaceRoutePart("a//b") || validSurfaceRoutePart("/etc/passwd") {
		t.Fatal("path policy broken")
	}
	s := &Server{systemSurfaceSessions: map[string]systemSurfaceSession{"x": {ID: "x", RouteID: strings.Repeat("1", 64), CookieHash: surfaceCookieHash(strings.Repeat("2", 64)), ExpiresAt: time.Now().Add(time.Minute)}}}
	if _, ok, err := s.authorizeSystemSurfaceCookie(context.Background(), strings.Repeat("1", 64), strings.Repeat("3", 64)); err != nil || ok {
		t.Fatal("invalid cookie accepted")
	}
	urlVal, _ := url.Parse("http://127.0.0.1:8080")
	dial := restrictedSurfaceDial(urlVal.Host)
	if _, err := dial(context.Background(), "tcp", "evil.example.test:9999"); err == nil {
		t.Fatal("unexpected dial permitted")
	}
}

var _ = http.MethodGet

func TestSystemSurfaceReverseProxyFiltersHeadersAndRedirects(t *testing.T) {
	var sawPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawPath = r.URL.RequestURI()
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Nelvi-Service-Token") != "" || r.Header.Get("X-Forwarded-Host") != "" || r.Header.Get("Origin") != "" {
			t.Errorf("client credentials reached upstream: %+v", r.Header)
		}
		if r.URL.Path == "/ui/go" {
			http.Redirect(w, r, "https://evil.example.test", 302)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Set-Cookie", "upstream=malicious")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Content-Security-Policy", "default-src *")
		_, _ = w.Write([]byte("<h1>safe</h1>"))
	}))
	defer upstream.Close()
	target, _ := url.Parse(upstream.URL)
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	proxy := surfaceReverseProxy(target, "/ui/index.html", false, transport)
	req := httptest.NewRequest("GET", "http://surface.example.test/view/index.html?z=1", nil)
	req.Header.Set("Cookie", "user=supersecret")
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("X-Nelvi-Service-Token", "hidden")
	req.Header.Set("X-Forwarded-Host", "evil.example.test")
	req.Header.Set("Origin", "https://evil.example.test")
	rec := httptest.NewRecorder()
	proxy.ServeHTTP(rec, req)
	if rec.Code != 200 || sawPath != "/ui/index.html?z=1" || rec.Header().Get("Set-Cookie") != "" || rec.Header().Get("Access-Control-Allow-Origin") != "" || rec.Header().Get("Content-Security-Policy") != "" {
		t.Fatalf("unsafe surface response: %d %#v %s", rec.Code, rec.Header(), sawPath)
	}
	proxy = surfaceReverseProxy(target, "/ui/go", false, transport)
	rr := httptest.NewRecorder()
	proxy.ServeHTTP(rr, httptest.NewRequest("GET", "http://surface.example.test/view/go", nil))
	if rr.Code != 502 || rr.Header().Get("Location") != "" {
		t.Fatalf("unsafe redirect escaped: %d %+v", rr.Code, rr.Header())
	}
}

func TestSystemSurfaceWebSocketUpgradePreservesHandshakeNotCookies(t *testing.T) {
	const key = "dGhlIHNhbXBsZSBub25jZQ=="
	accepted := make(chan bool, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		accepted <- r.URL.Path == "/ui/socket" && r.Header.Get("Upgrade") == "websocket" && r.Header.Get("Sec-WebSocket-Key") == key && r.Header.Get("Sec-WebSocket-Version") == "13" && strings.HasPrefix(r.Header.Get("Origin"), "http://127.0.0.1:") && r.Header.Get("Cookie") == ""
		h, ok := w.(http.Hijacker)
		if !ok {
			t.Error("missing hijacker")
			return
		}
		conn, buf, err := h.Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		hash := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		_, _ = fmt.Fprintf(buf, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\nSet-Cookie: attacker=1\r\n\r\n", base64.StdEncoding.EncodeToString(hash[:]))
		_ = buf.Flush()
		_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		tmp := make([]byte, 1)
		_, _ = conn.Read(tmp)
	}))
	defer upstream.Close()
	target, _ := url.Parse(upstream.URL)
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	proxySrv := httptest.NewServer(surfaceReverseProxy(target, "/ui/socket", true, transport))
	defer proxySrv.Close()
	pu, _ := url.Parse(proxySrv.URL)
	conn, err := net.DialTimeout("tcp", pu.Host, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = fmt.Fprintf(conn, "GET /socket HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\nOrigin: https://surface.example.test\r\nCookie: session=SECRET\r\n\r\n", pu.Host, key)
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 101 || len(response.Header.Values("Set-Cookie")) != 0 {
		t.Fatalf("WebSocket upgrade not secure: %d %+v", response.StatusCode, response.Header)
	}
	if !<-accepted {
		t.Fatal("WebSocket handshake missing its required private-service fields")
	}
}

func TestSystemSurfaceWebSocketOriginAndSlotBounds(t *testing.T) {
	origins := systemUIOrigins{Workspace: "https://workspace.example.test", Surface: "https://surface.example.test"}
	for _, tt := range []struct {
		method    string
		origin    string
		websocket bool
		want      bool
	}{
		{"GET", origins.Surface, true, true},
		{"GET", origins.Workspace, true, false},
		{"GET", "", true, false},
		{"POST", origins.Surface, true, false},
		{"GET", "https://surface.example.test.evil.test", true, false},
		{"POST", origins.Surface, false, true},
		{"POST", origins.Workspace, false, false},
		{"GET", "", false, true},
	} {
		r := httptest.NewRequest(tt.method, "https://surface.example.test/_nelvi/system-ui/view/resource", nil)
		if tt.origin != "" {
			r.Header.Set("Origin", tt.origin)
		}
		if got := surfaceRequestOriginAllowed(r, origins, tt.websocket); got != tt.want {
			t.Fatalf("origin policy method=%s origin=%s ws=%v got=%v want=%v", tt.method, tt.origin, tt.websocket, got, tt.want)
		}
	}
	s := &Server{}
	const route = "surface-route"
	for i := 0; i < 8; i++ {
		if !s.acquireSystemSurfaceWS(route) {
			t.Fatalf("allowed WS %d denied", i)
		}
	}
	if s.acquireSystemSurfaceWS(route) {
		t.Fatal("WS limit exceeded")
	}
	s.releaseSystemSurfaceWS(route)
	if !s.acquireSystemSurfaceWS(route) {
		t.Fatal("WS slot not released")
	}
	for i := 0; i < 8; i++ {
		s.releaseSystemSurfaceWS(route)
	}
	if len(s.systemSurfaceWSCount) != 0 {
		t.Fatal("stale WS counter")
	}
}
