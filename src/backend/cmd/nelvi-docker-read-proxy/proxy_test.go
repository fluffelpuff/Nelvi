package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDockerProxyDeniesMutatingAndOutOfScopeOperations(t *testing.T) {
	var forwarded atomic.Int32
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwarded.Add(1)
		switch {
		case r.URL.Path == "/version":
			fmt.Fprint(w, `{"ApiVersion":"1.48"}`)
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			fmt.Fprintf(w, `[{"Id":"%s","Labels":{"org.nelvi.managed":"true","org.nelvi.instance":"nelvi"}}]`, strings.Repeat("a", 64))
		case strings.HasSuffix(r.URL.Path, "/stats"):
			fmt.Fprint(w, `{"memory_stats":{"usage":123}}`)
		default:
			fmt.Fprint(w, `{}`)
		}
	}))
	defer daemon.Close()
	proxy := newDockerReadProxy("/unused", "nelvi")
	proxy.upstream = daemon.Client()
	// Redirect only the unit-test upstream; production uses a Unix-socket transport.
	proxy.upstream.Transport = roundTripRewrite{base: daemon.URL, delegate: daemon.Client().Transport}
	request := func(method, path string) int {
		t.Helper()
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		return rec.Code
	}
	negatives := []struct{ method, path string }{
		{"POST", "/v1.48/containers/create"}, {"DELETE", "/v1.48/containers/abc"},
		{"GET", "/v1.48/containers/json?all=1"},
		{"GET", "/v1.48/containers/json?all=1&filters=%7B%22label%22%3A%5B%22org.nelvi.managed%3Dtrue%22%5D%7D"},
		{"GET", "/v1.48/containers/" + strings.Repeat("a", 64) + "/stats?stream=true"},
		{"GET", "/v1.48/containers/" + strings.Repeat("b", 64) + "/stats?stream=false"},
		{"GET", "/v1.48/containers/" + strings.Repeat("a", 64) + "/json"},
		{"GET", "/v1.48/images/json"}, {"GET", "/_ping"},
		{"GET", "/v1.48/info?secret=1"},
		{"GET", "/v1.48/containers/json?all=1&filters=garbage"},
	}
	for _, tc := range negatives {
		if status := request(tc.method, tc.path); status != http.StatusForbidden && status != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s unexpectedly returned %d", tc.method, tc.path, status)
		}
	}
	if forwarded.Load() != 0 {
		t.Fatal("denied requests reached Docker daemon")
	}
	if got := request("GET", "/version"); got != 200 {
		t.Fatalf("version=%d", got)
	}
	filters := url.QueryEscape(`{"label":["org.nelvi.managed=true","org.nelvi.instance=nelvi"]}`)
	if got := request("GET", "/v1.48/containers/json?all=1&filters="+filters); got != 200 {
		t.Fatalf("filtered containers=%d", got)
	}
	if got := request("GET", "/v1.48/containers/"+strings.Repeat("a", 64)+"/stats?stream=true"); got != 200 {
		t.Fatalf("authorized stats=%d", got)
	}
	if got := request("GET", "/v1.48/containers/"+strings.Repeat("b", 64)+"/stats?stream=true"); got != 403 {
		t.Fatalf("foreign stats=%d", got)
	}
	proxy.mu.Lock()
	proxy.allowed[strings.Repeat("a", 64)] = time.Now().Add(-time.Second)
	proxy.mu.Unlock()
	if got := request("GET", "/v1.48/containers/"+strings.Repeat("a", 64)+"/stats?stream=true"); got != 403 {
		t.Fatalf("expired allow-list=%d", got)
	}
}

type roundTripRewrite struct {
	base     string
	delegate http.RoundTripper
}

func (t roundTripRewrite) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	clone.URL.Scheme = "http"
	clone.URL.Host = strings.TrimPrefix(t.base, "http://")
	return t.delegate.RoundTrip(clone)
}
