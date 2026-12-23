package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// The explicitly provisioned service is host-wide. Never elevate or invoke
// interactive sudo/polkit. A managed operation uses the same canonical updater
// with an already authorized outer Linux administrator and the same registry.
func nativeEgressHostScript(root, release string) (string, error) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return "", errors.New("NATIVE_EGRESS_OUTER_ROOT_AUTHORITY_REQUIRED")
	}
	if !filepath.IsAbs(root) || hostpath.NoSymlinkPath(root) != nil || hostpath.NoSymlinkPath(filepath.Join(root, "host", "tools")) != nil {
		return "", errors.New("NATIVE_EGRESS_RELEASE_PATH_INVALID")
	}
	version, err := hostpath.SafeFile(filepath.Join(root, "VERSION"))
	if err != nil || strings.TrimSpace(string(version)) != hostpath.ProductVersion(release) {
		return "", errors.New("NATIVE_EGRESS_RELEASE_CHANGED")
	}
	script := filepath.Join(root, "host", "tools", "native-host-egress-install.sh")
	if _, err = hostpath.SafeFile(script); err != nil {
		return "", err
	}
	return script, nil
}

func managedHostCommand(ctx context.Context, root, release, action string) error {
	switch action {
	case "--check-managed", "--verify-managed", "--reconcile":
	default:
		return errors.New("INVALID_NATIVE_EGRESS_HOST_ACTION")
	}
	script, err := nativeEgressHostScript(root, release)
	if err != nil {
		return err
	}
	return runNativeEgressHostScript(ctx, script, action)
}

func runNativeEgressHostScript(ctx context.Context, script, action string, args ...string) error {
	bounded, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(bounded, "/bin/bash", append([]string{script, action}, args...)...)
	cmd.Dir = filepath.Dir(script)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("NATIVE_EGRESS_HOST_%s_FAILED: %w", strings.ToUpper(strings.TrimPrefix(action, "--")), err)
	}
	return nil
}

// Hold the host-wide lock for the entire actual cutover, not just systemctl.
// This also serializes managed first installs with recovery/update execution.
func LockNativeEgressHost() (func(), error) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return nil, errors.New("NATIVE_EGRESS_OUTER_ROOT_AUTHORITY_REQUIRED")
	}
	fd, err := syscall.Open("/run/nelvi-native-egress-update.lock", syscall.O_CREAT|syscall.O_RDWR|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "nelvi-native-egress-update.lock")
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
		f.Close()
		return nil, errors.New("NATIVE_EGRESS_HOST_LOCK_INVALID")
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid != 0 {
		f.Close()
		return nil, errors.New("NATIVE_EGRESS_HOST_LOCK_OWNER_INVALID")
	}
	if err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("NATIVE_EGRESS_HOST_UPDATE_BUSY")
	}
	// Serialize managed installation/cutover with controller image collection
	// on the already shared stable host directory. The first provisioning may
	// not have created it yet; then there cannot be a mounted managed peer.
	dir, err := os.Open(nativeEgressDir)
	if err != nil && !os.IsNotExist(err) {
		f.Close()
		return nil, err
	}
	if dir != nil {
		info, e := dir.Stat()
		if e != nil || !info.IsDir() || info.Mode().Perm() != 0750 {
			dir.Close()
			f.Close()
			return nil, errors.New("NATIVE_EGRESS_IMAGE_COORDINATION_DIRECTORY_INVALID")
		}
		owner, ok := info.Sys().(*syscall.Stat_t)
		current, statErr := os.Lstat(nativeEgressDir)
		if !ok || owner.Uid != 0 || statErr != nil || !os.SameFile(info, current) || syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
			dir.Close()
			f.Close()
			return nil, errors.New("NATIVE_EGRESS_IMAGE_COORDINATION_BUSY")
		}
	}
	return func() {
		if dir != nil {
			_ = dir.Close()
		}
		_ = syscall.Flock(fd, syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// A shared guard re-generation revokes existing leases. Only the exact
// explicitly verified cohort may share the maintenance operation.
func allowedNativeEgressConsumer(c engine.Container, allowed []string) bool {
	for _, id := range allowed {
		if id != "" && (c.ID == id || c.Name == "/"+id) {
			return true
		}
	}
	return false
}

func checkNativeEgressConsumers(ctx context.Context, cli engine.Client, allowed ...string) error {
	outer := cli
	outer.InnerContainer = ""
	ids, err := outer.RunHost(ctx, "ps", "-q", "--no-trunc")
	if err != nil {
		return err
	}
	for _, id := range strings.Fields(ids) {
		c, e := outer.InspectHost(ctx, id)
		if e != nil {
			return e
		}
		for _, m := range c.Mounts {
			if m.Type == "bind" && m.Source == nativeEgressDir && !allowedNativeEgressConsumer(c, allowed) {
				return errors.New("NATIVE_EGRESS_SHARED_HOST_MAINTENANCE_REQUIRED")
			}
		}
	}
	return nil
}

// Verify the owned DinD, never the physical host. A pre-existing physical-host
// bind is rejected rather than adopted as proof of the new boundary.
func CheckNativeEgressHost(ctx context.Context, cli engine.Client, root, release string, gid uint32, allowed ...string) error {
	if gid != dinDEgressGID || !strings.HasPrefix(cli.InnerContainer, "nelvi-dind-") {
		return errors.New("NATIVE_EGRESS_DIND_REQUIRED")
	}
	outer, err := getDinDOuter(ctx, cli, cli.InnerContainer)
	if err != nil {
		return err
	}
	if err = verifyDinDOuterIdentity(outer, strings.TrimPrefix(cli.InnerContainer, "nelvi-dind-")); err != nil {
		return err
	}
	if hasOuterEgressMount(outer) {
		return errors.New("NATIVE_EGRESS_EXTERNAL_BIND_UNSUPPORTED")
	}
	if !outer.State.Running {
		return errors.New("NATIVE_EGRESS_DIND_STOPPED")
	}
	return nil
}

// Mount identity is a deployment prerequisite, not internet readiness. The
// controller separately verifies each live guard generation and socket.
func VerifyDinDEgressMount(ctx context.Context, cli engine.Client, controller string) error {
	return verifyDinDEgressMountAt(ctx, cli, controller, nativeEgressDir)
}
func verifyDinDEgressMountAt(ctx context.Context, cli engine.Client, controller, guardSource string) error {
	if err := CheckNativeEgressHost(ctx, cli, "", "", dinDEgressGID); err != nil {
		return err
	}
	outer, err := getDinDOuter(ctx, cli, cli.InnerContainer)
	if err != nil || !dinDHasManagedGuard(outer) {
		return errors.New("NATIVE_EGRESS_DIND_IMAGE_INVALID")
	}
	const format = "%d:%i:%u:%g:%a"
	source, err := cli.RunHost(ctx, "exec", cli.InnerContainer, "stat", "-c", format, guardSource)
	if err != nil || !strings.HasSuffix(source, ":0:65532:750") {
		return errors.New("NATIVE_EGRESS_DIND_DIRECTORY_INVALID")
	}
	c, err := cli.Inspect(ctx, controller)
	if err != nil {
		return err
	}
	found := false
	for _, m := range c.Mounts {
		if m.Destination == nativeEgressDir {
			if !expectedEgressMountAt(m, guardSource) {
				return errors.New("NATIVE_EGRESS_CONTROLLER_MOUNT_CHANGED")
			}
			found = true
		}
	}
	if !found {
		return errors.New("NATIVE_EGRESS_CONTROLLER_MOUNT_MISSING")
	}
	observed, err := cli.Run(ctx, "exec", controller, "stat", "-c", format, nativeEgressDir)
	if err != nil || observed != source {
		return errors.New("NATIVE_EGRESS_CONTROLLER_MOUNT_IDENTITY_CHANGED")
	}
	return nil
}
func verifyNativeEgressController(ctx context.Context, cli engine.Client, controller string, gid uint32) error {
	if gid != dinDEgressGID {
		return errors.New("NATIVE_EGRESS_GROUP_CHANGED")
	}
	return VerifyDinDEgressMount(ctx, cli, controller)
}
func ReconcileNativeEgressHost(ctx context.Context, cli engine.Client, root, release string, gid uint32, controller string) error {
	return verifyNativeEgressController(ctx, cli, controller, gid)
}
func verifyNativeEgressHost(ctx context.Context, cli engine.Client, root, release string, gid uint32, controller string) error {
	return verifyNativeEgressController(ctx, cli, controller, gid)
}
func checkNativeEgressPlan(ctx context.Context, cli engine.Client, snap engine.Snapshot, root, release string, peers ...string) (bool, uint32, error) {
	_, mounts := containerIdentity(snap)
	planned, err := planNativeEgressMount(ctx, cli, mounts)
	if err != nil || !planned {
		return planned, 0, err
	}
	if err = CheckNativeEgressHost(ctx, cli, root, release, dinDEgressGID); err != nil {
		return false, 0, err
	}
	return true, dinDEgressGID, nil
}

// Fingerprint only the exact privileged release inputs and the already
// provisioned operator inventory. The journal stores a digest, never secrets.
func nativeEgressHostFingerprint(root, arguments, arch string) (string, error) {
	if arch != "amd64" && arch != "arm64" {
		return "", errors.New("NATIVE_EGRESS_HOST_ARCHITECTURE_UNSUPPORTED")
	}
	names := []string{"VERSION", "host/tools/native-host-egress-install.sh", "host/tools/native-host-egress-dev.sh", "host/tools/native-host-egress.service", "bin/nelvi-native-egress.sha256", "bin/nelvi-native-egress-linux-" + arch}
	paths := make([]string, 0, len(names)+1)
	for _, name := range names {
		paths = append(paths, filepath.Join(root, name))
	}
	names = append(names, "operator-arguments")
	paths = append(paths, arguments)
	marker := filepath.Join(filepath.Dir(arguments), "authority-daemon")
	if _, err := os.Lstat(marker); err == nil {
		names = append(names, "authority-daemon", "authority-key", "authority-inventory", "authority-signature")
		paths = append(paths, marker, filepath.Join(nativeEgressAuthorityDirectory, "public-key"), filepath.Join(nativeEgressAuthorityDirectory, "inventory.json"), filepath.Join(nativeEgressAuthorityDirectory, "inventory.sig"))
	} else if !os.IsNotExist(err) {
		return "", err
	}
	h := sha256.New()
	for i, path := range paths {
		if err := hostpath.NoSymlinkPath(filepath.Dir(path)); err != nil {
			return "", err
		}
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() || st.Size() > 16<<20 {
			return "", errors.New("NATIVE_EGRESS_HOST_INPUT_INVALID")
		}
		f, err := os.Open(path)
		if err != nil {
			return "", err
		}
		opened, err := f.Stat()
		if err != nil || !os.SameFile(st, opened) {
			f.Close()
			return "", errors.New("NATIVE_EGRESS_HOST_INPUT_CHANGED")
		}
		digest := sha256.New()
		n, err := io.Copy(digest, io.LimitReader(f, (16<<20)+1))
		f.Close()
		if err != nil || n != st.Size() {
			return "", errors.New("NATIVE_EGRESS_HOST_INPUT_CHANGED")
		}
		fmt.Fprintf(h, "%s\x00%s\n", names[i], hex.EncodeToString(digest.Sum(nil)))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func plannedNativeEgressHostDigest(root string, managed bool) (string, error) {
	if !managed {
		return "", nil
	}
	h := sha256.New()
	for _, name := range []string{"VERSION", "docker/dind/Dockerfile", "docker/dind/egress-entrypoint.sh", "host/tools/native-host-egress-dev.sh", "bin/nelvi-native-egress.sha256", "bin/nelvi-native-egress-linux-amd64", "bin/nelvi-native-egress-linux-arm64"} {
		path := filepath.Join(root, name)
		if err := hostpath.NoSymlinkPath(filepath.Dir(path)); err != nil {
			return "", err
		}
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() || st.Size() > 16<<20 {
			return "", errors.New("NATIVE_EGRESS_DIND_INPUT_INVALID")
		}
		f, err := os.Open(path)
		if err != nil {
			return "", err
		}
		opened, err := f.Stat()
		if err != nil || !os.SameFile(st, opened) {
			f.Close()
			return "", errors.New("NATIVE_EGRESS_DIND_INPUT_CHANGED")
		}
		sum := sha256.New()
		n, err := io.Copy(sum, io.LimitReader(f, (16<<20)+1))
		f.Close()
		if err != nil || n != st.Size() {
			return "", errors.New("NATIVE_EGRESS_DIND_INPUT_CHANGED")
		}
		fmt.Fprintf(h, "%s\x00%x\n", name, sum.Sum(nil))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func verifyNativeEgressHostDigest(j DurableJournal, home ...string) error {
	if !j.NativeEgressMount {
		return nil
	}
	root := j.ControllerSource
	if len(home) == 1 {
		root = j.deploymentRoot(home[0])
	} else if j.SourceManifestSHA256 != "" {
		return errors.New("PERMANENT_RELEASE_HOME_REQUIRED")
	}
	return verifyNativeEgressDigestAt(j, root)
}

func verifyNativeEgressDigestAt(j DurableJournal, root string) error {
	if !j.NativeEgressMount {
		return nil
	}
	digest, err := plannedNativeEgressHostDigest(root, true)
	if err != nil || j.NativeEgressHostDigest == "" || digest != j.NativeEgressHostDigest {
		return errors.New("NATIVE_EGRESS_HOST_RELEASE_OR_INVENTORY_CHANGED")
	}
	return nil
}
