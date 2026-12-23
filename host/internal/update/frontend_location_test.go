package update

import (
	"os"
	"testing"
)

// The host cannot embed a file above its module, so both copies are compared.
func TestFrontendLocationEqualsTheImageFile(t *testing.T) {
	raw, err := os.ReadFile("../../../docker/frontend/nexa-location.conf")
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != FrontendLocation {
		t.Fatal("docker/frontend/nexa-location.conf differs from FrontendLocation")
	}
}
