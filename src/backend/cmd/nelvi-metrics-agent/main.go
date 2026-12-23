package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"nelvi/internal/buildinfo"
	"nelvi/internal/systemmetrics"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		if err := healthcheck(); err != nil {
			log.Fatal(err)
		}
		return
	}
	addr := env("NELVI_METRICS_AGENT_ADDR", ":8090")
	socket := env("NELVI_DOCKER_SOCKET", "/var/run/docker.sock")
	// Optional compatibility override only. Empty means negotiate /version with
	// the daemon, matching modern Docker clients instead of pinning v1.41.
	apiVersion := strings.TrimSpace(os.Getenv("NELVI_DOCKER_API_VERSION"))
	token := strings.TrimSpace(os.Getenv("NELVI_SERVICE_TOKEN"))
	if token == "" {
		log.Fatal("NELVI_SERVICE_TOKEN is required")
	}
	// In Compose, only the isolated read-proxy sees the privileged Docker socket.
	// Direct Unix transport remains an explicit, opt-in standalone diagnostic mode.
	baseURL := strings.TrimSpace(os.Getenv("NELVI_DOCKER_PROXY_URL"))
	// Use the default HTTP transport for the TCP read proxy. A typed-nil
	// *http.Transport inside http.Client.Transport is NOT a nil interface and
	// panics on the first Docker API request.
	var transport http.RoundTripper
	if baseURL == "" {
		if os.Getenv("NELVI_ALLOW_DIRECT_DOCKER_SOCKET") != "true" {
			log.Fatal("NELVI_DOCKER_PROXY_URL is required (unsafe direct Docker socket mode requires explicit opt-in)")
		}
		transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", socket)
		}}
		baseURL = "http://docker"
	} else if baseURL != "http://nelvi-docker-read-proxy:2375" {
		log.Fatal("NELVI_DOCKER_PROXY_URL must point to the internal telemetry proxy")
	}
	collector := &systemmetrics.DockerCollector{
		HTTP:       &http.Client{Transport: transport, Timeout: 8 * time.Second},
		StreamHTTP: &http.Client{Transport: transport},
		BaseURL:    baseURL,
		APIVersion: apiVersion,
		InstanceID: strings.TrimSpace(os.Getenv("NELVI_INSTANCE_ID")),
	}
	live := newLiveMetrics(collector)
	defer live.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "version": buildinfo.Version, "build": buildinfo.Build, "schemaVersion": metricsSchemaVersion})
	})
	mux.HandleFunc("/version", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, map[string]any{"version": buildinfo.Version, "build": buildinfo.Build, "schemaVersion": metricsSchemaVersion})
	})
	mux.HandleFunc("/v1/live/start", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !authorized(r, token) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		id := live.Start()
		writeJSON(w, map[string]any{"subscriptionId": id})
	})
	mux.HandleFunc("/v1/live/stop", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !authorized(r, token) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var input struct {
			SubscriptionID string `json:"subscriptionId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]any{"stopped": live.Stop(strings.TrimSpace(input.SubscriptionID))})
	})
	mux.HandleFunc("/v1/snapshot", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !authorized(r, token) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		id := strings.TrimSpace(r.URL.Query().Get("subscriptionId"))
		if id != "" && r.URL.Query().Get("stop") == "1" {
			writeJSON(w, map[string]any{"stopped": live.Stop(id)})
			return
		}
		if id != "" {
			live.Ensure(id)
		}
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		snapshot, err := live.Snapshot(ctx, id)
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		stampSnapshot(&snapshot)
		writeJSON(w, snapshot)
	})
	server := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second}
	log.Printf("Nelvi metrics agent listening on %s", addr)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

const metricsSchemaVersion = 2

func stampSnapshot(snapshot *systemmetrics.Snapshot) {
	if snapshot == nil {
		return
	}
	snapshot.SchemaVersion = metricsSchemaVersion
	snapshot.AgentVersion = buildinfo.Version
	snapshot.AgentBuild = buildinfo.Build
}

type liveMetrics struct {
	collector *systemmetrics.DockerCollector

	mu            sync.Mutex
	subscriptions map[string]time.Time
	cancel        context.CancelFunc
	latest        systemmetrics.Snapshot
	latestErr     error
	ready         chan struct{}
	readyClosed   bool
	sequence      atomic.Uint64
	closed        chan struct{}
}

func newLiveMetrics(collector *systemmetrics.DockerCollector) *liveMetrics {
	m := &liveMetrics{collector: collector, subscriptions: map[string]time.Time{}, closed: make(chan struct{})}
	go m.expireLoop()
	return m
}

func (m *liveMetrics) Start() string {
	id := fmt.Sprintf("live-%d-%d", time.Now().UnixNano(), m.sequence.Add(1))
	m.Ensure(id)
	return id
}

// Ensure creates or renews an externally supplied live lease. Core uses this
// through /v1/snapshot so live collection does not depend on a separate start
// control route during rolling upgrades.
func (m *liveMetrics) Ensure(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	m.mu.Lock()
	m.subscriptions[id] = time.Now()
	if m.cancel == nil {
		ctx, cancel := context.WithCancel(context.Background())
		m.cancel = cancel
		m.latest = systemmetrics.Snapshot{}
		m.latestErr = nil
		m.ready = make(chan struct{})
		m.readyClosed = false
		go m.run(ctx)
	}
	m.mu.Unlock()
}

func (m *liveMetrics) Stop(id string) bool {
	if id == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.subscriptions[id]; !ok {
		return false
	}
	delete(m.subscriptions, id)
	m.stopIfIdleLocked()
	return true
}

func (m *liveMetrics) Snapshot(ctx context.Context, id string) (systemmetrics.Snapshot, error) {
	m.mu.Lock()
	_, activeSubscription := m.subscriptions[id]
	if activeSubscription {
		m.subscriptions[id] = time.Now()
		if m.latest.Available {
			snapshot := snapshotWithFreshAges(m.latest, time.Now().UTC())
			m.mu.Unlock()
			return snapshot, nil
		}
		ready := m.ready
		m.mu.Unlock()
		if ready != nil {
			select {
			case <-ready:
			case <-ctx.Done():
				return systemmetrics.Snapshot{}, ctx.Err()
			}
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.latest.Available {
			return snapshotWithFreshAges(m.latest, time.Now().UTC()), nil
		}
		if m.latestErr != nil {
			return systemmetrics.Snapshot{}, m.latestErr
		}
		return systemmetrics.Snapshot{}, fmt.Errorf("live Docker metrics are not ready")
	}
	m.mu.Unlock()
	// No active-view lease: preserve the diagnostic snapshot endpoint without
	// leaving background Docker streams running.
	return m.collector.Snapshot(ctx)
}

func snapshotWithFreshAges(snapshot systemmetrics.Snapshot, now time.Time) systemmetrics.Snapshot {
	if !snapshot.SampledAt.IsZero() && !now.Before(snapshot.SampledAt) {
		snapshot.SampleAgeMs = now.Sub(snapshot.SampledAt).Milliseconds()
	} else {
		snapshot.SampleAgeMs = 0
	}
	if len(snapshot.Containers) > 0 {
		containers := make([]systemmetrics.Container, len(snapshot.Containers))
		copy(containers, snapshot.Containers)
		for i := range containers {
			if !containers[i].SampledAt.IsZero() && !now.Before(containers[i].SampledAt) {
				containers[i].SampleAgeMs = now.Sub(containers[i].SampledAt).Milliseconds()
			} else {
				containers[i].SampleAgeMs = 0
			}
		}
		snapshot.Containers = containers
	}
	return snapshot
}

func (m *liveMetrics) run(ctx context.Context) {
	err := m.collector.Stream(ctx, func(snapshot systemmetrics.Snapshot) {
		m.mu.Lock()
		m.latest = snapshot
		m.latestErr = nil
		m.signalReadyLocked()
		m.mu.Unlock()
	})
	if ctx.Err() != nil {
		return
	}
	m.mu.Lock()
	m.latestErr = err
	m.signalReadyLocked()
	m.mu.Unlock()
}

func (m *liveMetrics) signalReadyLocked() {
	if !m.readyClosed && m.ready != nil {
		close(m.ready)
		m.readyClosed = true
	}
}

func (m *liveMetrics) stopIfIdleLocked() {
	if len(m.subscriptions) == 0 && m.cancel != nil {
		m.cancel()
		m.cancel = nil
		m.ready = nil
		m.readyClosed = false
	}
}

func (m *liveMetrics) expireLoop() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-m.closed:
			return
		case now := <-ticker.C:
			m.mu.Lock()
			for id, touched := range m.subscriptions {
				// The Core fetches every ~1s. A 20s lease cleans up streams if a
				// Core crashes before it can explicitly unsubscribe.
				if now.Sub(touched) > 20*time.Second {
					delete(m.subscriptions, id)
				}
			}
			m.stopIfIdleLocked()
			m.mu.Unlock()
		}
	}
}

func (m *liveMetrics) Close() {
	select {
	case <-m.closed:
		return
	default:
		close(m.closed)
	}
	m.mu.Lock()
	m.subscriptions = map[string]time.Time{}
	m.stopIfIdleLocked()
	m.mu.Unlock()
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(value)
}

func authorized(r *http.Request, token string) bool {
	raw := r.Header.Get("Authorization")
	const prefix = "NelviService "
	if !strings.HasPrefix(raw, prefix) {
		return false
	}
	got := strings.TrimSpace(strings.TrimPrefix(raw, prefix))
	if got == "" || len(got) != len(token) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

func healthcheck() error {
	addr := env("NELVI_METRICS_AGENT_HEALTH_URL", "http://127.0.0.1:8090/healthz")
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(addr)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("health HTTP %d", resp.StatusCode)
	}
	return nil
}

func env(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
