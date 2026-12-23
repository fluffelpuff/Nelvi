// Package main isolates Docker's privileged Unix socket from Nelvi's HTTP
// metrics service. A Docker socket mounted :ro is NOT an access restriction:
// this proxy validates each API request before forwarding read-only telemetry.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

var (
	versionedRead = regexp.MustCompile(`^/v[0-9]+\.[0-9]+/(info|containers/json)$`)
	statsRead     = regexp.MustCompile(`^/v[0-9]+\.[0-9]+/containers/([a-f0-9]{12,64})/stats$`)
	fullID        = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

type dockerReadProxy struct {
	upstream *http.Client
	instance string
	mu       sync.RWMutex
	allowed  map[string]time.Time
}

func newDockerReadProxy(socket, instance string) *dockerReadProxy {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", socket)
		},
		MaxIdleConns: 16, MaxIdleConnsPerHost: 16, IdleConnTimeout: 30 * time.Second,
	}
	return &dockerReadProxy{upstream: &http.Client{Transport: transport}, instance: instance, allowed: make(map[string]time.Time)}
}

func (p *dockerReadProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || r.ContentLength > 0 || r.Header.Get("Upgrade") != "" || r.Header.Get("Connection") == "upgrade" {
		http.Error(w, "read-only Docker telemetry", http.StatusMethodNotAllowed)
		return
	}
	path := r.URL.EscapedPath()
	if path != r.URL.Path || strings.Contains(path, "//") || strings.Contains(path, "..") {
		http.Error(w, "invalid Docker API path", http.StatusForbidden)
		return
	}
	// Docker /version is the sole unversioned endpoint used for API negotiation.
	isList := false
	switch {
	case path == "/version", versionedRead.MatchString(path) && strings.HasSuffix(path, "/info"):
		if r.URL.RawQuery != "" {
			http.Error(w, "query not allowed", http.StatusForbidden)
			return
		}
	case versionedRead.MatchString(path) && strings.HasSuffix(path, "/containers/json"):
		if !validFilters(r.URL.Query(), p.instance) {
			http.Error(w, "Nelvi container filter required", http.StatusForbidden)
			return
		}
		isList = true
	case statsRead.MatchString(path):
		parts := statsRead.FindStringSubmatch(path)
		if !validStatsQuery(r.URL.Query()) || !p.isAllowed(parts[1]) {
			http.Error(w, "unknown Nelvi container", http.StatusForbidden)
			return
		}
	default:
		http.Error(w, "Docker API endpoint not allowed", http.StatusForbidden)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, "http://docker"+r.URL.RequestURI(), nil)
	if err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	resp, err := p.upstream.Do(req)
	if err != nil {
		http.Error(w, "Docker daemon unavailable", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if isList && resp.StatusCode == http.StatusOK {
		// Only IDs returned by a daemon-filtered listing can be sampled. Prevents
		// guessing an unrelated container ID and reading its stats through the proxy.
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if err != nil {
			http.Error(w, "Docker response unavailable", http.StatusBadGateway)
			return
		}
		if len(raw) == 4<<20 {
			http.Error(w, "Docker response too large", http.StatusBadGateway)
			return
		}
		var entries []struct {
			ID     string            `json:"Id"`
			Labels map[string]string `json:"Labels"`
		}
		if json.Unmarshal(raw, &entries) != nil {
			http.Error(w, "invalid Docker listing", http.StatusBadGateway)
			return
		}
		p.cache(entries)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(raw)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)
	// Streaming stats are passed through without accumulating unbounded memory.
	_, _ = io.Copy(w, resp.Body)
}

func validFilters(query url.Values, instance string) bool {
	if len(query) != 2 || len(query["all"]) != 1 || query.Get("all") != "1" || len(query["filters"]) != 1 || instance == "" {
		return false
	}
	var filters map[string][]string
	if err := json.Unmarshal([]byte(query.Get("filters")), &filters); err != nil || len(filters) != 1 {
		return false
	}
	labels := filters["label"]
	if len(labels) != 2 {
		return false
	}
	return (labels[0] == "org.nelvi.managed=true" && labels[1] == "org.nelvi.instance="+instance) || (labels[1] == "org.nelvi.managed=true" && labels[0] == "org.nelvi.instance="+instance)
}
func validStatsQuery(query url.Values) bool {
	return len(query) == 1 && len(query["stream"]) == 1 && (query.Get("stream") == "true" || query.Get("stream") == "false")
}
func (p *dockerReadProxy) cache(entries []struct {
	ID     string            `json:"Id"`
	Labels map[string]string `json:"Labels"`
}) {
	now := time.Now()
	next := make(map[string]time.Time, len(entries))
	for _, entry := range entries {
		if len(entry.ID) == 64 && fullID.MatchString(entry.ID) && entry.Labels["org.nelvi.managed"] == "true" && entry.Labels["org.nelvi.instance"] == p.instance {
			next[entry.ID] = now.Add(30 * time.Second)
		}
	}
	p.mu.Lock()
	p.allowed = next
	p.mu.Unlock()
}
func (p *dockerReadProxy) isAllowed(id string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if len(id) == 64 {
		expiry, ok := p.allowed[id]
		return ok && time.Now().Before(expiry)
	}
	// Docker accepts abbreviated IDs, but telemetry must use full, audited IDs.
	return false
}
func (p *dockerReadProxy) String() string {
	return fmt.Sprintf("Docker telemetry proxy for %s", p.instance)
}
