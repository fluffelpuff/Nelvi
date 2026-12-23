package systemmetrics

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

type DockerCollector struct {
	HTTP       *http.Client
	StreamHTTP *http.Client
	BaseURL    string
	// APIVersion is an optional override. When empty, the collector negotiates
	// the daemon's current API version through the unversioned /version endpoint.
	APIVersion string
	InstanceID string

	snapshotMu      sync.Mutex
	versionMu       sync.Mutex
	resolvedVersion string
}

type dockerInfo struct {
	NCPU          int    `json:"NCPU"`
	MemTotal      uint64 `json:"MemTotal"`
	Name          string `json:"Name"`
	ServerVersion string `json:"ServerVersion"`
}

type dockerVersion struct {
	APIVersion string `json:"ApiVersion"`
}

type dockerContainerSummary struct {
	ID     string            `json:"Id"`
	Names  []string          `json:"Names"`
	Image  string            `json:"Image"`
	State  string            `json:"State"`
	Status string            `json:"Status"`
	Labels map[string]string `json:"Labels"`
}

type dockerStats struct {
	Read     time.Time `json:"read"`
	PreRead  time.Time `json:"preread"`
	CPUStats struct {
		CPUUsage struct {
			TotalUsage  uint64   `json:"total_usage"`
			PercpuUsage []uint64 `json:"percpu_usage"`
		} `json:"cpu_usage"`
		SystemCPUUsage uint64 `json:"system_cpu_usage"`
		OnlineCPUs     uint64 `json:"online_cpus"`
	} `json:"cpu_stats"`
	PreCPUStats struct {
		CPUUsage struct {
			TotalUsage uint64 `json:"total_usage"`
		} `json:"cpu_usage"`
		SystemCPUUsage uint64 `json:"system_cpu_usage"`
	} `json:"precpu_stats"`
	MemoryStats struct {
		Usage uint64            `json:"usage"`
		Limit uint64            `json:"limit"`
		Stats map[string]uint64 `json:"stats"`
	} `json:"memory_stats"`
	Networks map[string]struct {
		RxBytes uint64 `json:"rx_bytes"`
		TxBytes uint64 `json:"tx_bytes"`
	} `json:"networks"`
	BlkIOStats struct {
		IOServiceBytesRecursive []struct {
			Op    string `json:"op"`
			Value uint64 `json:"value"`
		} `json:"io_service_bytes_recursive"`
	} `json:"blkio_stats"`
}

// Snapshot performs a single on-demand Docker collection. The Performance app
// normally uses Stream while it is open; Snapshot remains available for manual
// diagnostics and non-live callers.
func (c *DockerCollector) Snapshot(ctx context.Context) (Snapshot, error) {
	c.snapshotMu.Lock()
	defer c.snapshotMu.Unlock()

	started := time.Now()
	info, err := c.info(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	listed, err := c.listContainers(ctx)
	if err != nil {
		return Snapshot{}, err
	}

	statsByID := make(map[string]dockerStats, len(listed))
	var statsMu sync.Mutex
	sem := make(chan struct{}, 16)
	var wg sync.WaitGroup
	for i := range listed {
		item := listed[i]
		if !strings.EqualFold(item.State, "running") {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			var stats dockerStats
			if err := c.getJSON(ctx, "/containers/"+url.PathEscape(item.ID)+"/stats", url.Values{"stream": {"false"}}, &stats); err != nil {
				return
			}
			statsMu.Lock()
			statsByID[item.ID] = stats
			statsMu.Unlock()
		}()
	}
	wg.Wait()
	return c.buildSnapshot(info, listed, statsByID, time.Since(started).Milliseconds()), nil
}

// Stream continuously consumes Docker's container stats streams and publishes
// aggregate snapshots. It is intended to run only while at least one UI
// subscriber is actively viewing performance data.
func (c *DockerCollector) Stream(ctx context.Context, publish func(Snapshot)) error {
	if publish == nil {
		return fmt.Errorf("docker metrics stream requires a publish callback")
	}
	info, err := c.info(ctx)
	if err != nil {
		return err
	}
	state := &dockerLiveState{
		collector:  c,
		ctx:        ctx,
		info:       info,
		listed:     map[string]dockerContainerSummary{},
		stats:      map[string]dockerStats{},
		previous:   map[string]dockerStats{},
		cpuHistory: map[string][]float64{},
		streams:    map[string]context.CancelFunc{},
		publish:    publish,
	}
	if err := state.reconcile(); err != nil {
		return err
	}

	// Container topology changes much less frequently than stats. Keeping this
	// reconciliation loop modest avoids turning monitoring into its own load.
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	defer state.stopAll()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := state.reconcile(); err != nil && ctx.Err() == nil {
				// Existing streams remain useful if one topology refresh fails. The
				// next tick retries instead of tearing down live monitoring.
				continue
			}
		}
	}
}

type dockerLiveState struct {
	collector *DockerCollector
	ctx       context.Context
	info      dockerInfo
	publish   func(Snapshot)

	mu         sync.Mutex
	listed     map[string]dockerContainerSummary
	stats      map[string]dockerStats
	previous   map[string]dockerStats
	cpuHistory map[string][]float64
	streams    map[string]context.CancelFunc
}

func (s *dockerLiveState) reconcile() error {
	listed, err := s.collector.listContainers(s.ctx)
	if err != nil {
		return err
	}

	s.mu.Lock()
	seen := make(map[string]bool, len(listed))
	for _, item := range listed {
		seen[item.ID] = true
		s.listed[item.ID] = item
		_, running := s.streams[item.ID]
		if strings.EqualFold(item.State, "running") && !running {
			streamCtx, cancel := context.WithCancel(s.ctx)
			s.streams[item.ID] = cancel
			go s.runContainerStream(streamCtx, item.ID)
		}
		if !strings.EqualFold(item.State, "running") && running {
			s.streams[item.ID]()
			delete(s.streams, item.ID)
			delete(s.stats, item.ID)
			delete(s.previous, item.ID)
			delete(s.cpuHistory, item.ID)
		}
	}
	for id, cancel := range s.streams {
		if !seen[id] {
			cancel()
			delete(s.streams, id)
			delete(s.stats, id)
			delete(s.previous, id)
			delete(s.cpuHistory, id)
			delete(s.listed, id)
		}
	}
	for id := range s.listed {
		if !seen[id] {
			delete(s.listed, id)
		}
	}
	s.mu.Unlock()
	return nil
}

func (s *dockerLiveState) runContainerStream(ctx context.Context, id string) {
	backoff := 250 * time.Millisecond
	for ctx.Err() == nil {
		err := s.collector.consumeStatsStream(ctx, id, func(current dockerStats) {
			s.mu.Lock()
			prev, hadPrev := s.previous[id]
			s.previous[id] = current
			s.stats[id] = current

			// A live stream already gives us an ordered sequence of samples. Use the
			// immediately preceding frame from this exact stream as the CPU baseline
			// instead of trusting precpu_stats on every daemon frame. This mirrors the
			// delta Docker needs while remaining robust when Docker Desktop leaves
			// precpu_stats empty/stale on a streamed response. The first frame is only
			// a baseline and is never published as a synthetic 0.00%% CPU reading.
			if hadPrev {
				if value, ok := dockerCPUFromAdjacentSamples(prev, current, s.info); ok {
					history := append(s.cpuHistory[id], value)
					if len(history) > 2 {
						history = history[len(history)-2:]
					}
					s.cpuHistory[id] = history
				}
			}
			snapshot, ready := s.snapshotLocked()
			s.mu.Unlock()
			if ready {
				s.publish(snapshot)
			}
		})
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			backoff = 250 * time.Millisecond
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if backoff < 2*time.Second {
			backoff *= 2
		}
	}
}

func (s *dockerLiveState) snapshotLocked() (Snapshot, bool) {
	listed := make([]dockerContainerSummary, 0, len(s.listed))
	for _, item := range s.listed {
		listed = append(listed, item)
		if strings.EqualFold(item.State, "running") {
			if _, ok := s.stats[item.ID]; !ok {
				return Snapshot{}, false
			}
			// Do not report the first stream frame as 0.00%%. A CPU percentage needs
			// two ordered samples, so the live snapshot is ready only once every
			// running container has produced at least one real delta.
			if len(s.cpuHistory[item.ID]) == 0 {
				return Snapshot{}, false
			}
		}
	}
	statsCopy := make(map[string]dockerStats, len(s.stats))
	for id, stats := range s.stats {
		statsCopy[id] = stats
	}
	snapshot := s.collector.buildSnapshot(s.info, listed, statsCopy, 0)
	for i := range snapshot.Containers {
		item := &snapshot.Containers[i]
		history := s.cpuHistory[item.ID]
		if len(history) == 0 {
			item.CPUCurrent = item.CPUCoresPercent
			item.CPUAverage2s = item.CPUCoresPercent
			item.CPUPeak2s = item.CPUCoresPercent
			continue
		}
		current, average, peak := cpuWindowValues(history)
		item.CPUCurrent = current
		item.CPUCoresPercent = current
		item.CPUAverage2s = average
		item.CPUPeak2s = peak
		if s.info.NCPU > 0 {
			item.CPUPercent = round2(math.Max(0, math.Min(100, current/float64(s.info.NCPU))))
		}
	}
	recalculateCPUTotals(&snapshot)
	return snapshot, true
}

func (s *dockerLiveState) stopAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, cancel := range s.streams {
		cancel()
		delete(s.streams, id)
	}
}

func hasUsableCPUWindow(stats dockerStats) bool {
	return stats.CPUStats.SystemCPUUsage > stats.PreCPUStats.SystemCPUUsage &&
		stats.CPUStats.CPUUsage.TotalUsage >= stats.PreCPUStats.CPUUsage.TotalUsage
}

func (c *DockerCollector) consumeStatsStream(ctx context.Context, id string, onStats func(dockerStats)) error {
	version, err := c.apiVersion(ctx)
	if err != nil {
		return err
	}
	endpoint := c.endpoint(version, "/containers/"+url.PathEscape(id)+"/stats", url.Values{"stream": {"true"}})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	client := c.StreamHTTP
	if client == nil {
		client = c.HTTP
	}
	if client == nil {
		client = &http.Client{}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("docker API stats stream: HTTP %d", resp.StatusCode)
	}
	decoder := json.NewDecoder(resp.Body)
	for {
		var stats dockerStats
		if err := decoder.Decode(&stats); err != nil {
			return err
		}
		onStats(stats)
	}
}

func (c *DockerCollector) info(ctx context.Context) (dockerInfo, error) {
	var info dockerInfo
	if err := c.getJSON(ctx, "/info", nil, &info); err != nil {
		return dockerInfo{}, err
	}
	return info, nil
}

func (c *DockerCollector) listContainers(ctx context.Context) ([]dockerContainerSummary, error) {
	filters := map[string][]string{"label": {"org.nelvi.managed=true"}}
	if id := strings.TrimSpace(c.InstanceID); id != "" {
		filters["label"] = append(filters["label"], "org.nelvi.instance="+id)
	}
	encoded, _ := json.Marshal(filters)
	var listed []dockerContainerSummary
	query := url.Values{"all": {"1"}, "filters": {string(encoded)}}
	if err := c.getJSON(ctx, "/containers/json", query, &listed); err != nil {
		return nil, err
	}
	return listed, nil
}

func (c *DockerCollector) buildSnapshot(info dockerInfo, listed []dockerContainerSummary, statsByID map[string]dockerStats, durationMs int64) Snapshot {
	now := time.Now().UTC()
	// A snapshot is only as fresh as its stalest included running-container
	// sample. Using the oldest Docker read timestamp makes sampleAgeMs useful
	// for detecting one stalled stream instead of being reset by any other
	// container that happened to publish more recently.
	sampledAt := time.Time{}
	for _, item := range listed {
		if !strings.EqualFold(item.State, "running") {
			continue
		}
		stats, ok := statsByID[item.ID]
		if !ok || stats.Read.IsZero() {
			continue
		}
		read := stats.Read.UTC()
		if sampledAt.IsZero() || read.Before(sampledAt) {
			sampledAt = read
		}
	}
	if sampledAt.IsZero() {
		sampledAt = now
	}

	containers := make([]Container, 0, len(listed))
	for _, item := range listed {
		out := Container{ID: item.ID, Name: dockerName(item), Component: item.Labels["org.nelvi.component"], Image: item.Image, State: item.State, Status: item.Status}
		if out.Component == "native-session-installed" {
			out.NativeAppID = item.Labels["org.nelvi.service-id"]
		}
		if stats, ok := statsByID[item.ID]; ok {
			c.applyStats(&out, stats, info)
			out.MetricsAvailable = true
		}
		containers = append(containers, out)
	}
	sort.Slice(containers, func(i, j int) bool {
		a, b := containers[i].Component, containers[j].Component
		if a == b {
			return containers[i].Name < containers[j].Name
		}
		if a == "" {
			return false
		}
		if b == "" {
			return true
		}
		return a < b
	})

	totals := Totals{Total: len(containers)}
	for _, item := range containers {
		if strings.EqualFold(item.State, "running") {
			totals.Running++
		}
		totals.CPUPercent += item.CPUPercent
		totals.CPUCoresPercent += item.CPUCoresPercent
		totals.CPUCurrent += item.CPUCurrent
		totals.CPUAverage2s += item.CPUAverage2s
		totals.CPUPeak2s += item.CPUPeak2s
		totals.MemoryBytes += item.MemoryBytes
		if item.MemoryLimitBytes > 0 && (info.MemTotal == 0 || item.MemoryLimitBytes <= info.MemTotal) && item.MemoryLimitBytes > totals.MemoryLimitBytes {
			totals.MemoryLimitBytes = item.MemoryLimitBytes
		}
		totals.NetworkRxBytes += item.NetworkRxBytes
		totals.NetworkTxBytes += item.NetworkTxBytes
		totals.BlockReadBytes += item.BlockReadBytes
		totals.BlockWriteBytes += item.BlockWriteBytes
	}
	if totals.CPUPercent > 100 {
		totals.CPUPercent = 100
	}
	totals.CPUPercent = round2(totals.CPUPercent)
	totals.CPUCoresPercent = round2(totals.CPUCoresPercent)
	totals.CPUCurrent = round2(totals.CPUCurrent)
	totals.CPUAverage2s = round2(totals.CPUAverage2s)
	totals.CPUPeak2s = round2(totals.CPUPeak2s)
	if info.NCPU > 0 {
		totals.CPUCapacityPercent = float64(info.NCPU * 100)
	}
	if info.MemTotal > 0 {
		totals.MemoryPercent = round2(float64(totals.MemoryBytes) / float64(info.MemTotal) * 100)
	}
	if totals.MemoryLimitBytes == 0 {
		totals.MemoryLimitBytes = info.MemTotal
	}
	if totals.MemoryLimitBytes > 0 {
		totals.MemoryLimitPercent = round2(float64(totals.MemoryBytes) / float64(totals.MemoryLimitBytes) * 100)
	}
	return Snapshot{
		Available:   true,
		Provider:    "docker",
		InstanceID:  strings.TrimSpace(c.InstanceID),
		SampledAt:   sampledAt,
		SampleAgeMs: sampleAgeMs(sampledAt, now),
		DurationMs:  durationMs,
		Host:        Host{Name: info.Name, CPUCount: info.NCPU, MemoryBytes: info.MemTotal, DockerVersion: info.ServerVersion},
		Totals:      totals,
		Containers:  containers,
	}
}

func dockerName(item dockerContainerSummary) string {
	if component := strings.TrimSpace(item.Labels["org.nelvi.component"]); component != "" {
		return component
	}
	if len(item.Names) > 0 {
		return strings.TrimPrefix(item.Names[0], "/")
	}
	if len(item.ID) > 12 {
		return item.ID[:12]
	}
	return item.ID
}

func (c *DockerCollector) applyStats(out *Container, stats dockerStats, info dockerInfo) {
	online := stats.CPUStats.OnlineCPUs
	if online == 0 {
		online = uint64(len(stats.CPUStats.CPUUsage.PercpuUsage))
	}
	if online == 0 && info.NCPU > 0 {
		online = uint64(info.NCPU)
	}

	// Same CPU delta model used by Docker CLI/Desktop: each live sample carries
	// cpu_stats and precpu_stats for the immediately preceding daemon sample.
	coresPercent := dockerCPUCoresPercent(stats, info)
	out.CPUCoresPercent = coresPercent
	out.CPUCurrent = coresPercent
	out.CPUAverage2s = coresPercent
	out.CPUPeak2s = coresPercent
	out.SampledAt = stats.Read.UTC()
	if out.SampledAt.IsZero() {
		out.SampledAt = time.Now().UTC()
	}
	out.SampleAgeMs = sampleAgeMs(out.SampledAt, time.Now().UTC())
	capacityCPUs := online
	if info.NCPU > 0 {
		capacityCPUs = uint64(info.NCPU)
	}
	if capacityCPUs > 0 {
		out.CPUPercent = round2(math.Max(0, math.Min(100, coresPercent/float64(capacityCPUs))))
	}
	usage := stats.MemoryStats.Usage
	if inactive := stats.MemoryStats.Stats["inactive_file"]; inactive < usage {
		usage -= inactive
	}
	out.MemoryBytes = usage
	out.MemoryLimitBytes = stats.MemoryStats.Limit
	if info.MemTotal > 0 {
		out.MemoryPercent = round2(float64(usage) / float64(info.MemTotal) * 100)
	}
	if out.MemoryLimitBytes > 0 {
		out.MemoryLimitPercent = round2(float64(usage) / float64(out.MemoryLimitBytes) * 100)
	}
	for _, net := range stats.Networks {
		out.NetworkRxBytes += net.RxBytes
		out.NetworkTxBytes += net.TxBytes
	}
	for _, entry := range stats.BlkIOStats.IOServiceBytesRecursive {
		switch strings.ToLower(entry.Op) {
		case "read":
			out.BlockReadBytes += entry.Value
		case "write":
			out.BlockWriteBytes += entry.Value
		}
	}
}

func dockerCPUCoresPercent(stats dockerStats, info dockerInfo) float64 {
	online := stats.CPUStats.OnlineCPUs
	if online == 0 {
		online = uint64(len(stats.CPUStats.CPUUsage.PercpuUsage))
	}
	if online == 0 && info.NCPU > 0 {
		online = uint64(info.NCPU)
	}
	cpuDelta := float64(stats.CPUStats.CPUUsage.TotalUsage) - float64(stats.PreCPUStats.CPUUsage.TotalUsage)
	systemDelta := float64(stats.CPUStats.SystemCPUUsage) - float64(stats.PreCPUStats.SystemCPUUsage)
	if cpuDelta <= 0 || systemDelta <= 0 || online == 0 {
		return 0
	}
	return round2(math.Max(0, (cpuDelta/systemDelta)*float64(online)*100.0))
}

// dockerCPUFromAdjacentSamples calculates CPU from two consecutive frames of
// the same open Docker stats stream. On Linux, Docker's system_cpu_usage delta
// is the closest parity path to docker stats. If a daemon/desktop build omits
// that counter, the read timestamps provide a safe stream-local fallback:
// container CPU nanoseconds / wall-clock nanoseconds * 100 gives Docker's
// core-style percentage (one fully used core == 100%%).
func dockerCPUFromAdjacentSamples(previous, current dockerStats, info dockerInfo) (float64, bool) {
	if current.CPUStats.CPUUsage.TotalUsage < previous.CPUStats.CPUUsage.TotalUsage {
		return 0, false
	}
	cpuDelta := float64(current.CPUStats.CPUUsage.TotalUsage - previous.CPUStats.CPUUsage.TotalUsage)

	online := current.CPUStats.OnlineCPUs
	if online == 0 {
		online = uint64(len(current.CPUStats.CPUUsage.PercpuUsage))
	}
	if online == 0 && info.NCPU > 0 {
		online = uint64(info.NCPU)
	}

	if current.CPUStats.SystemCPUUsage > previous.CPUStats.SystemCPUUsage && online > 0 {
		systemDelta := float64(current.CPUStats.SystemCPUUsage - previous.CPUStats.SystemCPUUsage)
		return round2(math.Max(0, (cpuDelta/systemDelta)*float64(online)*100.0)), true
	}

	if !previous.Read.IsZero() && !current.Read.IsZero() && current.Read.After(previous.Read) {
		wallDelta := float64(current.Read.Sub(previous.Read).Nanoseconds())
		if wallDelta > 0 {
			return round2(math.Max(0, (cpuDelta/wallDelta)*100.0)), true
		}
	}
	return 0, false
}

func cpuWindowValues(history []float64) (current, average, peak float64) {
	if len(history) == 0 {
		return 0, 0, 0
	}
	current = history[len(history)-1]
	peak = history[0]
	for _, value := range history {
		average += value
		if value > peak {
			peak = value
		}
	}
	average /= float64(len(history))
	return round2(current), round2(average), round2(peak)
}

func recalculateCPUTotals(snapshot *Snapshot) {
	if snapshot == nil {
		return
	}
	snapshot.Totals.CPUPercent = 0
	snapshot.Totals.CPUCoresPercent = 0
	snapshot.Totals.CPUCurrent = 0
	snapshot.Totals.CPUAverage2s = 0
	snapshot.Totals.CPUPeak2s = 0
	for _, item := range snapshot.Containers {
		snapshot.Totals.CPUPercent += item.CPUPercent
		snapshot.Totals.CPUCoresPercent += item.CPUCurrent
		snapshot.Totals.CPUCurrent += item.CPUCurrent
		snapshot.Totals.CPUAverage2s += item.CPUAverage2s
		snapshot.Totals.CPUPeak2s += item.CPUPeak2s
	}
	if snapshot.Totals.CPUPercent > 100 {
		snapshot.Totals.CPUPercent = 100
	}
	snapshot.Totals.CPUPercent = round2(snapshot.Totals.CPUPercent)
	snapshot.Totals.CPUCoresPercent = round2(snapshot.Totals.CPUCoresPercent)
	snapshot.Totals.CPUCurrent = round2(snapshot.Totals.CPUCurrent)
	snapshot.Totals.CPUAverage2s = round2(snapshot.Totals.CPUAverage2s)
	snapshot.Totals.CPUPeak2s = round2(snapshot.Totals.CPUPeak2s)
}

func sampleAgeMs(sampledAt, now time.Time) int64 {
	if sampledAt.IsZero() || now.Before(sampledAt) {
		return 0
	}
	return now.Sub(sampledAt).Milliseconds()
}

func (c *DockerCollector) apiVersion(ctx context.Context) (string, error) {
	if override := normalizeAPIVersion(c.APIVersion); override != "" {
		return override, nil
	}
	c.versionMu.Lock()
	defer c.versionMu.Unlock()
	if c.resolvedVersion != "" {
		return c.resolvedVersion, nil
	}
	var version dockerVersion
	if err := c.getJSONUnversioned(ctx, "/version", nil, &version); err != nil {
		return "", fmt.Errorf("negotiate Docker API version: %w", err)
	}
	resolved := normalizeAPIVersion(version.APIVersion)
	if resolved == "" {
		return "", fmt.Errorf("Docker /version did not report ApiVersion")
	}
	c.resolvedVersion = resolved
	return resolved, nil
}

func normalizeAPIVersion(value string) string {
	value = strings.Trim(strings.TrimSpace(value), "/")
	if value == "" {
		return ""
	}
	if !strings.HasPrefix(value, "v") {
		value = "v" + value
	}
	return value
}

func (c *DockerCollector) getJSON(ctx context.Context, path string, query url.Values, target any) error {
	version, err := c.apiVersion(ctx)
	if err != nil {
		return err
	}
	return c.getJSONEndpoint(ctx, c.endpoint(version, path, query), path, target)
}

func (c *DockerCollector) getJSONUnversioned(ctx context.Context, path string, query url.Values, target any) error {
	return c.getJSONEndpoint(ctx, c.endpoint("", path, query), path, target)
}

func (c *DockerCollector) endpoint(version, path string, query url.Values) string {
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if base == "" {
		base = "http://docker"
	}
	endpoint := base
	if version != "" {
		endpoint += "/" + strings.Trim(version, "/")
	}
	endpoint += path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	return endpoint
}

func (c *DockerCollector) getJSONEndpoint(ctx context.Context, endpoint, path string, target any) error {
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("docker API %s: HTTP %d", path, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(target)
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
