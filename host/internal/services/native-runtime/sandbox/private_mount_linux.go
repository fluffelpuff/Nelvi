//go:build linux

package sandbox

import (
	"errors"
	"path/filepath"
	"strings"
)

func verifyPrivateReadOnlyMount(raw, source string) (string, error) {
	if !filepath.IsAbs(source) || filepath.Clean(source) != source || strings.ContainsAny(source, " \\\t\n") {
		return "", errors.New("NATIVE_PRIVATE_MOUNT_PATH")
	}
	id := ""
	for _, line := range strings.Split(raw, "\n") {
		left, _, ok := strings.Cut(line, " - ")
		f := strings.Fields(left)
		if !ok || len(f) < 6 {
			continue
		}
		if strings.HasPrefix(f[4], source+"/") {
			return "", errors.New("NATIVE_PRIVATE_MOUNT_NESTED")
		}
		if f[4] != source {
			continue
		}
		if id != "" {
			return "", errors.New("NATIVE_PRIVATE_MOUNT_MULTIPLE_MOUNTS")
		}
		ro := false
		for _, opt := range strings.Split(f[5], ",") {
			if opt == "ro" {
				ro = true
			}
		}
		if !ro {
			return "", errors.New("NATIVE_PRIVATE_MOUNT_NOT_READONLY")
		}
		for _, opt := range f[6:] {
			if strings.HasPrefix(opt, "shared:") || strings.HasPrefix(opt, "master:") || strings.HasPrefix(opt, "propagate_from:") {
				return "", errors.New("NATIVE_PRIVATE_MOUNT_PROPAGATION")
			}
		}
		id = f[0]
	}
	if id == "" {
		return "", errors.New("NATIVE_PRIVATE_MOUNT_MOUNT_REQUIRED")
	}
	return id, nil
}
