// Package hostpath resolves local registry paths without following symlinks.
package hostpath

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

var validID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)

func ValidateID(id string) error {
	if !validID.MatchString(id) {
		return fmt.Errorf("invalid Nelvi instance ID")
	}
	return nil
}

func Home(explicit string) (string, error) {
	if explicit == "" {
		explicit = os.Getenv("NELVI_HOME")
	}
	if explicit == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		switch runtime.GOOS {
		case "darwin":
			explicit = filepath.Join(home, "Library", "Application Support", "Nelvi")
		case "linux":
			if os.Geteuid() == 0 {
				explicit = "/srv/nelvi"
			} else if os.Getenv("XDG_DATA_HOME") != "" {
				explicit = filepath.Join(os.Getenv("XDG_DATA_HOME"), "nelvi")
			} else {
				explicit = filepath.Join(home, ".local", "share", "nelvi")
			}
		default:
			return "", fmt.Errorf("unsupported host OS")
		}
	}
	if !filepath.IsAbs(explicit) {
		return "", fmt.Errorf("NELVI_HOME must be absolute")
	}
	p := filepath.Clean(explicit)
	if err := NoSymlinkPath(p); err != nil {
		return "", err
	}
	return p, nil
}
func NoSymlinkPath(p string) error {
	p, err := filepath.Abs(p)
	if err != nil {
		return err
	}
	parts := strings.Split(filepath.Clean(p), string(filepath.Separator))
	cur := string(filepath.Separator)
	for _, part := range parts {
		if part == "" {
			continue
		}
		cur = filepath.Join(cur, part)
		st, err := os.Lstat(cur)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink in host path rejected: %s", cur)
		}
		if !st.IsDir() {
			return fmt.Errorf("non-directory in host path: %s", cur)
		}
	}
	return nil
}
func SafeFile(path string) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("unsafe file type: %s", path)
	}
	if st.Size() > 2<<20 {
		return nil, fmt.Errorf("metadata file too large")
	}
	return os.ReadFile(path)
}
