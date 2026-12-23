package update

import (
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"fmt"
	"nelvi.host/internal/hostpath"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type sourceReleaseContract struct {
	Schema         string `json:"schema"`
	Version        string `json:"version"`
	ProductSeries  string `json:"productSeries"`
	Revision       int    `json:"revision"`
	ReleaseType    string `json:"releaseType"`
	BuildMode      string `json:"buildMode,omitempty"`
	Implementation string `json:"implementation,omitempty"`
}

func validBuildSelection(releaseType, buildMode string) bool {
	switch releaseType {
	case "DEV", "Beta Preview", "Beta", "Stable":
	default:
		return false
	}
	return (buildMode == "MAIN" || buildMode == "DEV") && (releaseType != "Stable" || buildMode == "MAIN")
}

func readReleaseContract(path, version string, compiled bool) (sourceReleaseContract, error) {
	var c sourceReleaseContract
	raw, err := hostpath.SafeFile(path)
	if err != nil {
		return c, err
	}
	return parseReleaseContract(raw, version, compiled)
}

func parseReleaseContract(raw []byte, version string, compiled bool) (sourceReleaseContract, error) {
	var c sourceReleaseContract
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, err
	}
	if !hostpath.ProductReleasePattern.MatchString(version) || c.Version != version {
		return c, errors.New("RELEASE_CONTRACT_VERSION_MISMATCH")
	}
	// Existing diagnostic and previously installed releases have only a version.
	// Do not infer their release type; new source builds always require the contract.
	if compiled && c.Schema == "" && c.ReleaseType == "" && c.BuildMode == "" && c.ProductSeries == "" && c.Revision == 0 && c.Implementation == "" {
		return c, nil
	}
	parts := strings.Split(version, ".")
	revision, err := strconv.Atoi(parts[2])
	if err != nil || c.ProductSeries != parts[0]+"."+parts[1] || c.Revision != revision {
		return c, errors.New("INVALID_RELEASE_CONTRACT")
	}
	switch c.Schema {
	case "nelvi.source-release/v1":
		if !compiled || c.Implementation != "" {
			return c, errors.New("SOURCE_IMPLEMENTATION_REQUIRED")
		}
	case "nelvi.source-release/v2":
		if !implementationPattern.MatchString(c.Implementation) {
			return c, errors.New("INVALID_RELEASE_IMPLEMENTATION")
		}
	default:
		return c, errors.New("INVALID_RELEASE_CONTRACT_SCHEMA")
	}
	mode := c.BuildMode
	if !compiled {
		if mode != "" {
			return c, errors.New("SOURCE_BUILD_MODE_NOT_ALLOWED")
		}
		mode = "MAIN"
	}
	if !validBuildSelection(c.ReleaseType, mode) {
		return c, errors.New("INVALID_RELEASE_BUILD_SELECTION")
	}
	return c, nil
}

// ResolveBuildMode preserves MAIN as the default for pre-contract artifacts.
// A supplied mode is never normalized or silently substituted.
func ResolveBuildMode(mode string) (string, error) {
	if mode == "" {
		return "MAIN", nil
	}
	if mode != "MAIN" && mode != "DEV" {
		return "", errors.New("INVALID_BUILD_MODE")
	}
	return mode, nil
}

var implementationPattern = regexp.MustCompile(`^v[1-9][0-9]*$`)

// Validate the maintainer's catalog, not an administrator environment variable.
func sourceContract(root, version string) (sourceReleaseContract, error) {
	c, err := readReleaseContract(filepath.Join(root, "src", "release-contract.json"), version, false)
	if err != nil {
		return c, err
	}
	raw, err := hostpath.SafeFile(filepath.Join(root, "src", "release-implementations.json"))
	if err != nil {
		return c, err
	}
	var catalog struct {
		Schema   string            `json:"schema"`
		Series   map[string]string `json:"series"`
		Profiles map[string]struct {
			Apps map[string]string `json:"apps"`
		} `json:"profiles"`
	}
	if err = json.Unmarshal(raw, &catalog); err != nil {
		return c, err
	}
	if catalog.Schema != "nelvi.release-implementations/v1" || catalog.Series[c.ProductSeries] != c.Implementation || len(catalog.Profiles[c.Implementation].Apps) == 0 {
		return c, errors.New("SOURCE_IMPLEMENTATION_SELECTION_MISMATCH")
	}
	seen := map[string]bool{}
	for id, dir := range catalog.Profiles[c.Implementation].Apps {
		if !appSelectionID.MatchString(id) || !appSelectionDir.MatchString(dir) || seen[dir] {
			return c, errors.New("INVALID_RELEASE_APP_SELECTION")
		}
		seen[dir] = true
	}
	return c, nil
}

var appSelectionID = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,127}$`)
var appSelectionDir = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,127}$`)

// ValidateSourceBuildSelection is called before any instance or build mutation.
func ValidateSourceBuildSelection(root, version, mode string) (string, error) {
	mode, err := ResolveBuildMode(mode)
	if err != nil {
		return "", err
	}
	c, err := sourceContract(root, version)
	if err != nil {
		return "", fmt.Errorf("SOURCE_RELEASE_CONTRACT_INVALID: %w", err)
	}
	if !validBuildSelection(c.ReleaseType, mode) {
		return "", errors.New("INVALID_RELEASE_BUILD_SELECTION")
	}
	return c.ReleaseType, nil
}

// ReleaseArtifact identifies the immutable host artifact for the product and mode.
func ReleaseArtifact(version, mode string) (string, error) {
	return hostpath.ReleaseArtifact(version, mode)
}

// CheckBuildSelection prevents accidentally adopting another compiled variant.
func (m Manifest) CheckBuildSelection(mode, releaseType string) error {
	expected, err := ResolveBuildMode(mode)
	if err != nil {
		return err
	}
	actual, err := ResolveBuildMode(m.BuildMode)
	if err != nil {
		return err
	}
	if actual != expected {
		return fmt.Errorf("RELEASE_BUILD_MODE_CONFLICT: installed artifact %s, requested %s", actual, expected)
	}
	if releaseType != "" && m.ReleaseType != releaseType {
		return errors.New("RELEASE_TYPE_MISMATCH")
	}
	return nil
}

// CheckSourceSelection binds a cached artifact to the current source declaration.
func (m Manifest) CheckSourceSelection(root, mode string) error {
	c, err := sourceContract(root, m.Version)
	if err != nil {
		return err
	}
	if err = m.CheckBuildSelection(mode, c.ReleaseType); err != nil {
		return err
	}
	if m.Implementation != c.Implementation {
		return errors.New("RELEASE_IMPLEMENTATION_MISMATCH")
	}
	return nil
}

// VerifyServedBuild checks the HTTP response, not merely the path or image tag.
func (m Manifest) VerifyServedBuild(raw []byte) error {
	c, err := parseReleaseContract(raw, m.Version, true)
	if err != nil {
		return err
	}
	if c.Version != m.Version || c.ReleaseType != m.ReleaseType || c.BuildMode != m.BuildMode || c.Implementation != m.Implementation {
		return errors.New("SERVED_RELEASE_BUILD_CONTRACT_MISMATCH")
	}
	return nil
}

func verifyCoreBuildMode(path, expected, implementation string) error {
	if expected == "" {
		return nil
	} // pre-contract retained releases
	info, err := buildinfo.ReadFile(path)
	if err != nil {
		return errors.New("CORE_BUILD_METADATA_MISSING")
	}
	mode := "MAIN"
	selected := ""
	releaseTag := false
	for _, setting := range info.Settings {
		if setting.Key != "-tags" {
			continue
		}
		for _, tag := range strings.FieldsFunc(setting.Value, func(r rune) bool { return r == ',' || r == ' ' }) {
			if tag == "nelvi_release" {
				releaseTag = true
			}
			if strings.HasPrefix(tag, "nelvi_impl_") {
				if selected != "" {
					return errors.New("CORE_MULTIPLE_IMPLEMENTATIONS")
				}
				selected = strings.TrimPrefix(tag, "nelvi_impl_")
			}
			if tag == "nelvi_dev" {
				mode = "DEV"
			}
		}
	}
	if implementation != "" && (!releaseTag || selected != implementation) {
		return errors.New("CORE_IMPLEMENTATION_MISMATCH")
	}
	if mode != expected {
		return errors.New("CORE_BUILD_MODE_MISMATCH")
	}
	return nil
}
