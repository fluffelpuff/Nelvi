// Package releasebuild resolves the maintainer-owned source contract for all
// Go build tools. It is not a runtime or administrator feature selector.
package releasebuild

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type Contract struct {
	Schema, Version, ProductSeries, ReleaseType, Implementation string
	Revision                                                    int
}
type Profile struct {
	Apps map[string]string `json:"apps"`
}
type Selection struct {
	Contract
	Profile
}

var appID = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,127}$`)
var sourceDir = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,127}$`)

func Read(root string) (Selection, error) {
	var c Contract
	var catalog struct {
		Schema   string
		Series   map[string]string
		Profiles map[string]Profile
	}
	for name, target := range map[string]any{"release-contract.json": &c, "release-implementations.json": &catalog} {
		raw, e := os.ReadFile(filepath.Join(root, name))
		if e != nil {
			return Selection{}, e
		}
		if e = json.Unmarshal(raw, target); e != nil {
			return Selection{}, e
		}
	}
	version, e := os.ReadFile(filepath.Join(root, "VERSION"))
	if e != nil {
		return Selection{}, e
	}
	parts := strings.Split(c.Version, ".")
	if len(parts) != 4 || c.Version != strings.TrimSpace(string(version)) || c.Schema != "nelvi.source-release/v2" || c.ProductSeries != parts[0]+"."+parts[1] {
		return Selection{}, fmt.Errorf("invalid source release identity")
	}
	rev, e := strconv.Atoi(parts[2])
	if e != nil || rev != c.Revision {
		return Selection{}, fmt.Errorf("invalid source release revision")
	}
	if catalog.Schema != "nelvi.release-implementations/v1" || !regexp.MustCompile(`^v[1-9][0-9]*$`).MatchString(c.Implementation) || catalog.Series[c.ProductSeries] != c.Implementation {
		return Selection{}, fmt.Errorf("invalid source implementation selection")
	}
	switch c.ReleaseType {
	case "DEV", "Beta Preview", "Beta", "Stable":
	default:
		return Selection{}, fmt.Errorf("invalid release type")
	}
	profile, ok := catalog.Profiles[c.Implementation]
	if !ok || len(profile.Apps) == 0 {
		return Selection{}, fmt.Errorf("missing application selection for %s", c.Implementation)
	}
	seen := map[string]bool{}
	for id, dir := range profile.Apps {
		if !appID.MatchString(id) || !sourceDir.MatchString(dir) || seen[dir] {
			return Selection{}, fmt.Errorf("invalid application selection: %s -> %s", id, dir)
		}
		seen[dir] = true
	}
	return Selection{Contract: c, Profile: profile}, nil
}

func (s Selection) Tags(mode string) (string, error) {
	if (mode != "DEV" && mode != "MAIN") || (s.ReleaseType == "Stable" && mode != "MAIN") {
		return "", fmt.Errorf("invalid build selection")
	}
	tags := "nelvi_release,nelvi_impl_" + s.Implementation
	if mode == "DEV" {
		tags += ",nelvi_dev"
	}
	return tags, nil
}
