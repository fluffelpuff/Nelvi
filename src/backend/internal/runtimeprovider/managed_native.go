package runtimeprovider

import (
	"nelvi/internal/nar"
	"strings"
)

const ManagedNativeEndpoint = "http://nelvi-service-controller:8091"
const NativeRuntimeV2Contract = nar.NativeRuntimeContractV2

func ManagedNativeProviderID(instance string) string {
	return "native-managed-" + strings.TrimSpace(instance)
}
func InstalledNativeCapabilities() []string {
	return []string{"app.native.installed", "process.native", "display.wayland", "display.stream", "input.pointer", "input.keyboard", "display.resize"}
}
