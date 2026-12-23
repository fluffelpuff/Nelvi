package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"nelvi/internal/buildinfo"
	"nelvi/internal/cluster"
	"nelvi/internal/config"
)

// Managed Core binaries and distributions must come from the same immutable release.
// Direct/non-managed Core invocations retain their configured distribution directory.
func selectManagedDistribution(cfg *config.Config) error {
	if strings.EqualFold(strings.TrimSpace(cfg.NodeKind), cluster.NodeFileService) {
		return nil
	}
	raw, err := os.ReadFile("/nelvi/instance/runtime/active-release")
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	artifact := buildinfo.Version
	if buildinfo.BuildMode == "DEV" {
		artifact += "-dev"
	}
	if strings.TrimSpace(string(raw)) != artifact {
		return errors.New("managed release pointer does not match Core build")
	}
	distribution := filepath.Join("/nelvi/releases", artifact, "distribution")
	info, err := os.Stat(distribution)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("managed distribution is not a directory")
	}
	cfg.DistributionDir = distribution
	return nil
}
