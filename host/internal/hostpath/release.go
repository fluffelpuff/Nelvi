package hostpath

import (
	"errors"
	"regexp"
	"strings"
)

var ProductReleasePattern = regexp.MustCompile(`^\d{2}\.(0[1-9]|1[0-2])\.\d{1,3}\.\d{6}[1-9]\d*$`)
var ArtifactReleasePattern = regexp.MustCompile(`^\d{2}\.(0[1-9]|1[0-2])\.\d{1,3}\.\d{6}[1-9]\d*(-dev)?$`)

// Release references are host artifact identities, not public version strings.
func ProductVersion(ref string) string { return strings.TrimSuffix(ref, "-dev") }
func ArtifactMode(ref string) string {
	if strings.HasSuffix(ref, "-dev") {
		return "DEV"
	}
	return "MAIN"
}
func ReleaseArtifact(version, mode string) (string, error) {
	if !ProductReleasePattern.MatchString(version) {
		return "", errors.New("INVALID_PRODUCT_RELEASE")
	}
	switch mode {
	case "", "MAIN":
		return version, nil
	case "DEV":
		return version + "-dev", nil
	default:
		return "", errors.New("INVALID_BUILD_MODE")
	}
}
