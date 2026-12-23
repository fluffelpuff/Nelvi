package sandbox

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// backingDevice resolves the mount partition through sysfs; no guessed or
// hard-coded disk. Unsupported virtual/stacked backing remains blocked pending
// platform validation. The caller must still check actual io.stat accounting.
func backingDevice(mount string) (string, error) {
	raw, err := exec.Command("findmnt", "-rn", "-o", "MAJ:MIN", "-T", mount).Output()
	if err != nil {
		return "", err
	}
	return resolveDevice(strings.TrimSpace(string(raw)), "/sys/dev/block")
}
func resolveDevice(id, sys string) (string, error) {
	if !deviceID.MatchString(id) {
		return "", errors.New("P3_INVALID_MOUNT_DEVICE")
	}
	p, err := filepath.EvalSymlinks(filepath.Join(sys, id))
	if err != nil {
		return "", err
	}
	identity, err := os.ReadFile(filepath.Join(p, "dev"))
	if err != nil || strings.TrimSpace(string(identity)) != id {
		return "", errors.New("P3_DEVICE_IDENTITY")
	}
	if _, err = os.Stat(filepath.Join(p, "partition")); err == nil {
		parent, err := os.ReadFile(filepath.Join(filepath.Dir(p), "dev"))
		if err != nil {
			return "", err
		}
		id = strings.TrimSpace(string(parent))
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if !deviceID.MatchString(id) {
		return "", errors.New("P3_INVALID_BACKING_DEVICE")
	}
	p, err = filepath.EvalSymlinks(filepath.Join(sys, id))
	if err != nil {
		return "", err
	}
	identity, err = os.ReadFile(filepath.Join(p, "dev"))
	if err != nil || strings.TrimSpace(string(identity)) != id {
		return "", errors.New("P3_BACKING_IDENTITY")
	}
	if _, err = os.Stat(filepath.Join(p, "partition")); !os.IsNotExist(err) {
		return "", errors.New("P3_BACKING_IS_PARTITION_OR_UNKNOWN")
	}
	// Do not guess which underlying device a stacked disk will account to.
	slaves, err := os.ReadDir(filepath.Join(p, "slaves"))
	if err != nil || len(slaves) != 0 {
		return "", errors.New("P3_UNSUPPORTED_STACKED_DEVICE")
	}
	return id, nil
}

func privateDir(p string) error {
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil || resolved != p {
		return errors.New("P3_UNSAFE_DIRECTORY")
	}
	st, err := os.Lstat(p)
	if err != nil {
		return err
	}
	s, ok := st.Sys().(*syscall.Stat_t)
	if !st.IsDir() || !ok || s.Uid != 0 || st.Mode().Perm()&0022 != 0 {
		return errors.New("P3_UNSAFE_DIRECTORY_OWNER")
	}
	return nil
}

// prepareOverlay is intentionally internal. Only the trusted session manager
// holding the allocation, verified revision and durable intent may call it.
// Errors retain the new session directory for scoped lifecycle cleanup.
func prepareOverlay(r Request, ownBundle func(string) error) (string, error) {
	if ownBundle == nil {
		return "", errors.New("P5_SESSION_INTENT_REQUIRED")
	}
	if err := r.validate(); err != nil {
		return "", err
	}
	if err := exec.Command("mountpoint", "-q", managedRoot).Run(); err != nil {
		return "", errors.New("P3_MANAGED_VOLUME_NOT_MOUNTED")
	}
	base := filepath.Join(managedRoot, "apps", r.App, "revisions", r.Revision, "rootfs")
	sessions := filepath.Join(managedRoot, "sessions")
	for _, p := range []string{managedRoot, base, sessions} {
		if err := privateDir(p); err != nil {
			return "", err
		}
	}
	device, err := backingDevice(sessions)
	if err != nil {
		return "", err
	}
	b, err := config(r, device)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(sessions, r.Session)
	if err = os.Mkdir(dir, 0700); err != nil {
		return "", err
	}
	if err = ownBundle(dir); err != nil {
		return "", err
	}
	for _, n := range []string{"upper", "work", "rootfs"} {
		if n == "upper" {
			err = createDirectOverlayUpper(filepath.Join(dir, n))
		} else {
			err = os.Mkdir(filepath.Join(dir, n), 0700)
		}
		if err != nil {
			return "", err
		}
	}
	if r.Graphical {
		graphics := filepath.Join(dir, "graphics")
		if err = os.Mkdir(graphics, 0700); err != nil {
			return "", err
		}
		uid := int(r.Mapping.Base + 65532)
		if err = os.Chown(graphics, uid, uid); err != nil {
			return "", err
		}
		if err = syncAPKDir(dir); err != nil {
			return "", err
		}
	}
	f, err := os.OpenFile(filepath.Join(dir, "config.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	_, err = f.Write(b)
	closeErr := f.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	opts := fmt.Sprintf("lowerdir=%s,upperdir=%s,workdir=%s", base, filepath.Join(dir, "upper"), filepath.Join(dir, "work"))
	if err = syscall.Mount("overlay", filepath.Join(dir, "rootfs"), "overlay", syscall.MS_NODEV|syscall.MS_NOSUID, opts); err != nil {
		return "", fmt.Errorf("P3_OVERLAY_MOUNT: %w", err)
	}
	if err = verifyDirectRootTraversal(filepath.Join(dir, "rootfs")); err != nil {
		return "", err
	}
	// APK roots need not contain the kernel mount points. Supply only the
	// fixed guest destinations, after mounting the private writable overlay
	// and before any untrusted process can run. Never edit the published lower.
	if err = prepareDirectGuestRootTargets(filepath.Join(dir, "rootfs")); err != nil {
		return "", err
	}
	if err = prepareNativeAppIdentity(filepath.Join(dir, "rootfs"), nativeAppHome(r)); err != nil {
		return "", fmt.Errorf("NATIVE_APP_IDENTITY: %w", err)
	}
	// Reuse the existing Firefox compatibility policy for both graphics paths.
	// This writes only the per-session overlay, never the persistent profile.
	if r.Graphical && len(r.Args) > 0 && r.Args[0] == "/usr/bin/firefox" {
		if err = prepareFirefoxWindow(filepath.Join(dir, "rootfs"), r.GraphicsProtocol == "nelvi-ngs-v1"); err != nil {
			return "", fmt.Errorf("NATIVE_FIREFOX_WINDOW: %w", err)
		}
	}
	return dir, nil
}

// A manager-owned merged root must be traversable by the disjoint mapped
// identity without granting write permissions to it. This is not a change to
// the enclosing private bundle, the immutable lower or the profile.
func verifyDirectRootTraversal(root string) error {
	if err := privateDir(root); err != nil {
		return err
	}
	st, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if st.Mode().Perm()&0001 == 0 {
		return errors.New("NATIVE_DIRECT_ROOT_NOT_TRAVERSABLE")
	}
	return nil
}

func createDirectOverlayUpper(path string) error {
	if err := os.Mkdir(path, 0700); err != nil {
		return err
	}
	// The system entrypoint deliberately sets umask 077. An explicit chmod
	// is necessary, otherwise even Mkdir(0755) leaves the upper root 0700.
	// The enclosing session bundle stays manager-owned and mode 0700.
	return os.Chmod(path, 0755)
}
