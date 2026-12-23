package systemmetrics

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type AgentProvider struct {
	BaseURL string
	Token   string
	HTTP    *http.Client

	mu                 sync.Mutex
	liveSubscriptionID string
}

func (p *AgentProvider) Snapshot(ctx context.Context) (Snapshot, error) {
	base := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if base == "" {
		return Snapshot{}, fmt.Errorf("system metrics agent is not configured")
	}
	query := url.Values{}
	p.mu.Lock()
	liveID := p.liveSubscriptionID
	p.mu.Unlock()
	if liveID != "" {
		query.Set("subscriptionId", liveID)
	}
	endpoint := base + "/v1/snapshot"
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	var out Snapshot
	if err := p.requestJSON(ctx, http.MethodGet, endpoint, nil, &out); err != nil {
		return Snapshot{}, err
	}
	normalizeAgentSnapshot(&out, time.Now().UTC())
	return out, nil
}

// normalizeAgentSnapshot keeps Core compatible with an older metrics-agent
// during rolling upgrades. RC8.0/early RC8.1 agents only emitted
// cpuCoresPercent and snapshot-level sampledAt. When those responses are
// decoded into the newer Go model, missing float fields become 0 and would
// otherwise mask the valid legacy CPU value in the Performance app.
func normalizeAgentSnapshot(snapshot *Snapshot, now time.Time) {
	if snapshot == nil {
		return
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if !snapshot.SampledAt.IsZero() && !now.Before(snapshot.SampledAt) {
		snapshot.SampleAgeMs = now.Sub(snapshot.SampledAt).Milliseconds()
	}

	for i := range snapshot.Containers {
		item := &snapshot.Containers[i]
		// Live updates keep the existing metrics agent. A real per-container
		// sample timestamp is evidence of measurement even if the new field is absent.
		if !item.SampledAt.IsZero() {
			item.MetricsAvailable = true
		}
		// Legacy agent contract: cpuCoresPercent existed before cpuCurrent.
		// In the current contract both describe the same current Docker-style
		// CPU sample. Prefer the non-zero legacy value when the new field was
		// absent and therefore decoded as Go's zero value.
		if item.CPUCurrent == 0 && item.CPUCoresPercent != 0 {
			item.CPUCurrent = item.CPUCoresPercent
		}
		if item.CPUAverage2s == 0 && item.CPUCurrent != 0 {
			item.CPUAverage2s = item.CPUCurrent
		}
		if item.CPUPeak2s == 0 && item.CPUCurrent != 0 {
			item.CPUPeak2s = item.CPUCurrent
		}
		if item.SampledAt.IsZero() && !snapshot.SampledAt.IsZero() {
			item.SampledAt = snapshot.SampledAt
		}
		if !item.SampledAt.IsZero() && !now.Before(item.SampledAt) {
			item.SampleAgeMs = now.Sub(item.SampledAt).Milliseconds()
		}
	}

	// Apply the same compatibility rule to aggregate values. Recalculate from
	// containers if the legacy total exists but the new current total does not.
	if snapshot.Totals.CPUCurrent == 0 {
		if snapshot.Totals.CPUCoresPercent != 0 {
			snapshot.Totals.CPUCurrent = snapshot.Totals.CPUCoresPercent
		} else {
			for _, item := range snapshot.Containers {
				snapshot.Totals.CPUCurrent += item.CPUCurrent
			}
		}
	}
	if snapshot.Totals.CPUCoresPercent == 0 && snapshot.Totals.CPUCurrent != 0 {
		snapshot.Totals.CPUCoresPercent = snapshot.Totals.CPUCurrent
	}
	if snapshot.Totals.CPUAverage2s == 0 && snapshot.Totals.CPUCurrent != 0 {
		snapshot.Totals.CPUAverage2s = snapshot.Totals.CPUCurrent
	}
	if snapshot.Totals.CPUPeak2s == 0 && snapshot.Totals.CPUCurrent != 0 {
		snapshot.Totals.CPUPeak2s = snapshot.Totals.CPUCurrent
	}
}

func (p *AgentProvider) StartLive(ctx context.Context) error {
	if strings.TrimSpace(p.BaseURL) == "" {
		return fmt.Errorf("system metrics agent is not configured")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.liveSubscriptionID != "" {
		return nil
	}
	// Keep the live lifecycle on the already-established /v1/snapshot API.
	// The first snapshot carrying this lease ID starts collection in the agent.
	// This avoids coupling Core startup to a newly-added control endpoint and
	// keeps rolling Core/agent upgrades backwards compatible.
	id, err := newAgentLeaseID()
	if err != nil {
		return err
	}
	p.liveSubscriptionID = id
	return nil
}

func (p *AgentProvider) StopLive(ctx context.Context) error {
	base := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if base == "" {
		return nil
	}
	p.mu.Lock()
	id := p.liveSubscriptionID
	p.liveSubscriptionID = ""
	p.mu.Unlock()
	if id == "" {
		return nil
	}
	query := url.Values{}
	query.Set("subscriptionId", id)
	query.Set("stop", "1")
	// Stop is best-effort. If a rolling upgrade leaves an older agent in place,
	// it still understands /v1/snapshot; the agent-side lease expiry is the
	// final cleanup guard.
	return p.requestJSON(ctx, http.MethodGet, base+"/v1/snapshot?"+query.Encode(), nil, nil)
}

func newAgentLeaseID() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("create system metrics live lease: %w", err)
	}
	return "core-" + hex.EncodeToString(raw), nil
}

func (p *AgentProvider) requestJSON(ctx context.Context, method, endpoint string, body any, target any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token := strings.TrimSpace(p.Token); token != "" {
		req.Header.Set("Authorization", "NelviService "+token)
	}
	client := p.HTTP
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("system metrics agent HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if target == nil || len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return fmt.Errorf("decode system metrics agent response: %w", err)
	}
	return nil
}

type UnavailableProvider struct{ Reason string }

func (p UnavailableProvider) Snapshot(context.Context) (Snapshot, error) {
	reason := strings.TrimSpace(p.Reason)
	if reason == "" {
		reason = "system metrics provider is unavailable"
	}
	return Snapshot{}, fmt.Errorf("%s", reason)
}
