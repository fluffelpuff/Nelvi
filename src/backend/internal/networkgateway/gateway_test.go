package networkgateway

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func localTarget(t *testing.T, rawURL string, methods ...string) Target {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(u.Port())
	return Target{Host: u.Hostname(), Schemes: []string{u.Scheme}, Ports: []int{port}, Methods: methods, AllowPrivate: true, RateLimitPerMinute: 100, MaxResponseBytes: 1024}
}

func TestGatewaySecretInjectionAndResponse(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer top-secret" {
			t.Fatalf("authorization=%q", got)
		}
		if got := r.Header.Get("User-Agent"); got != userAgent {
			t.Fatalf("user-agent=%q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Set-Cookie", "should-not-return=1")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	gateway := New(Config{Timeout: 2 * time.Second, MaxResponseBytes: 1024, RateLimitPerMinute: 100})
	policy := Policy{ConsumerKind: "app", ConsumerID: "example.app", Targets: []Target{localTarget(t, upstream.URL, http.MethodGet)}}
	response, audit, err := gateway.Do(context.Background(), policy, Request{Method: http.MethodGet, URL: upstream.URL, SecretHeaders: []SecretHeader{{Name: "Authorization", Reference: "secret://one", Prefix: "Bearer "}}}, func(_ context.Context, binding SecretHeader) ([]byte, error) {
		if binding.Reference != "secret://one" {
			t.Fatalf("reference=%q", binding.Reference)
		}
		return []byte("top-secret"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if response.Status != http.StatusOK || audit.SecretCount != 1 {
		t.Fatalf("response=%+v audit=%+v", response, audit)
	}
	decoded, _ := base64.StdEncoding.DecodeString(response.BodyBase64)
	if string(decoded) != `{"ok":true}` {
		t.Fatalf("body=%q", decoded)
	}
	if _, ok := response.Headers["Set-Cookie"]; ok {
		t.Fatal("Set-Cookie leaked to response")
	}
}

func TestGatewayBlocksPrivateByDefault(t *testing.T) {
	gateway := New(Config{})
	policy := Policy{ConsumerKind: "system", ConsumerID: "admin", Targets: []Target{{Host: "127.0.0.1", Schemes: []string{"http"}, Ports: []int{80}, Methods: []string{"GET"}}}}
	_, _, err := gateway.Do(context.Background(), policy, Request{Method: "GET", URL: "http://127.0.0.1/"}, nil)
	if ErrorCode(err) != "NETWORK_PRIVATE_TARGET_BLOCKED" {
		t.Fatalf("err=%v code=%s", err, ErrorCode(err))
	}
}

func TestGatewayRejectsUnlistedRedirect(t *testing.T) {
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("unexpected")) }))
	defer destination.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, destination.URL, http.StatusFound) }))
	defer source.Close()

	gateway := New(Config{Timeout: 2 * time.Second})
	policy := Policy{ConsumerKind: "system", ConsumerID: "admin", Targets: []Target{localTarget(t, source.URL, "GET")}}
	_, _, err := gateway.Do(context.Background(), policy, Request{Method: "GET", URL: source.URL}, nil)
	if ErrorCode(err) != "NETWORK_TARGET_NOT_ALLOWED" {
		t.Fatalf("err=%v code=%s", err, ErrorCode(err))
	}
}

func TestGatewayRateLimit(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) }))
	defer upstream.Close()
	target := localTarget(t, upstream.URL, "GET")
	target.RateLimitPerMinute = 1
	gateway := New(Config{Timeout: 2 * time.Second})
	policy := Policy{ConsumerKind: "system", ConsumerID: "rate-test", Targets: []Target{target}}
	if _, _, err := gateway.Do(context.Background(), policy, Request{Method: "GET", URL: upstream.URL}, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := gateway.Do(context.Background(), policy, Request{Method: "GET", URL: upstream.URL}, nil); ErrorCode(err) != "NETWORK_RATE_LIMITED" {
		t.Fatalf("err=%v code=%s", err, ErrorCode(err))
	}
}

func TestGatewayResponseLimit(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(strings.Repeat("x", 64))) }))
	defer upstream.Close()
	target := localTarget(t, upstream.URL, "GET")
	target.MaxResponseBytes = 8
	gateway := New(Config{Timeout: 2 * time.Second, MaxResponseBytes: 1024})
	policy := Policy{ConsumerKind: "system", ConsumerID: "limit-test", Targets: []Target{target}}
	_, _, err := gateway.Do(context.Background(), policy, Request{Method: "GET", URL: upstream.URL}, nil)
	if ErrorCode(err) != "NETWORK_RESPONSE_TOO_LARGE" {
		t.Fatalf("err=%v code=%s", err, ErrorCode(err))
	}
}

func TestGatewayBlocksHeaderInjection(t *testing.T) {
	gateway := New(Config{})
	policy := Policy{ConsumerKind: "system", ConsumerID: "test", Targets: []Target{{Host: "example.com", Schemes: []string{"https"}, Ports: []int{443}, Methods: []string{"GET"}}}}
	_, _, err := gateway.Do(context.Background(), policy, Request{Method: "GET", URL: "https://example.com", Headers: map[string]string{"X-Test": "ok\r\nInjected: yes"}}, nil)
	if ErrorCode(err) != "NETWORK_INVALID_HEADER" {
		t.Fatalf("err=%v code=%s", err, ErrorCode(err))
	}
}

func TestPrepareDefaultsAndExactHost(t *testing.T) {
	gateway := New(Config{})
	policy := Policy{ConsumerKind: "system", ConsumerID: "test", Targets: []Target{{Host: "api.example.com"}}}
	audit, _, _, err := gateway.prepare(policy, Request{Method: "GET", URL: "https://api.example.com/v1?q=x"})
	if err != nil {
		t.Fatal(err)
	}
	if audit.Host != "api.example.com" || audit.Path != "/v1" || audit.Port != 443 {
		t.Fatalf("audit=%+v", audit)
	}
	_, _, _, err = gateway.prepare(policy, Request{Method: "GET", URL: "https://sub.api.example.com/"})
	if ErrorCode(err) != "NETWORK_TARGET_NOT_ALLOWED" {
		t.Fatalf("expected exact-host denial, got %v", err)
	}
}

func ExamplePolicy() {
	fmt.Println(Policy{ConsumerKind: "app", ConsumerID: "example.app", Targets: []Target{{Host: "api.example.com", Schemes: []string{"https"}, Methods: []string{"GET"}}}}.ConsumerKind)
	// Output: app
}
