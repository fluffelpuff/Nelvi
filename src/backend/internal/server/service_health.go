package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"nelvi/internal/cluster"
)

type dependencyHealth struct {
	Status        string     `json:"status"`
	Required      bool       `json:"required"`
	Backend       string     `json:"backend,omitempty"`
	LastError     string     `json:"lastError,omitempty"`
	LastCheckedAt time.Time  `json:"lastCheckedAt,omitempty"`
	NextProbeAt   *time.Time `json:"nextProbeAt,omitempty"`
}

type serviceHealth struct {
	Status       string                      `json:"status"`
	Role         string                      `json:"role"`
	NodeID       string                      `json:"nodeId,omitempty"`
	Version      string                      `json:"version"`
	StartedAt    time.Time                   `json:"startedAt"`
	ShuttingDown bool                        `json:"shuttingDown"`
	Dependencies map[string]dependencyHealth `json:"dependencies,omitempty"`
}

// BeginShutdown marks the Core as stopping: readiness turns false, new
// WebSocket connections get 503 and terminal sessions end. Open WebSocket
// connections keep running until CloseWebSockets.
func (s *Server) BeginShutdown() {
	s.shuttingDown.Store(true)
	s.terminalCloseAll()
}

// CloseWebSockets ends every open Workspace connection with 1001 (going
// away). http.Server.Shutdown does not track hijacked connections, so
// without this the clients would only notice the restart by a broken socket.
// The clients reconnect with backoff and resume their session and events.
func (s *Server) CloseWebSockets() {
	s.clientsMu.RLock()
	clients := make([]*client, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	s.clientsMu.RUnlock()
	for _, c := range clients {
		_ = c.conn.CloseWith(1001, "server restarting")
	}
}

func (s *Server) handleLive(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	status := "alive"
	if s.shuttingDown.Load() {
		status = "stopping"
	}
	_ = json.NewEncoder(w).Encode(serviceHealth{Status: status, Role: s.node.Kind, NodeID: s.node.ID, Version: version, StartedAt: s.startedAt, ShuttingDown: s.shuttingDown.Load()})
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if s.shuttingDown.Load() {
		w.WriteHeader(http.StatusServiceUnavailable)
		if r.Method != http.MethodHead {
			_ = json.NewEncoder(w).Encode(serviceHealth{Status: "stopping", Role: s.node.Kind, NodeID: s.node.ID, Version: version, StartedAt: s.startedAt, ShuttingDown: true})
		}
		return
	}

	// RC6.49: readiness is a pure in-memory snapshot. It never probes Postgres,
	// Redis, S3 or another dependency merely because Docker asked for readiness.
	snapshot, ready := s.serviceHealthSnapshot(r.Context())
	if !ready {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	if r.Method == http.MethodHead {
		return
	}
	_ = json.NewEncoder(w).Encode(snapshot)
}

func (s *Server) handleInternalStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if strings.TrimSpace(s.cfg.ServiceToken) == "" {
		http.Error(w, "service authentication is not configured", http.StatusServiceUnavailable)
		return
	}
	if !s.serviceAuthorized(r) {
		w.Header().Set("WWW-Authenticate", `NelviService realm="nelvi-internal"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	snapshot, ready := s.serviceHealthSnapshot(r.Context())
	if !ready {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	if r.Method != http.MethodHead {
		_ = json.NewEncoder(w).Encode(snapshot)
	}
}

// handleInternalHealthProbe is the explicit diagnostic/deep-probe endpoint.
// Unlike /health/ready it is intentionally active and authenticated.
func (s *Server) handleInternalHealthProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.requireServiceAuth(w, r) {
		return
	}
	if s.health != nil {
		s.health.probeAll(r.Context())
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	snapshot, ready := s.serviceHealthSnapshot(r.Context())
	if !ready {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	_ = json.NewEncoder(w).Encode(snapshot)
}

func (s *Server) probeSystemHealth(parent context.Context) map[string]any {
	if s.health != nil {
		s.health.probeAll(parent)
	}
	snapshot, ready := s.serviceHealthSnapshot(parent)
	return map[string]any{
		"ready":  ready,
		"health": snapshot,
		"services": map[string]any{
			"postgres":    dependencyBackendSummary(snapshot.Dependencies, "postgres", "postgresql"),
			"redis":       dependencyBackendSummary(snapshot.Dependencies, "redis"),
			"objectStore": dependencyBackendSummary(snapshot.Dependencies, "s3"),
		},
		"checkedAt": time.Now().UTC(),
	}
}

func dependencyBackendSummary(deps map[string]dependencyHealth, backends ...string) map[string]any {
	wanted := map[string]bool{}
	for _, backend := range backends {
		wanted[strings.ToLower(strings.TrimSpace(backend))] = true
	}
	status := "not_configured"
	lastChecked := time.Time{}
	lastError := ""
	count := 0
	rank := map[string]int{healthOK: 1, healthUnknown: 2, healthRecovering: 3, healthSuspect: 4, healthUnavailable: 5}
	worst := 0
	for _, dep := range deps {
		if !wanted[strings.ToLower(strings.TrimSpace(dep.Backend))] {
			continue
		}
		count++
		if r := rank[dep.Status]; r > worst {
			worst, status = r, dep.Status
		}
		if dep.LastCheckedAt.After(lastChecked) {
			lastChecked = dep.LastCheckedAt
		}
		if dep.LastError != "" {
			lastError = dep.LastError
		}
	}
	result := map[string]any{"status": status, "dependencies": count}
	if !lastChecked.IsZero() {
		result["lastCheckedAt"] = lastChecked
	}
	if lastError != "" {
		result["lastError"] = lastError
	}
	return result
}

func (s *Server) serviceAuthorized(r *http.Request) bool {
	configured := strings.TrimSpace(s.cfg.ServiceToken)
	if configured == "" {
		return false
	}
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	const prefix = "NelviService "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return false
	}
	supplied := strings.TrimSpace(header[len(prefix):])
	if len(supplied) != len(configured) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(supplied), []byte(configured)) == 1
}

// serviceHealthSnapshot intentionally keeps its historical signature for
// compatibility, but parent is no longer used for active dependency calls.
func (s *Server) serviceHealthSnapshot(parent context.Context) (serviceHealth, bool) {
	_ = parent
	role := s.node.Kind
	if role == "" {
		role = cluster.NodeCore
	}
	if s.health == nil {
		return serviceHealth{Status: "not_ready", Role: role, NodeID: s.node.ID, Version: version, StartedAt: s.startedAt, ShuttingDown: s.shuttingDown.Load()}, false
	}
	deps, hardHealthy, degraded := s.health.snapshot()
	status := "ready"
	if !hardHealthy {
		status = "not_ready"
	} else if degraded {
		status = "degraded"
	}
	return serviceHealth{Status: status, Role: role, NodeID: s.node.ID, Version: version, StartedAt: s.startedAt, ShuttingDown: s.shuttingDown.Load(), Dependencies: deps}, hardHealthy
}

func (s *Server) initializeHealthManager() {
	minBackoff := s.cfg.HealthRecoveryMinInterval
	maxBackoff := s.cfg.HealthRecoveryMaxInterval
	m := newHealthManager(s.cfg.HealthDependencyTimeout, minBackoff, maxBackoff)

	if s.store != nil {
		m.register("persistence", true, s.cfg.PersistenceBackend, s.store.Health)
	}
	if s.workspace != nil && !isFileServiceRole(s.cfg) {
		m.register("workspaceStore", true, s.cfg.PersistenceBackend, s.workspace.Health)
	}
	if s.cluster != nil {
		m.register("cluster", true, s.cluster.Backend(), s.cluster.Health)
	}
	if isFileServiceRole(s.cfg) {
		if s.fileBlobs != nil {
			m.register("blobStore", true, s.fileBlobs.Backend(), s.fileBlobs.Health)
		}
		if s.fileTransfers != nil {
			m.register("fileTransfers", true, s.fileTransfers.Backend(), s.fileTransfers.Health)
		}
		if s.eventBus != nil {
			m.register("eventBus", false, s.eventBus.Backend(), s.eventBus.Health)
		}
	} else {
		if s.installer != nil {
			m.register("bundleStore", true, "local", s.installer.Health)
		}
		if s.fileBlobs != nil {
			m.register("blobStore", false, s.fileBlobs.Backend(), s.fileBlobs.Health)
		}
		if s.fileTransfers != nil {
			m.register("fileTransfers", false, s.fileTransfers.Backend(), s.fileTransfers.Health)
		}
		if s.eventBus != nil {
			m.register("eventBus", false, s.eventBus.Backend(), s.eventBus.Health)
		}
		if s.runtime != nil {
			m.register("runtimeRegistry", false, s.runtime.Backend(), s.runtime.Health)
		}
		if s.jobs != nil {
			m.register("jobQueue", false, s.jobs.Backend(), s.jobs.Health)
		}
		if health, ok := s.locks.(interface{ Health(context.Context) error }); ok {
			backend := s.cfg.LockBackend
			if backend == "" || backend == "auto" {
				backend = s.cfg.PersistenceBackend
			}
			m.register("locks", false, backend, health.Health)
		}
		if s.addons != nil && s.currentRegistry() != nil && len(s.currentRegistry().Snapshot().Addons) > 0 {
			m.register("addonRuntime", false, "process", s.addons.Health)
		}
	}

	s.health = m
	m.setTransitionCallback(s.onHealthTransition)
	// Exactly one initial deep probe establishes the baseline. After startup,
	// probes only happen after an observed failure or an explicit diagnostic call.
	m.probeAll(context.Background())
}

func (s *Server) onHealthTransition(t healthTransition) {
	// Establishing an initially healthy baseline is not a runtime transition and
	// should not create logs, metrics or events.
	if t.From == healthUnknown && t.To == healthOK {
		return
	}
	if s.logger != nil {
		fields := map[string]any{"dependency": t.Name, "from": t.From, "to": t.To}
		if t.Error != "" {
			fields["error"] = t.Error
		}
		if t.To == healthOK {
			s.logger.Info("health.dependency_recovered", fields)
		} else if t.To == healthSuspect || t.To == healthUnavailable {
			s.logger.Warn("health.dependency_degraded", fields)
		}
	}
	if s.metrics != nil {
		s.metrics.AddCounter("nelvi_health_transitions_total", "Dependency health state transitions", map[string]string{"dependency": t.Name, "state": t.To}, 1)
	}
	// Health transitions are infrequent semantic events. Avoid trying to publish
	// an event-bus failure through the failing event bus itself.
	if t.Name != "eventBus" && s.eventBus != nil && t.From != healthUnknown && t.To != healthRecovering {
		s.broadcast("nelvi.health.updated", map[string]any{"dependency": t.Name, "from": t.From, "status": t.To, "error": t.Error})
	}
}

func (s *Server) observeDependency(name string, err error) {
	if s.health != nil {
		s.health.observe(name, err)
	}
}
