package server

import "context"

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nelvi/internal/config"
	"nelvi/internal/store"
)

func TestIngressClientIPRequiresGatewaySecret(t *testing.T) {
	s := &Server{cfg: config.Config{IngressProxySecret: strings.Repeat("a", 64)}}
	r := httptest.NewRequest("GET", "http://workspace.example/ws", nil)
	r.RemoteAddr = "10.0.0.2:5432"
	r.Header.Set(ingressClientIPHeader, "198.51.100.4")
	r.Header.Set("X-Forwarded-For", "203.0.113.9")
	if got := s.clientIP(r); got != "10.0.0.2" {
		t.Fatalf("untrusted forwarding accepted: %s", got)
	}
	r.Header.Set(ingressProxySecretHeader, strings.Repeat("a", 64))
	if got := s.clientIP(r); got != "198.51.100.4" {
		t.Fatalf("gateway address lost: %s", got)
	}
	r.Header.Add(ingressClientIPHeader, "203.0.113.9")
	if got := s.clientIP(r); got != "10.0.0.2" {
		t.Fatalf("ambiguous gateway address accepted: %s", got)
	}
}

func TestBrowserOriginCannotClaimDesktopCredential(t *testing.T) {
	if clientKindAllowedForOrigin("desktop", "https://workspace.example") || clientKindAllowedForOrigin("service", "https://workspace.example") || clientKindAllowedForOrigin("desktop", "null") || clientKindAllowedForOrigin("desktop", "") {
		t.Fatal("browser origin claimed native credential")
	}
	if !clientKindAllowedForOrigin("web", "https://workspace.example") || !clientKindAllowedForOrigin("desktop", "nelvi://app") {
		t.Fatal("valid client kind rejected")
	}
}

func TestAuthAttemptLimitSurvivesNewConnection(t *testing.T) {
	l, err := newAuthAttemptLimiter(config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		allowed, err := l.allow("login", "admin", "198.51.100.5")
		if err != nil || !allowed {
			t.Fatalf("attempt %d denied: %v", i, err)
		}
	}
	allowed, err := l.allow("login", "admin", "198.51.100.5")
	if err != nil || allowed {
		t.Fatalf("new connection refilled account budget: %v %v", allowed, err)
	}
	allowed, err = l.allow("login", "another-user", "198.51.100.6")
	if err != nil || !allowed {
		t.Fatalf("independent account denied: %v %v", allowed, err)
	}
}

func TestWebTicketIsOneUseAndHostBound(t *testing.T) {
	var tickets webSessionTickets
	id, err := tickets.issue("opaque-session", "workspace.example")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := tickets.consume(id, "attacker.example"); ok {
		t.Fatal("cross-host ticket accepted")
	}
	if _, ok := tickets.consume(id, "workspace.example"); ok {
		t.Fatal("consumed ticket reused")
	}
	id, err = tickets.issue("opaque-session", "workspace.example")
	if err != nil {
		t.Fatal(err)
	}
	if token, ok := tickets.consume(id, "workspace.example"); !ok || token != "opaque-session" {
		t.Fatal("valid ticket rejected")
	}
}

func TestWebSessionExchangeSetsHttpOnlyCookie(t *testing.T) {
	db, _, err := store.Open(t.TempDir(), "admin", "LongSecurePassword123!")
	if err != nil {
		t.Fatal(err)
	}
	user, ok, readErr88 := db.Authenticate(context.Background(), "admin", "LongSecurePassword123!")
	if readErr88 != nil {
		t.Fatal(readErr88)
	}
	if !ok {
		t.Fatal("bootstrap administrator missing")
	}
	token, _, err := db.CreateSession(context.Background(), user.ID, "web-test", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{store: db, cfg: config.Config{WorkspacePublicOrigin: "https://workspace.example"}}
	ticket, err := s.webTickets.issue(token, "workspace.example")
	if err != nil {
		t.Fatal(err)
	}
	post := func(origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "https://workspace.example/_nelvi/auth/web-session", strings.NewReader(`{"ticket":"`+ticket+`"}`))
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		s.handleWebSession(w, r)
		return w
	}
	if w := post("https://attacker.example"); w.Code != 403 {
		t.Fatalf("cross-origin exchange: %d", w.Code)
	}
	w := post("https://workspace.example")
	if w.Code != 204 || !strings.Contains(w.Header().Get("Set-Cookie"), "HttpOnly") || !strings.Contains(w.Header().Get("Set-Cookie"), "Secure") || !strings.Contains(w.Header().Get("Set-Cookie"), "SameSite=Strict") {
		t.Fatalf("unsafe browser cookie: %d %s", w.Code, w.Header().Get("Set-Cookie"))
	}
	if w := post("https://workspace.example"); w.Code != 401 {
		t.Fatalf("ticket reused: %d", w.Code)
	}
}
