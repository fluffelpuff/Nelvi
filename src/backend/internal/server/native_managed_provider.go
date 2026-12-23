package server

import (
	"encoding/json"
	"nelvi/internal/buildinfo"
	"nelvi/internal/runtimeprovider"
	"os"
)

// The host update publishes this marker into the existing read-only runtime
// directory. No Core container replacement or mutable Core configuration.
func (s *Server) installedProviderEnabled(p runtimeprovider.Provider) bool {
	raw, err := os.ReadFile("/nelvi/instance/runtime/host-plan.json")
	if err == nil && len(raw) <= 1<<20 {
		if disabledManagedNativeProvider(raw) != "" {
			return false
		}
		return s.cfg.NativeInstalledProviderEnabled || managedNativeProviderPlan(raw, p)
	}
	return s.cfg.NativeInstalledProviderEnabled
}
func managedNativeProviderPlan(raw []byte, p runtimeprovider.Provider) bool {
	var plan struct {
		Schema                string `json:"schema"`
		Instance              string `json:"instance"`
		Release               string `json:"release"`
		NativeRuntimeDisabled bool   `json:"nativeRuntimeDisabled"`
		Managed               bool   `json:"managedNativeEgress"`
		Provider              bool   `json:"managedNativeProvider"`
		NativeRuntimeContract string `json:"nativeRuntimeContract"`
	}
	return json.Unmarshal(raw, &plan) == nil && plan.Schema == "nelvi.host-runtime-plan/v1" && plan.Instance != "" && plan.Release == runningReleaseArtifact() && !plan.NativeRuntimeDisabled && (plan.Managed || plan.Provider) && (plan.Managed || !runtimeprovider.HasCapabilities(p, []string{runtimeprovider.NativePublicInternetCapability})) && p.ID == runtimeprovider.ManagedNativeProviderID(plan.Instance) && p.Endpoint == runtimeprovider.ManagedNativeEndpoint && p.Version == buildinfo.Version && p.Metadata["managedNative"] == true && (plan.NativeRuntimeContract == "" || (plan.NativeRuntimeContract == runtimeprovider.NativeRuntimeV2Contract && p.Metadata["nativeRuntimeContract"] == plan.NativeRuntimeContract))
}

func selectedNativeV2Provider(raw []byte) string {
	var plan struct {
		Schema, Instance, Release, NativeRuntimeContract string
		NativeRuntimeDisabled                            bool
	}
	if json.Unmarshal(raw, &plan) != nil || plan.Schema != "nelvi.host-runtime-plan/v1" || plan.Instance == "" || plan.Release != runningReleaseArtifact() || plan.NativeRuntimeDisabled || plan.NativeRuntimeContract != runtimeprovider.NativeRuntimeV2Contract {
		return ""
	}
	return runtimeprovider.ManagedNativeProviderID(plan.Instance)
}

// A disabled host plan is authoritative even when a previous provider row
// is retained for audit or recovery. It does not authorize removal of data.
func disabledManagedNativeProvider(raw []byte) string {
	var plan struct {
		Schema, Instance      string
		NativeRuntimeDisabled bool
	}
	if json.Unmarshal(raw, &plan) != nil || plan.Schema != "nelvi.host-runtime-plan/v1" || plan.Instance == "" || !plan.NativeRuntimeDisabled {
		return ""
	}
	return runtimeprovider.ManagedNativeProviderID(plan.Instance)
}

func disabledNativeProviderID() string {
	raw, err := os.ReadFile("/nelvi/instance/runtime/host-plan.json")
	if err != nil || len(raw) > 1<<20 {
		return ""
	}
	return disabledManagedNativeProvider(raw)
}
