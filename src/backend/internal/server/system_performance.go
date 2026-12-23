package server

import (
	"nelvi/internal/authz"

	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
	"nelvi/internal/systemmetrics"
)

const (
	performanceEventTopic = "nelvi.performance.updated"
	performanceCacheTTL   = 5 * time.Second
)

type performanceSubscriber struct {
	id      string
	client  *client
	context *protocol.ClientContext
}

type performanceHub struct {
	provider systemmetrics.Provider
	interval time.Duration

	mu          sync.Mutex
	subscribers map[string]performanceSubscriber
	server      *Server

	// The Core owns a single, continuously refreshed snapshot regardless of
	// open Performance windows. The snapshot is never fetched by a user RPC.
	latest    systemmetrics.Snapshot
	hasLatest bool
	attempted bool
	healthy   bool
}

func newPerformanceHub(cfgURL, token string, interval time.Duration) *performanceHub {
	var provider systemmetrics.Provider = systemmetrics.UnavailableProvider{Reason: "system metrics agent is not configured"}
	if strings.TrimSpace(cfgURL) != "" {
		provider = &systemmetrics.AgentProvider{BaseURL: cfgURL, Token: token, HTTP: &http.Client{Timeout: 8 * time.Second}}
	}
	if interval < time.Second {
		interval = time.Second
	}
	if interval > 30*time.Second {
		interval = 30 * time.Second
	}
	return &performanceHub{provider: provider, interval: interval, subscribers: map[string]performanceSubscriber{}}
}

// snapshot serves the Core-owned cache. Browser requests must never trigger a
// metrics-agent/Docker request, even when there is no active subscriber.
func (h *performanceHub) snapshot(_ context.Context) systemmetrics.Snapshot {
	return h.currentSnapshot()
}

// collect is called only by the Core's background collection loop.
func (h *performanceHub) collect(ctx context.Context) systemmetrics.Snapshot {
	if h == nil || h.provider == nil {
		return systemmetrics.Snapshot{Available: false, Provider: "none"}
	}
	snap, err := h.provider.Snapshot(ctx)
	if err != nil {
		// Errors (and internal agent URLs) are not sent to browser applications.
		return systemmetrics.Snapshot{Available: false, Provider: "agent"}
	}
	if snap.Containers == nil {
		snap.Containers = []systemmetrics.Container{}
	}
	return snap
}

// The agent may still answer HTTP while its Docker streams are stalled. Check
// the timestamp of the actual sample, not the time Core received the response.
func (h *performanceHub) fresh(snapshot systemmetrics.Snapshot, now time.Time) bool {
	if !snapshot.Available || snapshot.SampledAt.IsZero() || snapshot.SampledAt.After(now.Add(time.Second)) {
		return false
	}
	limit := 3 * h.interval
	if limit < performanceCacheTTL {
		limit = performanceCacheTTL
	}
	return now.Sub(snapshot.SampledAt) <= limit
}

func refreshPerformanceAges(snapshot systemmetrics.Snapshot, now time.Time) systemmetrics.Snapshot {
	if !snapshot.SampledAt.IsZero() && !now.Before(snapshot.SampledAt) {
		snapshot.SampleAgeMs = now.Sub(snapshot.SampledAt).Milliseconds()
	}
	if len(snapshot.Containers) > 0 {
		items := make([]systemmetrics.Container, len(snapshot.Containers))
		copy(items, snapshot.Containers)
		for i := range items {
			if !items[i].SampledAt.IsZero() && !now.Before(items[i].SampledAt) {
				items[i].SampleAgeMs = now.Sub(items[i].SampledAt).Milliseconds()
			}
		}
		snapshot.Containers = items
	}
	return snapshot
}

func (h *performanceHub) currentSnapshot() systemmetrics.Snapshot {
	now := time.Now().UTC()
	if h == nil {
		return systemmetrics.Snapshot{Available: false, Provider: "none", SampledAt: now, Containers: []systemmetrics.Container{}}
	}
	h.mu.Lock()
	latest, hasLatest, attempted, healthy := h.latest, h.hasLatest, h.attempted, h.healthy
	h.mu.Unlock()
	if hasLatest {
		latest = refreshPerformanceAges(latest, now)
		latest.WarmingUp = false
		latest.MetricsReady = healthy && h.fresh(latest, now)
		latest.Cached = true
		latest.Error = ""
		return latest
	}
	return systemmetrics.Snapshot{
		Available:    false,
		Provider:     "agent",
		SampledAt:    now,
		Containers:   []systemmetrics.Container{},
		WarmingUp:    !attempted,
		MetricsReady: false,
		Cached:       false,
	}
}

func (h *performanceHub) subscribe(c *client, clientContext *protocol.ClientContext) (string, systemmetrics.Snapshot, error) {
	if h == nil {
		return "", systemmetrics.Snapshot{}, fmt.Errorf("performance hub unavailable")
	}
	keyApp := ""
	if clientContext != nil {
		keyApp = strings.TrimSpace(clientContext.AppInstanceID)
	}
	h.mu.Lock()
	for _, sub := range h.subscribers {
		if sub.client == c && keyApp != "" && sub.context != nil && sub.context.AppInstanceID == keyApp {
			id := sub.id
			h.mu.Unlock()
			return id, h.currentSnapshot(), nil
		}
	}
	count := 0
	for _, sub := range h.subscribers {
		if sub.client == c {
			count++
		}
	}
	if count >= 4 {
		h.mu.Unlock()
		return "", systemmetrics.Snapshot{}, fmt.Errorf("too many performance subscriptions for this client")
	}
	id := randomID("perf", 12)
	var ctxCopy *protocol.ClientContext
	if clientContext != nil {
		v := *clientContext
		ctxCopy = &v
	}
	h.subscribers[id] = performanceSubscriber{id: id, client: c, context: ctxCopy}
	h.mu.Unlock()
	return id, h.currentSnapshot(), nil
}

func (h *performanceHub) unsubscribe(c *client, id string) bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	sub, ok := h.subscribers[id]
	if !ok || sub.client != c {
		h.mu.Unlock()
		return false
	}
	delete(h.subscribers, id)
	h.mu.Unlock()
	return true
}

func (h *performanceHub) unsubscribeClient(c *client) {
	if h == nil {
		return
	}
	h.mu.Lock()
	for id, sub := range h.subscribers {
		if sub.client == c {
			delete(h.subscribers, id)
		}
	}
	h.mu.Unlock()
}

func (h *performanceHub) stopLiveProvider() {
	live, ok := h.provider.(systemmetrics.LiveProvider)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = live.StopLive(ctx)
}

// loop is started once from Server.RunMaintenance, NOT from app subscriptions.
// It continues to collect and refresh the cached values when every app is closed.
func (h *performanceHub) loop(ctx context.Context) {
	if h == nil {
		return
	}
	live, liveCapable := h.provider.(systemmetrics.LiveProvider)
	liveStarted := false
	defer func() {
		if liveStarted {
			h.stopLiveProvider()
		}
	}()
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if liveCapable && !liveStarted {
				startCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
				if err := live.StartLive(startCtx); err == nil {
					liveStarted = true
				}
				cancel()
			}
			collectCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			sample := h.collect(collectCtx)
			cancel()
			if ctx.Err() != nil {
				return
			}
			h.deliver(sample)
			timer.Reset(h.interval)
		}
	}
}

func (h *performanceHub) deliver(sample systemmetrics.Snapshot) {
	now := time.Now().UTC()
	valid := h.fresh(sample, now)
	h.mu.Lock()
	h.attempted = true
	h.healthy = valid
	// Preserve the most recent measured values through agent interruptions.
	// A failed poll never replaces real CPU/RAM data with zeros.
	if sample.Available && (valid || !h.hasLatest || sample.SampledAt.After(h.latest.SampledAt)) {
		h.latest = sample
		h.hasLatest = true
	}
	if h.hasLatest {
		sample = refreshPerformanceAges(h.latest, now)
		sample.WarmingUp = false
		sample.MetricsReady = valid
		sample.Cached = !valid
	} else {
		sample = systemmetrics.Snapshot{Available: false, Provider: "agent", SampledAt: now, Containers: []systemmetrics.Container{}, MetricsReady: false}
	}
	// The browser receives only a stable availability state. Detailed network
	// failures remain internal and never expose service tokens or internal URLs.
	sample.Error = ""
	subs := make([]performanceSubscriber, 0, len(h.subscribers))
	for _, sub := range h.subscribers {
		subs = append(subs, sub)
	}
	h.mu.Unlock()
	for _, sub := range subs {
		if sub.client.closed.Load() || h.server == nil || sub.client.conn == nil {
			continue
		}
		event := protocol.Event{Protocol: protocol.Name, Type: "event", ID: randomID("perf-event", 10), Cursor: 0, Topic: performanceEventTopic, Data: sample, Context: h.server.messageContext(sub.client, sub.context), Time: now}
		_ = sub.client.conn.WriteJSON(event)
	}
	if h.server != nil && h.server.metrics != nil {
		h.server.metrics.AddCounter("nelvi_system_performance_samples_total", "System performance snapshots collected", map[string]string{"available": fmt.Sprintf("%t", valid)}, 1)
		h.server.metrics.SetGauge("nelvi_system_performance_subscribers", "Active System Performance subscribers", nil, float64(len(subs)))
	}
}

func (s *Server) handleSystemPerformanceRequest(rc *requestContext, user store.PublicUser) dispatchResult {
	permissionAuthority1, permissionAuthorityErr1 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
	if permissionAuthorityErr1 != nil {
		return immediate(stateFailure(rc.request.ID, permissionAuthorityErr1))
	}
	if !permissionAuthority1.Found {
		return immediate(permissionDenied(rc.request.ID, "authenticated identity"))
	}
	user = permissionAuthority1.User
	if !technicalAdmin(user) || !authz.DecideSnapshot(permissionAuthority1, "nelvi.system.read").Allowed {
		return immediate(permissionDenied(rc.request.ID, "nelvi.system.read"))
	}
	switch rc.request.Method {
	case "system.performance.snapshot":
		ctx, cancel := context.WithTimeout(rc.Context, 8*time.Second)
		defer cancel()
		return immediate(protocol.OK(rc.request.ID, s.performance.snapshot(ctx)))
	case "system.performance.subscribe":
		id, snapshot, err := s.performance.subscribe(rc.client, rc.request.Context)
		if err != nil {
			return immediate(failureResponse(rc.request.ID, protocol.Error{Code: "PERFORMANCE_SUBSCRIPTION_FAILED", Message: err.Error(), Category: "application", Retryable: true}, err))
		}
		return immediate(protocol.OK(rc.request.ID, map[string]any{"subscriptionId": id, "intervalMs": s.performance.interval.Milliseconds(), "snapshot": snapshot, "topic": performanceEventTopic}))
	case "system.performance.unsubscribe":
		var input struct {
			SubscriptionID string `json:"subscriptionId"`
		}
		if err := decode(rc.request.Params, &input); err != nil {
			return immediate(invalidParams(rc.request.ID, err))
		}
		id := strings.TrimSpace(input.SubscriptionID)
		if id == "" {
			return immediate(invalidParams(rc.request.ID, fmt.Errorf("subscriptionId is required")))
		}
		return immediate(protocol.OK(rc.request.ID, map[string]any{"unsubscribed": s.performance.unsubscribe(rc.client, id)}))
	default:
		return immediate(protocol.FailWith(rc.request.ID, protocol.Error{Code: "METHOD_NOT_FOUND", Message: "Unbekannte Performance-Methode", Category: "not_found", Retryable: false}))
	}
}
