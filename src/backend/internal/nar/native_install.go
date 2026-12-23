package nar

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

const NativeRuntimeContractV2 = "nelvi.native-runtime/v2"

// NativeInstallSpec is a signed installation request, not repository trust or
// a resolved revision. Core must authorize repository identities and bind the
// exact signed indexes, package digests, architecture and runtime base.
type NativeInstallSpec struct {
	BaseContract string   `json:"baseContract"`
	Distribution string   `json:"distribution"`
	Repositories []string `json:"repositories"`
	Packages     []string `json:"packages"`
	Launcher     []string `json:"launcher"`
}

var apkRequestName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9+_.-]{0,127}$`)
var apkLauncher = regexp.MustCompile(`^/usr/bin/[a-zA-Z0-9][a-zA-Z0-9+_.-]{0,127}$`)

func (s NativeInstallSpec) Validate() error {
	if s.BaseContract != NativeRuntimeContractV2 || s.Distribution != "alpine:3.22" {
		return errors.New("nativeInstall requires Alpine 3.22 runtime v2")
	}
	for _, group := range []struct {
		values []string
		max    int
	}{{s.Repositories, 16}, {s.Packages, 64}} {
		if len(group.values) == 0 || len(group.values) > group.max {
			return errors.New("nativeInstall list count out of bounds")
		}
		seen := map[string]bool{}
		for _, v := range group.values {
			if !apkRequestName.MatchString(v) || strings.HasSuffix(v, "+") || strings.HasSuffix(v, "-") || seen[v] {
				return errors.New("invalid or duplicate nativeInstall identifier")
			}
			seen[v] = true
		}
	}
	if len(s.Launcher) == 0 || len(s.Launcher) > 32 || !apkLauncher.MatchString(s.Launcher[0]) {
		return errors.New("nativeInstall requires a bounded guest /usr/bin executable")
	}
	for _, arg := range s.Launcher {
		if len(arg) > 4096 || !utf8.ValidString(arg) || strings.IndexByte(arg, 0) >= 0 {
			return errors.New("invalid nativeInstall launcher argument")
		}
	}
	return nil
}

// ValidateInstall separates the APK contract from v1 image provisioning. The
// existing Validate method deliberately continues to require a v1 image.
func (n NativeAppSpec) ValidateInstall(s NativeInstallSpec) error {
	if err := n.ValidateAPKRuntime(); err != nil {
		return err
	}
	return s.Validate()
}

// ValidateAPKRuntime validates the execution resource declaration only. The
// signed installation contract and prepared revision remain separate evidence.
func (n NativeAppSpec) ValidateAPKRuntime() error {
	if n.Image != "" || n.ImageID != "" {
		return errors.New("nativeInstall cannot declare Docker images")
	}
	return n.validateResources()
}

func nativeInstallMap(s NativeInstallSpec) map[string]any {
	return map[string]any{"baseContract": s.BaseContract, "distribution": s.Distribution, "repositories": stringsToAny(s.Repositories), "packages": stringsToAny(s.Packages), "launcher": stringsToAny(s.Launcher)}
}
func nativeInstallFromMap(m map[string]any) (NativeInstallSpec, error) {
	var s NativeInstallSpec
	fields := []string{"baseContract", "distribution", "repositories", "packages", "launcher"}
	if err := keys(m, fields, fields); err != nil {
		return s, err
	}
	var err error
	if s.BaseContract, err = text(m, "baseContract", true); err != nil {
		return s, err
	}
	if s.Distribution, err = text(m, "distribution", true); err != nil {
		return s, err
	}
	if s.Repositories, err = textArray(m, "repositories"); err != nil {
		return s, err
	}
	if s.Packages, err = textArray(m, "packages"); err != nil {
		return s, err
	}
	if s.Launcher, err = textArray(m, "launcher"); err != nil {
		return s, err
	}
	return s, s.Validate()
}
