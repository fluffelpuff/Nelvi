package sandbox

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// Fixed release-owned fixture: distinguish every check without exporting raw
// guest output. Explicit status values survive the supervisor's wait report.
const directProbeScript = `
test "$(/bin/busybox id -u)" = 65532 || exit 41
test "$(/bin/busybox id -g)" = 65532 || exit 42
test -d /proc/self/fd || exit 43
test ! -e /run/nelvi-native-control || exit 44
test ! -e /run/nelvi-native-gateway || exit 45
test ! -e /var/run/docker.sock || exit 46
test ! -e /sys/fs/cgroup || exit 47
test -d /sys && test -z "$(/bin/busybox ls -A /sys)" || exit 55
/bin/busybox awk '$5=="/sys" { n++; if ($6 ~ /(^|,)ro(,|$)/ && $6 ~ /(^|,)nosuid(,|$)/ && $6 ~ /(^|,)nodev(,|$)/ && $6 ~ /(^|,)noexec(,|$)/) { for(i=7;i<=NF;i++) if($i=="-" && $(i+1)=="tmpfs") ok++ } } END { exit !(n==1 && ok==1) }' /proc/self/mountinfo || exit 56
test ! -e /proc/self/fd/9 || exit 48
test -c /dev/null || exit 49
printf probe >/tmp/nelvi-direct-marker || exit 50
test "$(/bin/busybox cat /tmp/nelvi-direct-marker)" = probe || exit 51
test ! -e /dev/loop-control && test ! -e /dev/loop0 || exit 52
if /bin/busybox mknod /tmp/nelvi-loop-probe b 7 0 2>/dev/null; then exit 53; fi
if /bin/busybox mknod /tmp/nelvi-loop-control-probe c 10 237 2>/dev/null; then exit 54; fi
`

func directProbeExitCode(st syscall.WaitStatus, reportErr error) string {
	if reportErr != nil {
		return "NATIVE_DIRECT_PROBE_STATUS_UNVERIFIED"
	}
	if st.Signaled() {
		return fmt.Sprintf("NATIVE_DIRECT_PROBE_SIGNAL_%d", st.Signal())
	}
	if !st.Exited() || st.ExitStatus() == 0 {
		return "NATIVE_DIRECT_PROBE_STATUS_UNVERIFIED"
	}
	switch st.ExitStatus() {
	case 41:
		return "NATIVE_DIRECT_PROBE_UID"
	case 42:
		return "NATIVE_DIRECT_PROBE_GID"
	case 43:
		return "NATIVE_DIRECT_PROBE_PROC_FD"
	case 44:
		return "NATIVE_DIRECT_PROBE_CONTROL_VISIBLE"
	case 45:
		return "NATIVE_DIRECT_PROBE_GATEWAY_VISIBLE"
	case 46:
		return "NATIVE_DIRECT_PROBE_DOCKER_SOCKET_VISIBLE"
	case 47:
		return "NATIVE_DIRECT_PROBE_CGROUP_VISIBLE"
	case 48:
		return "NATIVE_DIRECT_PROBE_BOOTSTRAP_FD_VISIBLE"
	case 49:
		return "NATIVE_DIRECT_PROBE_DEV_NULL"
	case 50:
		return "NATIVE_DIRECT_PROBE_TMP_WRITE"
	case 51:
		return "NATIVE_DIRECT_PROBE_TMP_READ"
	case 52:
		return "NATIVE_DIRECT_PROBE_LOOP_VISIBLE"
	case 53, 54:
		return "NATIVE_DIRECT_PROBE_LOOP_DEVICE_ALLOWED"
	case 55, 56:
		return "NATIVE_DIRECT_PROBE_SYS_MASK_UNVERIFIED"
	default:
		return fmt.Sprintf("NATIVE_DIRECT_PROBE_EXIT_%d", st.ExitStatus())
	}
}

// ProbeDirectGuest exercises the direct construction primitive inside the
// exact managed Native Runtime container policy, on a fresh disposable
// volume only. It never publishes an app or starts a real user session.
// This is not permission to activate the unfinished execution engine.
func (m *Manager) ProbeDirectGuest(ctx context.Context) (result error) {
	if m == nil || m.lifecycle == nil || os.Getpid() != 1 {
		return errors.New("NATIVE_DIRECT_PROBE_MANAGER_REQUIRED")
	}
	for _, path := range []string{"/run/nelvi-native-control", "/run/nelvi-native-gateway"} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			return errors.New("NATIVE_DIRECT_PROBE_CONTROL_FORBIDDEN")
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, name := range []string{"apps", "profiles", "cache", "sessions"} {
		entries, err := os.ReadDir(filepath.Join(managedRoot, name))
		if err != nil {
			return errors.New("NATIVE_DIRECT_PROBE_NONEMPTY_VOLUME")
		}
		// BootstrapManager creates the canonical empty lifecycle directory.
		if name == "sessions" && len(entries) == 1 && entries[0].Name() == ".lifecycle" && entries[0].IsDir() {
			entries, err = os.ReadDir(filepath.Join(managedRoot, "sessions", ".lifecycle"))
		}
		if err != nil || len(entries) != 0 {
			return errors.New("NATIVE_DIRECT_PROBE_NONEMPTY_VOLUME")
		}
	}
	if err := verifyAPKWorkerRoot(); err != nil {
		return err
	}
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	r := Request{
		Session: fmt.Sprintf("session-%x", nonce), App: "nelvi.direct-probe", Revision: strings.Repeat("0", 64),
		Limits:  Limits{},
		Args:    []string{"/bin/busybox", "sh", "-ec", directProbeScript},
		Seccomp: sessionSeccomp(false),
	}
	reserved, err := m.sessionReservations(r.Session, nil)
	if err != nil {
		return err
	}
	r.Mapping, err = allocateProviderMapping(reserved)
	if err != nil {
		return err
	}
	app := filepath.Join(managedRoot, "apps", r.App)
	if err = os.Mkdir(app, 0700); err != nil {
		return err
	}
	appIdentity, err := ownedDirectory(app)
	if err != nil {
		return err
	}
	defer func() {
		id, err := ownedDirectory(app)
		if err != nil || id != appIdentity || workerResourcesAbsent(r) != nil || noAPKRevisionMounts(managedRoot, app) != nil {
			result = errors.Join(result, errors.New("NATIVE_DIRECT_PROBE_RECOVERY_REQUIRED"))
			return
		}
		// The exact owned probe bundle must already be absent before its lower
		// layer can be removed, even after an unsuccessful guest launch.
		if _, err = os.Lstat(m.lifecycle.bundle(r.Session)); !os.IsNotExist(err) {
			result = errors.Join(result, errors.New("NATIVE_DIRECT_PROBE_BUNDLE_REMAINS"))
			return
		}
		result = errors.Join(result, os.RemoveAll(app))
	}()
	base := filepath.Join(app, "revisions", r.Revision, "rootfs")
	if err = os.MkdirAll(base, 0700); err != nil {
		return err
	}
	// Copy only the release-owned, read-only Alpine fixture into the probe
	// volume, so the existing overlay construction uses its normal storage.
	if err = exec.CommandContext(ctx, "cp", "-a", apkWorkerRoot+"/.", base).Run(); err != nil {
		return fmt.Errorf("NATIVE_DIRECT_PROBE_ROOT_COPY: %w", err)
	}
	// Reproduce a minimal APK-published root that has no /sys. Remove only
	// the empty fixed directory from this disposable release-owned fixture.
	if err = os.Remove(filepath.Join(base, "sys")); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("NATIVE_DIRECT_PROBE_SYS_FIXTURE: %w", err)
	}
	rec := sessionRecord{Status: SessionStatus{Binding: bindingFor(r)}}
	defer func() {
		if !rec.Bundle.present() {
			return
		}
		if workerResourcesAbsent(r) != nil {
			result = errors.Join(result, errors.New("NATIVE_DIRECT_PROBE_RESOURCE_REMAINS"))
			return
		}
		result = errors.Join(result, m.lifecycle.removeBundle(rec, true))
	}()
	bundle, err := prepareOverlay(r, func(dir string) error {
		if dir != m.lifecycle.bundle(r.Session) {
			return errors.New("NATIVE_DIRECT_PROBE_BUNDLE_BINDING")
		}
		var err error
		rec.Bundle, err = ownedDirectory(dir)
		return err
	})
	if err != nil {
		return err
	}
	rec.MountID, err = m.lifecycle.mount(rec)
	if err != nil || rec.MountID == "" {
		return errors.New("NATIVE_DIRECT_PROBE_MOUNT_UNVERIFIED")
	}
	device, err := backingDevice(bundle)
	if err != nil {
		return err
	}
	output, err := rawDiagnosticPipe(managedRoot, r.Session)
	if err != nil {
		return err
	}
	defer output.Close()
	root := filepath.Join(bundle, "rootfs")
	p, err := prepareDirectProcess(ctx, r, device, root, []string{"PATH=/bin:/usr/bin", "HOME=/tmp", "LC_ALL=C"}, output)
	if err != nil {
		return err
	}
	defer func() {
		clean, cancel := context.WithTimeout(context.Background(), sessionCleanupBudget)
		defer cancel()
		result = errors.Join(result, p.stop(clean))
	}()
	if err = p.start(ctx); err != nil {
		return err
	}
	if err = p.wait(ctx); err != nil {
		// Only read the wait report after its publication by the waiter.
		select {
		case <-p.done:
			return fmt.Errorf("%s: %w", directProbeExitCode(p.exit, p.exitErr), err)
		default:
			return fmt.Errorf("NATIVE_DIRECT_PROBE_WAIT_INCOMPLETE: %w", err)
		}
	}
	if err = verifyLimits(cgroupRoot, r, device); err != nil {
		return err
	}
	if err = emptyAPKWorkerCgroup(sessionCgroup(r.Session)); err != nil {
		return err
	}
	if _, err = os.Lstat(filepath.Join(root, "tmp", "nelvi-direct-marker")); !os.IsNotExist(err) {
		return errors.New("NATIVE_DIRECT_PROBE_TMP_ESCAPE")
	}
	if _, err = os.Lstat(filepath.Join(base, "sys")); !os.IsNotExist(err) {
		return errors.New("NATIVE_DIRECT_PROBE_LOWER_MUTATED")
	}
	return nil
}
