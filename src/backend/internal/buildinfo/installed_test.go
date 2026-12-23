package buildinfo

import "testing"

func TestInstalledVersionUsesActiveCoreBinary(t *testing.T) {
	for _, oldImageVersion := range []string{"26.10.0.2610231", "26.11.0.2611174", "stable", ""} {
		t.Run(oldImageVersion, func(t *testing.T) {
			t.Setenv("NELVI_INSTALLED_VERSION", oldImageVersion)
			if got := InstalledVersion(); got != Version {
				t.Fatalf("installed version must match active Core binary %s, got %s (image %s)", Version, got, oldImageVersion)
			}
		})
	}
}
