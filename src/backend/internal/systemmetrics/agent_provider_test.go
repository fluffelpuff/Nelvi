package systemmetrics

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAgentProviderUsesServiceAuthorization(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "NelviService secret" {
			t.Fatalf("authorization=%q", got)
		}
		_ = json.NewEncoder(w).Encode(Snapshot{Available: true, Provider: "docker", SampledAt: time.Now().UTC(), Containers: []Container{}})
	}))
	defer server.Close()
	got, err := (&AgentProvider{BaseURL: server.URL, Token: "secret", HTTP: server.Client()}).Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !got.Available || got.Provider != "docker" {
		t.Fatalf("unexpected snapshot %#v", got)
	}
}

func TestAgentProviderLiveLifecycleUsesSnapshotLease(t *testing.T) {
	var snapshots, stopped int
	var leaseID string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "NelviService secret" {
			t.Fatalf("authorization=%q", got)
		}
		if r.URL.Path != "/v1/snapshot" {
			t.Fatalf("unexpected lifecycle path=%q", r.URL.Path)
		}
		id := r.URL.Query().Get("subscriptionId")
		if id == "" {
			t.Fatal("missing subscriptionId")
		}
		if leaseID == "" {
			leaseID = id
		} else if leaseID != id {
			t.Fatalf("lease changed: %q -> %q", leaseID, id)
		}
		if r.URL.Query().Get("stop") == "1" {
			stopped++
			_ = json.NewEncoder(w).Encode(map[string]any{"stopped": true})
			return
		}
		snapshots++
		_ = json.NewEncoder(w).Encode(Snapshot{Available: true, Provider: "docker", SampledAt: time.Now().UTC(), Containers: []Container{}})
	}))
	defer server.Close()

	provider := &AgentProvider{BaseURL: server.URL, Token: "secret", HTTP: server.Client()}
	if err := provider.StartLive(context.Background()); err != nil {
		t.Fatal(err)
	}
	if snapshots != 0 {
		t.Fatalf("StartLive performed remote request: snapshots=%d", snapshots)
	}
	if _, err := provider.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := provider.StopLive(context.Background()); err != nil {
		t.Fatal(err)
	}
	if snapshots != 1 || stopped != 1 || leaseID == "" {
		t.Fatalf("snapshot lifecycle incomplete: snapshots=%d stopped=%d lease=%q", snapshots, stopped, leaseID)
	}
}

func TestAgentProviderNormalizesLegacyCPUContract(t *testing.T) {
	sampled := time.Now().UTC().Add(-250 * time.Millisecond).Truncate(time.Millisecond)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "NelviService secret" {
			t.Fatalf("authorization=%q", got)
		}
		// Intentionally model an RC8.0/early-RC8.1 agent response: it has the
		// valid Docker-style cpuCoresPercent value, but none of the newer
		// cpuCurrent/cpuAverage2s/cpuPeak2s/sampleAgeMs fields.
		_ = json.NewEncoder(w).Encode(map[string]any{
			"available": true,
			"provider":  "docker",
			"sampledAt": sampled,
			"host":      map[string]any{"cpuCount": 8, "memoryBytes": 4_000_000_000},
			"totals": map[string]any{
				"cpuPercent":         0.11,
				"cpuCoresPercent":    0.86,
				"cpuCapacityPercent": 800,
				"total":              2,
				"running":            2,
			},
			"containers": []map[string]any{
				{"id": "redis", "component": "redis", "state": "running", "cpuPercent": 0.08, "cpuCoresPercent": 0.62},
				{"id": "core", "component": "core", "state": "running", "cpuPercent": 0.03, "cpuCoresPercent": 0.24},
			},
		})
	}))
	defer server.Close()

	got, err := (&AgentProvider{BaseURL: server.URL, Token: "secret", HTTP: server.Client()}).Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Totals.CPUCurrent != 0.86 || got.Totals.CPUAverage2s != 0.86 || got.Totals.CPUPeak2s != 0.86 {
		t.Fatalf("legacy totals were not normalized: %#v", got.Totals)
	}
	if len(got.Containers) != 2 {
		t.Fatalf("containers=%d", len(got.Containers))
	}
	if got.Containers[0].CPUCurrent != 0.62 || got.Containers[0].CPUAverage2s != 0.62 || got.Containers[0].CPUPeak2s != 0.62 {
		t.Fatalf("legacy redis CPU was not normalized: %#v", got.Containers[0])
	}
	if got.Containers[0].SampledAt.IsZero() || got.Containers[0].SampleAgeMs <= 0 {
		t.Fatalf("legacy sample freshness was not normalized: %#v", got.Containers[0])
	}
}
