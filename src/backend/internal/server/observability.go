package server

import (
	"bufio"
	"context"
	"crypto/subtle"
	"fmt"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"time"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

const ingressClientIPHeader = "X-Nelvi-Client-IP"
const ingressProxySecretHeader = "X-Nelvi-Proxy-Key"

type responseRecorder struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (w *responseRecorder) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}
func (w *responseRecorder) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(p)
	w.bytes += int64(n)
	return n, err
}
func (w *responseRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if w.status == 0 {
		w.status = http.StatusSwitchingProtocols
	}
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("http hijacking unavailable")
	}
	return hijacker.Hijack()
}
func (w *responseRecorder) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

// clientIP accepts the public gateway's client address only when the gateway
// proves possession of its dedicated secret. Arbitrary Forwarded/XFF headers
// are never authoritative, including on direct Core connections.
func (s *Server) clientIP(r *http.Request) string {
	peer := remoteIP(r)
	secret := s.cfg.IngressProxySecret
	provided := r.Header.Get(ingressProxySecretHeader)
	if len(secret) < 32 || len(provided) != len(secret) || subtle.ConstantTimeCompare([]byte(provided), []byte(secret)) != 1 {
		return peer
	}
	value := strings.TrimSpace(r.Header.Get(ingressClientIPHeader))
	parsed := net.ParseIP(value)
	if parsed == nil || value != parsed.String() || len(r.Header.Values(ingressClientIPHeader)) != 1 {
		return peer
	}
	return parsed.String()
}

func requestIDFromHTTP(r *http.Request) string {
	value := strings.TrimSpace(r.Header.Get("X-Request-ID"))
	if protocol.ValidateID(value) {
		return value
	}
	return randomID("http", 12)
}

// httpBoundary is the outermost Core HTTP layer: it assigns the request ID,
// applies the per-IP rate limit to dynamic routes (WebSocket upgrade, file
// data plane, OAuth, auth, surfaces, service host calls), turns a handler
// panic into 500 and records metrics and the access log line. Static assets
// are not rate limited.
func (s *Server) httpBoundary(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now().UTC()
		requestID := requestIDFromHTTP(r)
		ip := s.clientIP(r)
		w.Header().Set("X-Request-ID", requestID)
		dynamic := strings.HasPrefix(r.URL.Path, systemSurfaceGatewayPrefix) || r.URL.Path == "/ws" || (strings.HasPrefix(r.URL.Path, publicFileTransferPrefix) || strings.HasPrefix(r.URL.Path, serviceFileTransferPrefix)) || strings.HasPrefix(r.URL.Path, "/_nelvi/oauth/") || strings.HasPrefix(r.URL.Path, "/_nelvi/auth/") || r.URL.Path == "/_nelvi/internal/services/host-call"
		if dynamic && !s.httpLimiter.Allow(ip) {
			retry := s.httpLimiter.RetryAfter()
			if retry > 0 {
				w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())))
			}
			s.metrics.AddCounter("nelvi_rate_limit_rejections_total", "Rejected requests by rate-limit scope", map[string]string{"scope": "http"}, 1)
			s.logger.Warn("security.rate_limited", map[string]any{"scope": "http", "requestId": requestID, "remoteIp": ip, "path": r.URL.Path})
			http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
			return
		}
		rec := &responseRecorder{ResponseWriter: w}
		func() {
			defer s.recoverHTTP(rec, r, requestID)
			next.ServeHTTP(rec, r)
		}()
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		duration := time.Since(started)
		labels := map[string]string{"method": r.Method, "route": httpRouteClass(r.URL.Path), "status": strconv.Itoa(status)}
		s.metrics.AddCounter("nelvi_http_requests_total", "HTTP requests", labels, 1)
		s.metrics.Observe("nelvi_http_request_duration_seconds", "HTTP request duration seconds", map[string]string{"route": httpRouteClass(r.URL.Path)}, duration.Seconds())
		s.logger.Info("http.request", map[string]any{"requestId": requestID, "method": r.Method, "route": httpRouteClass(r.URL.Path), "status": status, "durationMs": duration.Milliseconds(), "bytes": rec.bytes, "remoteIp": ip})
	})
}

func httpRouteClass(path string) string {
	switch {
	case path == "/healthz" || path == "/health/live":
		return "health_live"
	case path == "/readyz" || path == "/health/ready":
		return "health_ready"
	case strings.HasPrefix(path, "/_nelvi/internal/"):
		return "internal_service"
	case path == "/metrics":
		return "metrics"
	case strings.HasPrefix(path, systemSurfaceGatewayPrefix):
		return "system_surface"
	case path == "/ws":
		return "websocket"
	case strings.HasPrefix(path, "/_nelvi/files/"):
		return "files"
	default:
		return "static"
	}
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.MetricsEnabled {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.metricsAuthorized(r) {
		s.metrics.AddCounter("nelvi_security_events_total", "Security-relevant events", map[string]string{"type": "metrics_denied"}, 1)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if err := s.refreshRuntimeMetrics(r.Context()); err != nil {
		http.Error(w, "state unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(s.metrics.Prometheus())
}

func (s *Server) metricsAuthorized(r *http.Request) bool {
	configured := strings.TrimSpace(s.cfg.MetricsToken)
	if configured == "" {
		ip := net.ParseIP(remoteIP(r))
		return ip != nil && ip.IsLoopback()
	}
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return false
	}
	supplied := strings.TrimSpace(strings.TrimPrefix(header, prefix))
	if len(supplied) != len(configured) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(supplied), []byte(configured)) == 1
}

func (s *Server) refreshRuntimeMetrics(ctx context.Context) error {
	s.clientsMu.RLock()
	connections := len(s.clients)
	s.clientsMu.RUnlock()
	s.metrics.SetGauge("nelvi_websocket_connections", "Current WebSocket connections", nil, float64(connections))
	s.metrics.SetGauge("nelvi_go_goroutines", "Current Go goroutines", nil, float64(runtimeGoroutines()))
	counts, err := s.jobs.Counts(ctx)
	if err != nil {
		return err
	}
	s.metrics.SetGauge("nelvi_jobs_queued", "Queued and retrying jobs", nil, float64(counts[store.JobQueued]+counts[store.JobRetry]))
	s.metrics.SetGauge("nelvi_node_info", "Nelvi node identity", map[string]string{"node_id": s.node.ID, "kind": s.node.Kind, "version": version}, 1)
	return nil
}

func (s *Server) observabilityStatus(ctx context.Context) (map[string]any, error) {
	if err := s.refreshRuntimeMetrics(ctx); err != nil {
		return nil, err
	}
	return map[string]any{
		"logFormat":      s.cfg.LogFormat,
		"metricsEnabled": s.cfg.MetricsEnabled,
		"metricsPath":    "/metrics",
		"metricsAuth":    map[string]any{"tokenConfigured": strings.TrimSpace(s.cfg.MetricsToken) != "", "loopbackOnlyWithoutToken": true},
		"limits": map[string]any{
			"httpPerMinute":        s.cfg.HTTPRateLimitPerMinute,
			"httpBurst":            s.cfg.HTTPRateLimitBurst,
			"wsPerMinute":          s.cfg.WSRateLimitPerMinute,
			"wsBurst":              s.cfg.WSRateLimitBurst,
			"wsConnectionsPerIp":   s.cfg.WSMaxConnectionsPerIP,
			"wsConcurrentRequests": s.cfg.WSMaxConcurrentRequests,
			"httpMaxHeaderBytes":   s.cfg.HTTPMaxHeaderBytes,
		},
		"metrics": s.metrics.Snapshot(),
	}, nil
}

func (s *Server) reserveWSIP(ip string) bool {
	if s.cfg.WSMaxConnectionsPerIP <= 0 {
		return true
	}
	s.wsIPMu.Lock()
	defer s.wsIPMu.Unlock()
	if s.wsIPCount[ip] >= s.cfg.WSMaxConnectionsPerIP {
		return false
	}
	s.wsIPCount[ip]++
	return true
}
func (s *Server) releaseWSIP(ip string) {
	if s.cfg.WSMaxConnectionsPerIP <= 0 {
		return
	}
	s.wsIPMu.Lock()
	defer s.wsIPMu.Unlock()
	if s.wsIPCount[ip] <= 1 {
		delete(s.wsIPCount, ip)
	} else {
		s.wsIPCount[ip]--
	}
}

func (s *Server) wsRateKey(c *client) string {
	user, _, session, ok := c.authSnapshot()
	if ok {
		return "org:" + session.OrganizationID + "|user:" + user.ID
	}
	return "connection:" + c.connectionID
}

func (s *Server) rejectWSRate(c *client, request protocol.Request, scope string) {
	response := protocol.FailWith(request.ID, protocol.Error{Code: "RATE_LIMITED", Message: "Zu viele Anfragen. Bitte später erneut versuchen.", Category: "application", Retryable: true, Details: map[string]any{"scope": scope}})
	response.Context = s.messageContext(c, request.Context)
	response.Protocol = protocol.Name
	response.Type = "response"
	response.Time = time.Now().UTC()
	_ = c.conn.WriteJSON(response)
	s.metrics.AddCounter("nelvi_rate_limit_rejections_total", "Rejected requests by rate-limit scope", map[string]string{"scope": scope}, 1)
}

func (s *Server) recordWSRequest(rc *requestContext, response protocol.Response) {
	duration := time.Since(rc.startedAt)
	method := rc.request.Method
	if _, ok := coreMethods[method]; !ok && method != "auth.login" && method != "auth.logout" && method != "system.bootstrap" {
		method = "dynamic"
	}
	outcome := "ok"
	code := ""
	if !response.OK {
		outcome = "error"
		if response.Error != nil {
			code = response.Error.Code
		}
	}
	s.metrics.AddCounter("nelvi_ws_requests_total", "Nelvi WebSocket requests", map[string]string{"method": method, "outcome": outcome}, 1)
	s.metrics.Observe("nelvi_ws_request_duration_seconds", "Nelvi WebSocket request duration seconds", map[string]string{"method": method}, duration.Seconds())
	user, _, session, authenticated := rc.client.authSnapshot()
	fields := map[string]any{"traceId": rc.traceID, "requestId": rc.request.ID, "method": rc.request.Method, "outcome": outcome, "durationMs": duration.Milliseconds(), "connectionId": rc.client.connectionID, "remoteIp": rc.client.remoteIP}
	if code != "" {
		fields["errorCode"] = code
	}
	if authenticated {
		fields["userId"] = user.ID
		fields["organizationId"] = session.OrganizationID
	}
	s.logger.Info("ws.request", fields)
}

func runtimeGoroutines() int { return runtime.NumGoroutine() }
