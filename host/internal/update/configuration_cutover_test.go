package update

import (
	"strings"
	"testing"

	"nelvi.host/internal/instances"
)

func TestConfigurationCutoverUsesDeploymentEnvironment(t *testing.T) {
	source := instances.SystemConfiguration{Edition: "basic", PublicOrigin: "https://old.example.test", Distribution: "nelvi"}
	target := source
	target.Edition = "enterprise"
	target.AdminWorkspace = true
	target.PublicOrigin = "https://new.example.test"
	target.ComposeEnabled = true
	target.TerminalRuntimeDisabled = true
	// These non-configuration fields must remain exactly as installed.
	const unchanged = "NELVI_INSTANCE_ID=sample\nNELVI_POSTGRES_PASSWORD=fixture-password\nNELVI_SECRETS_MASTER_KEY=fixture-key\n"
	var input strings.Builder
	input.WriteString(unchanged)
	for key, value := range source.DeploymentEnvironment() {
		input.WriteString(key + "=" + value + "\n")
	}
	raw, err := editionEnvironment([]byte(input.String()), source, target)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), unchanged) {
		t.Fatal("existing instance identity or secrets changed")
	}
	for key, value := range target.DeploymentEnvironment() {
		if !strings.Contains(string(raw), key+"="+value+"\n") {
			t.Fatalf("target setting not applied: %s", key)
		}
	}
	// The same projection also leaves an unchanged configuration unchanged.
	if same, err := editionEnvironment(raw, target, target); err != nil || string(same) != string(raw) {
		t.Fatalf("same-version configuration changed: %v", err)
	}
	if _, err := editionEnvironment([]byte(input.String()+"NELVI_PUBLIC_ORIGIN=https://foreign.example.test\n"), source, target); err == nil {
		t.Fatal("duplicate deployment setting accepted")
	}
}
