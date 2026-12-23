package runtimeprovider

import (
	"nelvi/internal/networkgateway"
	"time"
)

// ResourceMetrics is the Docker stats representation shared by service
// diagnostics and Native sessions. It is not a reservation.
type ResourceMetrics struct {
	CPUPercent    string `json:"cpuPercent,omitempty"`
	MemoryUsage   string `json:"memoryUsage,omitempty"`
	MemoryPercent string `json:"memoryPercent,omitempty"`
	PIDs          string `json:"pids,omitempty"`
}

type ResourceObservation struct {
	Available  bool             `json:"available"`
	ObservedAt time.Time        `json:"observedAt"`
	Metrics    *ResourceMetrics `json:"metrics,omitempty"`
}

const NativeResourceMetricsAction = "native-metrics"
const NativeResourceMetricsCapability = "session.native.metrics"

// Fixed diagnostic codes only; never persist or expose provider stderr as a
// localized runtime failure. The session ID is the stable diagnostic reference.
func ValidNativeDiagnosticCode(code string) bool {
	switch code {
	case "NATIVE_START_PROCESS_EXITED", "NATIVE_START_PREPARATION_FAILED", "NATIVE_DISPLAY_INITIALIZATION_FAILED", "NATIVE_RUNTIME_EVIDENCE_UNAVAILABLE", "NATIVE_RUNTIME_TIMEOUT", "NATIVE_RUNTIME_STORAGE_FAILED", "NATIVE_RUNTIME_ISOLATION_FAILED", "NATIVE_RUNTIME_RESOURCE_FAILED":
		return true
	default:
		return false
	}
}

const NativeDiagnosticsAction = "native-diagnostics"
const NativeRawDiagnosticsAction = "native-diagnostics-raw"

// Administrative evidence, never attached to ordinary user session responses.
type NativeDiagnosticEvidence struct {
	ID              string                                `json:"id"`
	Revision        string                                `json:"revision"`
	Phase           string                                `json:"phase"`
	Stage           string                                `json:"stage,omitempty"`
	Component       string                                `json:"component,omitempty"`
	Code            string                                `json:"code,omitempty"`
	ObservedAt      time.Time                             `json:"observedAt,omitempty"`
	ExitCode        *int                                  `json:"exitCode,omitempty"`
	Signal          *int                                  `json:"signal,omitempty"`
	CleanupComplete bool                                  `json:"cleanupComplete"`
	Resources       map[string]string                     `json:"resources,omitempty"`
	GatewayStatus   string                                `json:"gatewayStatus,omitempty"`
	Gateway         *networkgateway.NativeGatewayEvidence `json:"gateway,omitempty"`
	RawAvailable    bool                                  `json:"rawAvailable"`
	RawOutput       []byte                                `json:"rawOutput,omitempty"`
}
