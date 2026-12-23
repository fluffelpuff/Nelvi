package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Resolve paths with guest (not manager) absolute-symlink semantics. Published
// files are manager-owned outside the mapped guest's identity; only the other
// permission class is authoritative for UID/GID 65532 with no capabilities.
// Only immutable roots, or the private not-yet-started guest, may be checked.
func guestAccessPath(root, name string, perm os.FileMode) (string, error) {
	if !strings.HasPrefix(name, "/") || len(name) > 4096 || strings.ContainsRune(name, 0) {
		return "", errors.New("invalid guest path")
	}
	pending := strings.Split(name, "/")
	resolved := []string{}
	links := 0
	for steps := 0; len(pending) > 0; steps++ {
		if steps >= 4096 {
			return "", errors.New("guest path bound")
		}
		part := pending[0]
		pending = pending[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			if len(resolved) > 0 {
				resolved = resolved[:len(resolved)-1]
			}
			continue
		}
		path := filepath.Join(root, filepath.Join(append(append([]string(nil), resolved...), part)...))
		st, err := os.Lstat(path)
		if err != nil {
			return "", err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			links++
			if links > 40 {
				return "", errors.New("guest symlink bound")
			}
			target, err := os.Readlink(path)
			if err != nil || len(target) > 4096 {
				return "", errors.New("guest symlink invalid")
			}
			if strings.HasPrefix(target, "/") {
				resolved = nil
			}
			pending = append(strings.Split(target, "/"), pending...)
			continue
		}
		if len(pending) > 0 {
			if !st.IsDir() {
				return "", errors.New("guest directory invalid")
			}
			if st.Mode().Perm()&0001 == 0 {
				return "", fmt.Errorf("directory %q: %w", "/"+filepath.Join(append(resolved, part)...), syscall.EACCES)
			}
		} else {
			if !st.Mode().IsRegular() || st.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 {
				return "", errors.New("guest file invalid")
			}
			if st.Mode().Perm()&perm != perm {
				return "", fmt.Errorf("file %q mode=%04o: %w", "/"+filepath.Join(append(resolved, part)...), st.Mode().Perm(), syscall.EACCES)
			}
		}
		resolved = append(resolved, part)
	}
	if len(resolved) == 0 {
		return "", errors.New("guest file missing")
	}
	path := filepath.Join(root, filepath.Join(resolved...))
	st, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() || st.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 || st.Mode().Perm()&perm != perm {
		return "", errors.New("guest file inaccessible")
	}
	return path, nil
}

func guestExecutablePath(root, name string) (string, error) { return guestAccessPath(root, name, 0005) }

// Package signatures, the installed inventory and the immutable tree are
// verified separately. Check the actual launch paths here; Linux and musl
// resolve executable formats, interpreters and libraries inside the guest.
// Never run a guest executable in the manager to diagnose dependencies.
func validateAPKLaunchRoot(root string, plan APKRevisionPlan) error {
	if len(plan.Launcher) == 0 {
		return errors.New("P4_RUNTIME_EXEC_LAUNCHER")
	}
	for _, entry := range []struct{ path, code string }{
		{"/bin/bash", "P4_RUNTIME_EXEC_BASH"},
		{"/bin/sh", "P4_RUNTIME_EXEC_SHELL"},
		{"/bin/busybox", "P4_RUNTIME_EXEC_BUSYBOX"},
		{"/usr/bin/sway", "P4_RUNTIME_EXEC_SWAY"},
		{"/usr/bin/swaymsg", "P4_RUNTIME_EXEC_SWAY"},
		{"/usr/bin/wayvnc", "P4_RUNTIME_EXEC_WAYVNC"},
		{"/usr/bin/dbus-run-session", "P4_RUNTIME_EXEC_DBUS"},
		{"/usr/bin/dbus-daemon", "P4_RUNTIME_EXEC_DBUS"},
		{"/usr/bin/pulseaudio", "P4_RUNTIME_EXEC_PULSE"},
		{"/usr/bin/parec", "P4_RUNTIME_EXEC_PAREC"},
		{plan.Launcher[0], "P4_RUNTIME_EXEC_LAUNCHER"},
	} {
		if _, err := guestExecutablePath(root, entry.path); err != nil {
			return fmt.Errorf("%s: %w", entry.code, err)
		}
	}
	return nil
}
