package server

import (
	"testing"

	"nelvi/internal/runtimeprovider"
)

func TestOnlyAnExplicitlyDisabledHostPlanSwitchesNativeRuntimeOff(t *testing.T) {
	disabled := `{"schema":"nelvi.host-runtime-plan/v1","instance":"example","nativeRuntimeDisabled":true}`
	if got, want := disabledManagedNativeProvider([]byte(disabled)), runtimeprovider.ManagedNativeProviderID("example"); got != want {
		t.Fatalf("disabled plan was not recognized: %q", got)
	}
	for _, enabled := range []string{`{"schema":"nelvi.host-runtime-plan/v1","instance":"example"}`, `{}`, ``} {
		if disabledManagedNativeProvider([]byte(enabled)) != "" {
			t.Fatalf("plan %q must not switch the Native Runtime off", enabled)
		}
	}
}
