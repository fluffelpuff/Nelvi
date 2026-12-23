package systemmetrics

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDockerCollectorSnapshotCalculatesHostPercentagesAndFiltersNelvi(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1.41/info", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"NCPU": 4, "MemTotal": 8 * 1024 * 1024 * 1024, "Name": "test-host", "ServerVersion": "27.0"})
	})
	mux.HandleFunc("/v1.41/containers/json", func(w http.ResponseWriter, r *http.Request) {
		filters := r.URL.Query().Get("filters")
		if !strings.Contains(filters, "org.nelvi.managed=true") || !strings.Contains(filters, "org.nelvi.instance=test") {
			t.Fatalf("unexpected filters: %s", filters)
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"Id": "abc", "Names": []string{"/nelvi-core-1"}, "Image": "nelvi-core:test", "State": "running", "Status": "Up",
			"Labels": map[string]string{"org.nelvi.managed": "true", "org.nelvi.instance": "test", "org.nelvi.component": "core"},
		}})
	})
	mux.HandleFunc("/v1.41/containers/abc/stats", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("stream") != "false" {
			t.Fatalf("stats must be requested with stream=false: %s", r.URL.RawQuery)
		}
		if _, ok := r.URL.Query()["one-shot"]; ok {
			t.Fatalf("one-shot must not be used because CPU percentage needs two Docker collection cycles: %s", r.URL.RawQuery)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"cpu_stats":    map[string]any{"cpu_usage": map[string]any{"total_usage": uint64(300), "percpu_usage": []uint64{1, 1, 1, 1}}, "system_cpu_usage": uint64(1000), "online_cpus": 4},
			"precpu_stats": map[string]any{"cpu_usage": map[string]any{"total_usage": uint64(100)}, "system_cpu_usage": uint64(200)},
			"memory_stats": map[string]any{"usage": uint64(1024 * 1024 * 1024), "limit": uint64(2 * 1024 * 1024 * 1024), "stats": map[string]uint64{"inactive_file": uint64(256 * 1024 * 1024)}},
			"networks":     map[string]any{"eth0": map[string]any{"rx_bytes": uint64(1000), "tx_bytes": uint64(2000)}},
			"blkio_stats":  map[string]any{"io_service_bytes_recursive": []map[string]any{{"op": "Read", "value": uint64(3000)}, {"op": "Write", "value": uint64(4000)}}},
		})
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	collector := DockerCollector{HTTP: server.Client(), BaseURL: server.URL, APIVersion: "v1.41", InstanceID: "test"}
	snapshot, err := collector.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !snapshot.Available || len(snapshot.Containers) != 1 {
		t.Fatalf("unexpected snapshot: %#v", snapshot)
	}
	item := snapshot.Containers[0]
	if item.Component != "core" || item.CPUPercent != 25 || item.CPUCoresPercent != 100 {
		t.Fatalf("unexpected CPU metrics: %#v", item)
	}
	if item.MemoryBytes != 768*1024*1024 || item.MemoryPercent != 9.38 || item.MemoryLimitPercent != 37.5 {
		t.Fatalf("unexpected memory metrics: %#v", item)
	}
	if snapshot.Totals.Running != 1 || snapshot.Totals.Total != 1 || snapshot.Totals.NetworkRxBytes != 1000 || snapshot.Totals.BlockWriteBytes != 4000 {
		t.Fatalf("unexpected totals: %#v", snapshot.Totals)
	}
	if snapshot.Totals.CPUPercent != 25 || snapshot.Totals.CPUCoresPercent != 100 || snapshot.Totals.CPUCapacityPercent != 400 {
		t.Fatalf("unexpected aggregate CPU metrics: %#v", snapshot.Totals)
	}
	if snapshot.Totals.MemoryLimitBytes != 2*1024*1024*1024 || snapshot.Totals.MemoryLimitPercent != 37.5 {
		t.Fatalf("unexpected aggregate memory-limit metrics: %#v", snapshot.Totals)
	}
}

func TestDockerCollectorUsesDockerCLIPairedCPUWindow(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1.41/info", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"NCPU": 8, "MemTotal": 8 * 1024 * 1024 * 1024, "Name": "docker-desktop", "ServerVersion": "29.0"})
	})
	mux.HandleFunc("/v1.41/containers/json", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"Id": "abc", "Names": []string{"/nelvi-postgres-1"}, "Image": "postgres:test", "State": "running", "Status": "Up",
			"Labels": map[string]string{"org.nelvi.managed": "true", "org.nelvi.component": "postgres"},
		}})
	})
	mux.HandleFunc("/v1.41/containers/abc/stats", func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("stream"); got != "false" {
			t.Fatalf("expected stream=false, got %q", got)
		}
		if _, ok := r.URL.Query()["one-shot"]; ok {
			t.Fatalf("docker CLI parity requires previous sample; one-shot must be absent: %s", r.URL.RawQuery)
		}
		// Exact Docker CLI formula:
		// cpuDelta=5790, systemDelta=800000, onlineCPUs=8
		// (5790 / 800000) * 8 * 100 = 5.79%%.
		_ = json.NewEncoder(w).Encode(map[string]any{
			"cpu_stats": map[string]any{
				"cpu_usage":        map[string]any{"total_usage": uint64(1_005_790), "percpu_usage": []uint64{1, 1, 1, 1, 1, 1, 1, 1}},
				"system_cpu_usage": uint64(1_800_000),
				"online_cpus":      8,
			},
			"precpu_stats": map[string]any{
				"cpu_usage":        map[string]any{"total_usage": uint64(1_000_000)},
				"system_cpu_usage": uint64(1_000_000),
			},
			"memory_stats": map[string]any{"usage": uint64(0), "limit": uint64(8 * 1024 * 1024 * 1024)},
		})
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	collector := DockerCollector{HTTP: server.Client(), BaseURL: server.URL, APIVersion: "v1.41"}
	snapshot, err := collector.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := snapshot.Containers[0].CPUCoresPercent; got != 5.79 {
		t.Fatalf("expected Docker CLI paired-window CPU 5.79%%, got %.2f", got)
	}
	if got := snapshot.Containers[0].CPUPercent; got != 0.72 {
		t.Fatalf("expected 8-CPU host-normalized CPU 0.72%%, got %.2f", got)
	}
}

func TestDockerCollectorNegotiatesAndCachesDaemonAPIVersion(t *testing.T) {
	mux := http.NewServeMux()
	versionCalls := 0
	mux.HandleFunc("/version", func(w http.ResponseWriter, r *http.Request) {
		versionCalls++
		_ = json.NewEncoder(w).Encode(map[string]any{"ApiVersion": "1.51"})
	})
	mux.HandleFunc("/v1.51/info", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"NCPU": 8, "MemTotal": 1024, "Name": "docker-desktop", "ServerVersion": "29.0"})
	})
	mux.HandleFunc("/v1.51/containers/json", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{})
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	collector := DockerCollector{HTTP: server.Client(), BaseURL: server.URL}
	if _, err := collector.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := collector.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if versionCalls != 1 {
		t.Fatalf("expected Docker API negotiation to be cached, /version calls=%d", versionCalls)
	}
}

func TestDockerCollectorStreamUsesContinuousStatsAndDockerCPUWindow(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/version", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ApiVersion": "1.51"})
	})
	mux.HandleFunc("/v1.51/info", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"NCPU": 8, "MemTotal": 8 * 1024 * 1024 * 1024, "Name": "docker-desktop", "ServerVersion": "29.0"})
	})
	mux.HandleFunc("/v1.51/containers/json", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"Id": "abc", "Names": []string{"/nelvi-redis-1"}, "Image": "redis:test", "State": "running", "Status": "Up",
			"Labels": map[string]string{"org.nelvi.managed": "true", "org.nelvi.component": "redis"},
		}})
	})
	mux.HandleFunc("/v1.51/containers/abc/stats", func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("stream"); got != "true" {
			t.Errorf("expected continuous stream=true, got %q", got)
			return
		}
		flusher, _ := w.(http.Flusher)
		enc := json.NewEncoder(w)
		_ = enc.Encode(map[string]any{
			"cpu_stats": map[string]any{
				"cpu_usage":        map[string]any{"total_usage": uint64(1_000_000), "percpu_usage": []uint64{1, 1, 1, 1, 1, 1, 1, 1}},
				"system_cpu_usage": uint64(1_000_000), "online_cpus": 8,
			},
			"precpu_stats": map[string]any{"cpu_usage": map[string]any{"total_usage": uint64(1_000_000)}, "system_cpu_usage": uint64(1_000_000)},
			"memory_stats": map[string]any{"usage": uint64(64 * 1024 * 1024), "limit": uint64(8 * 1024 * 1024 * 1024)},
		})
		if flusher != nil {
			flusher.Flush()
		}
		time.Sleep(10 * time.Millisecond)
		_ = enc.Encode(map[string]any{
			"cpu_stats": map[string]any{
				"cpu_usage":        map[string]any{"total_usage": uint64(1_005_790), "percpu_usage": []uint64{1, 1, 1, 1, 1, 1, 1, 1}},
				"system_cpu_usage": uint64(1_800_000), "online_cpus": 8,
			},
			"precpu_stats": map[string]any{"cpu_usage": map[string]any{"total_usage": uint64(1_005_790)}, "system_cpu_usage": uint64(1_800_000)},
			"memory_stats": map[string]any{"usage": uint64(64 * 1024 * 1024), "limit": uint64(8 * 1024 * 1024 * 1024)},
		})
		if flusher != nil {
			flusher.Flush()
		}
		time.Sleep(10 * time.Millisecond)
		_ = enc.Encode(map[string]any{
			"cpu_stats": map[string]any{
				"cpu_usage":        map[string]any{"total_usage": uint64(1_006_620), "percpu_usage": []uint64{1, 1, 1, 1, 1, 1, 1, 1}},
				"system_cpu_usage": uint64(2_600_000), "online_cpus": 8,
			},
			// Intentionally stale/wrong: live CPU must be derived from the adjacent
			// stream frames above, not from this daemon-provided field.
			"precpu_stats": map[string]any{"cpu_usage": map[string]any{"total_usage": uint64(1_006_620)}, "system_cpu_usage": uint64(2_600_000)},
			"memory_stats": map[string]any{"usage": uint64(64 * 1024 * 1024), "limit": uint64(8 * 1024 * 1024 * 1024)},
		})
		if flusher != nil {
			flusher.Flush()
		}
		<-r.Context().Done()
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	got := make(chan Snapshot, 1)
	collector := DockerCollector{HTTP: server.Client(), StreamHTTP: server.Client(), BaseURL: server.URL}
	done := make(chan error, 1)
	go func() {
		done <- collector.Stream(ctx, func(snapshot Snapshot) {
			if len(snapshot.Containers) == 1 && snapshot.Containers[0].CPUCurrent == 0.83 {
				select {
				case got <- snapshot:
				default:
				}
				cancel()
			}
		})
	}()

	select {
	case snapshot := <-got:
		item := snapshot.Containers[0]
		if item.Component != "redis" {
			t.Fatalf("unexpected streamed container: %#v", item)
		}
		if item.CPUCurrent != 0.83 || item.CPUAverage2s != 3.31 || item.CPUPeak2s != 5.79 {
			t.Fatalf("unexpected two-sample CPU window: current=%.2f average=%.2f peak=%.2f", item.CPUCurrent, item.CPUAverage2s, item.CPUPeak2s)
		}
		if snapshot.Totals.CPUCurrent != 0.83 || snapshot.Totals.CPUAverage2s != 3.31 || snapshot.Totals.CPUPeak2s != 5.79 {
			t.Fatalf("unexpected aggregate two-sample CPU window: %#v", snapshot.Totals)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for Docker live CPU sample")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("stream returned error: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("stream did not stop after context cancellation")
	}
}

func TestDockerSnapshotFreshnessUsesOldestRunningContainerSample(t *testing.T) {
	now := time.Now().UTC()
	collector := DockerCollector{}
	info := dockerInfo{NCPU: 8, MemTotal: 8 * 1024 * 1024 * 1024}
	listed := []dockerContainerSummary{
		{ID: "a", State: "running", Labels: map[string]string{"org.nelvi.component": "core"}},
		{ID: "b", State: "running", Labels: map[string]string{"org.nelvi.component": "redis"}},
	}
	statsA := dockerStats{Read: now.Add(-250 * time.Millisecond)}
	statsB := dockerStats{Read: now.Add(-1250 * time.Millisecond)}
	stats := map[string]dockerStats{"a": statsA, "b": statsB}
	snapshot := collector.buildSnapshot(info, listed, stats, 0)
	if snapshot.SampledAt.Sub(statsB.Read.UTC()) > time.Millisecond || statsB.Read.UTC().Sub(snapshot.SampledAt) > time.Millisecond {
		t.Fatalf("snapshot sampledAt=%s want oldest=%s", snapshot.SampledAt, statsB.Read.UTC())
	}
	if snapshot.SampleAgeMs < 1100 {
		t.Fatalf("snapshot age=%dms should reflect stale row", snapshot.SampleAgeMs)
	}
}

func TestDockerCPUFromAdjacentSamplesUsesStreamCounters(t *testing.T) {
	previous := dockerStats{}
	current := dockerStats{}
	previous.CPUStats.CPUUsage.TotalUsage = 1_000_000
	previous.CPUStats.SystemCPUUsage = 1_000_000
	current.CPUStats.CPUUsage.TotalUsage = 1_005_790
	current.CPUStats.SystemCPUUsage = 1_800_000
	current.CPUStats.OnlineCPUs = 8
	// These deliberately disagree with the adjacent stream frame. The live path
	// must not use them.
	current.PreCPUStats.CPUUsage.TotalUsage = current.CPUStats.CPUUsage.TotalUsage
	current.PreCPUStats.SystemCPUUsage = current.CPUStats.SystemCPUUsage
	got, ok := dockerCPUFromAdjacentSamples(previous, current, dockerInfo{NCPU: 8})
	if !ok {
		t.Fatal("adjacent Docker stream CPU sample was not usable")
	}
	if got != 5.79 {
		t.Fatalf("adjacent Docker CPU = %.2f, want 5.79", got)
	}
}

func TestDockerCPUFromAdjacentSamplesFallsBackToReadDelta(t *testing.T) {
	previous := dockerStats{}
	current := dockerStats{}
	previous.Read = time.Unix(100, 0).UTC()
	current.Read = previous.Read.Add(time.Second)
	previous.CPUStats.CPUUsage.TotalUsage = 1_000_000_000
	current.CPUStats.CPUUsage.TotalUsage = 1_083_000_000
	// system_cpu_usage intentionally unavailable. 83ms CPU over one second is
	// 8.30% of one core.
	got, ok := dockerCPUFromAdjacentSamples(previous, current, dockerInfo{NCPU: 8})
	if !ok {
		t.Fatal("read-delta fallback was not usable")
	}
	if got != 8.30 {
		t.Fatalf("read-delta CPU = %.2f, want 8.30", got)
	}
}

func TestNativeMetricsIdentityAndMissingMeasurements(t *testing.T) {
	c := &DockerCollector{InstanceID: "test"}
	listed := []dockerContainerSummary{
		{ID: "measured", State: "running", Labels: map[string]string{"org.nelvi.component": "native-session-installed", "org.nelvi.service-id": "example.firefox"}},
		{ID: "unmeasured", State: "running", Labels: map[string]string{"org.nelvi.component": "native-session-installed", "org.nelvi.service-id": "example.other"}},
	}
	sample := dockerStats{Read: time.Now().UTC()}
	sample.MemoryStats.Usage = 1024
	sample.MemoryStats.Limit = 2048
	snap := c.buildSnapshot(dockerInfo{NCPU: 2, MemTotal: 4096}, listed, map[string]dockerStats{"measured": sample}, 0)
	for _, item := range snap.Containers {
		switch item.ID {
		case "measured":
			if !item.MetricsAvailable || item.NativeAppID != "example.firefox" || item.MemoryBytes != 1024 {
				t.Fatalf("bad measured native row: %#v", item)
			}
		case "unmeasured":
			if item.MetricsAvailable || item.NativeAppID != "example.other" {
				t.Fatalf("bad unavailable native row: %#v", item)
			}
		default:
			t.Fatal("unexpected row")
		}
	}
	if len(snap.Containers) != 2 {
		t.Fatal("missing rows")
	}
	// The existing agent image is retained by live updates. Its per-container
	// timestamp, unlike the aggregate timestamp, can establish a sample.
	legacy := Snapshot{SampledAt: time.Now().UTC(), Containers: []Container{{ID: "measured", SampledAt: sample.Read}, {ID: "unmeasured"}}}
	normalizeAgentSnapshot(&legacy, time.Now().UTC())
	if !legacy.Containers[0].MetricsAvailable || legacy.Containers[1].MetricsAvailable {
		t.Fatal("legacy availability was not preserved")
	}
}
