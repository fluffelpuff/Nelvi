package systemmetrics

import (
	"context"
	"time"
)

type Provider interface {
	Snapshot(context.Context) (Snapshot, error)
}

// LiveProvider extends a snapshot provider with an explicit active-view
// lifecycle. StartLive begins continuous collection, StopLive releases it.
// Providers that do not implement this interface continue to work in snapshot
// mode.
type LiveProvider interface {
	Provider
	StartLive(context.Context) error
	StopLive(context.Context) error
}

type Host struct {
	Name          string `json:"name,omitempty"`
	CPUCount      int    `json:"cpuCount"`
	MemoryBytes   uint64 `json:"memoryBytes"`
	DockerVersion string `json:"dockerVersion,omitempty"`
}

type Totals struct {
	CPUPercent         float64 `json:"cpuPercent"`
	CPUCoresPercent    float64 `json:"cpuCoresPercent"`
	CPUCurrent         float64 `json:"cpuCurrent"`
	CPUAverage2s       float64 `json:"cpuAverage2s"`
	CPUPeak2s          float64 `json:"cpuPeak2s"`
	CPUCapacityPercent float64 `json:"cpuCapacityPercent"`
	MemoryBytes        uint64  `json:"memoryBytes"`
	MemoryPercent      float64 `json:"memoryPercent"`
	MemoryLimitBytes   uint64  `json:"memoryLimitBytes"`
	MemoryLimitPercent float64 `json:"memoryLimitPercent"`
	NetworkRxBytes     uint64  `json:"networkRxBytes"`
	NetworkTxBytes     uint64  `json:"networkTxBytes"`
	BlockReadBytes     uint64  `json:"blockReadBytes"`
	BlockWriteBytes    uint64  `json:"blockWriteBytes"`
	Running            int     `json:"running"`
	Total              int     `json:"total"`
}

type Container struct {
	ID                 string    `json:"id"`
	Name               string    `json:"name"`
	Component          string    `json:"component,omitempty"`
	NativeAppID        string    `json:"nativeAppId,omitempty"`
	MetricsAvailable   bool      `json:"metricsAvailable"`
	Image              string    `json:"image,omitempty"`
	State              string    `json:"state"`
	Status             string    `json:"status,omitempty"`
	CPUPercent         float64   `json:"cpuPercent"`
	CPUCoresPercent    float64   `json:"cpuCoresPercent"`
	CPUCurrent         float64   `json:"cpuCurrent"`
	CPUAverage2s       float64   `json:"cpuAverage2s"`
	CPUPeak2s          float64   `json:"cpuPeak2s"`
	SampledAt          time.Time `json:"sampledAt,omitempty"`
	SampleAgeMs        int64     `json:"sampleAgeMs"`
	MemoryBytes        uint64    `json:"memoryBytes"`
	MemoryLimitBytes   uint64    `json:"memoryLimitBytes"`
	MemoryPercent      float64   `json:"memoryPercent"`
	MemoryLimitPercent float64   `json:"memoryLimitPercent"`
	NetworkRxBytes     uint64    `json:"networkRxBytes"`
	NetworkTxBytes     uint64    `json:"networkTxBytes"`
	BlockReadBytes     uint64    `json:"blockReadBytes"`
	BlockWriteBytes    uint64    `json:"blockWriteBytes"`
}

type Snapshot struct {
	SchemaVersion int         `json:"schemaVersion"`
	WarmingUp     bool        `json:"warmingUp"`
	MetricsReady  bool        `json:"metricsReady"`
	Cached        bool        `json:"cached"`
	AgentVersion  string      `json:"agentVersion,omitempty"`
	AgentBuild    string      `json:"agentBuild,omitempty"`
	Available     bool        `json:"available"`
	Provider      string      `json:"provider"`
	InstanceID    string      `json:"instanceId,omitempty"`
	SampledAt     time.Time   `json:"sampledAt"`
	SampleAgeMs   int64       `json:"sampleAgeMs"`
	DurationMs    int64       `json:"durationMs"`
	Host          Host        `json:"host"`
	Totals        Totals      `json:"totals"`
	Containers    []Container `json:"containers"`
	Error         string      `json:"error,omitempty"`
}
