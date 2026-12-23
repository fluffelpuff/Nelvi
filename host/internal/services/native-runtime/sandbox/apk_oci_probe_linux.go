package sandbox

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

// ProbeAPKWorker executes the production direct worker on disposable storage.
// It never admits a package, publishes an image, or exposes a control endpoint.
// Its entrypoint requires a new volume without coordination mounts.
func (m *Manager) ProbeAPKWorker(ctx context.Context) (result error) {
	if m == nil || m.lifecycle == nil || os.Getpid() != 1 {
		return errors.New("P4_APK_OCI_PROBE_MANAGER_REQUIRED")
	}
	for _, path := range []string{"/run/nelvi-native-control", "/run/nelvi-native-gateway"} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			return errors.New("P4_APK_OCI_PROBE_CONTROL_FORBIDDEN")
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	r := Request{Session: fmt.Sprintf("session-%x", nonce), App: "nelvi.oci-probe", Revision: strings.Repeat("0", 64), Limits: Limits{Memory: 1 << 30, CPUQuota: 50000, CPUPeriod: 100000, Tasks: 64, ReadBPS: 32 << 20, WriteBPS: 32 << 20}}
	reserved, err := m.sessionReservations(r.Session, nil)
	if err != nil {
		return err
	}
	r.Mapping, err = allocateProviderMapping(reserved)
	if err != nil {
		return err
	}
	stages := filepath.Join(managedRoot, "cache", "apk-staging")
	if err = os.Mkdir(stages, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	if err = privateDir(stages); err != nil {
		return err
	}
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	if arch == "" {
		return errors.New("P4_APK_OCI_PROBE_OUTPUT_INVALID")
	}
	p := apkInstallPreparation{directory: filepath.Join(stages, r.Session), revision: r.Revision, diskProbe: true, resolveArgs: []string{"--version"}, initArgs: append(apkOfflinePrefix(arch), "--initdb", "add"), solveArgs: append(append([]string{"--simulate"}, apkOfflinePrefix(arch)...), "add"), installArgs: append(apkOfflinePrefix(arch), "add")}
	if err = os.Mkdir(p.directory, 0700); err != nil {
		return err
	}
	defer func() {
		if workerResourcesAbsent(r) != nil || noAPKRevisionMounts(managedRoot, p.directory) != nil {
			result = errors.Join(result, errors.New("P4_APK_OCI_PROBE_RECOVERY_REQUIRED"))
			return
		}
		if !apkWorkspaceIntentsAbsent(p.directory) {
			result = errors.Join(result, errors.New("P4_WORKSPACE_RECOVERY_REQUIRED"))
			return
		}
		if e := os.RemoveAll(p.directory); e != nil {
			result = errors.Join(result, e)
			return
		}
		// Only the trusted probe emits this after worker/mount absence and
		// quota-intent absence are established. The host may delete the volume.
		fmt.Println("P4_APK_DISK_WORKSPACE_RELEASED")
	}()
	for _, name := range []string{"input", "input/keys", "rootfs"} {
		if err = os.Mkdir(filepath.Join(p.directory, name), 0700); err != nil {
			return err
		}
	}
	if err = os.WriteFile(filepath.Join(p.directory, "input", "repositories"), nil, 0600); err != nil {
		return err
	}
	w, err := mountAPKWorkspace(managedRoot, p, r.Mapping, apkWorkspaceBudget{Bytes: 16 << 20, Inodes: 128})
	if err != nil {
		return fmt.Errorf("P4_APK_PROBE_WORKSPACE: %w", err)
	}
	defer func() {
		if workerResourcesAbsent(r) != nil {
			result = errors.Join(result, errors.New("P4_APK_OCI_PROBE_WORKER_REMAINS"))
			return
		}
		result = errors.Join(result, releaseAPKWorkspace(w))
	}()
	if err = probeAPKLoopCapacity(w); err != nil {
		return fmt.Errorf("P4_APK_PROBE_CAPACITY: %w", err)
	}
	if err = exposeAPKInputs(filepath.Join(p.directory, "input")); err != nil {
		return err
	}
	for _, name := range []string{"etc", "etc/apk", "etc/apk/keys"} {
		dir := filepath.Join(w.target, name)
		if err = os.Mkdir(dir, 0700); err != nil {
			return err
		}
		// Public guest system directory; APK key directories remain private.
		if name == "etc" {
			if err = os.Chmod(dir, 0755); err != nil {
				return err
			}
		}
		if err = os.Chown(dir, int(r.Mapping.Base), int(r.Mapping.Base)); err != nil {
			return err
		}
	}
	device, err := backingDevice(p.directory)
	if err != nil {
		return err
	}
	if err = runAPKWorker(ctx, r, p, w, p.resolveArgs, device); err != nil {
		return err
	}
	if err = workerResourcesAbsent(r); err != nil {
		return err
	}
	selected := filepath.Join(w.target, "selected")
	st, err := os.Lstat(selected)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > 4096 {
		return errors.New("P4_APK_OCI_PROBE_OUTPUT_INVALID")
	}
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok || s.Uid != r.Mapping.Base || s.Gid != r.Mapping.Base || s.Nlink != 1 {
		return errors.New("P4_APK_OCI_PROBE_OUTPUT_OWNER")
	}
	raw, err := os.ReadFile(selected)
	if err != nil || !strings.Contains(string(raw), "apk-tools") {
		return errors.New("P4_APK_OCI_PROBE_OUTPUT_INVALID")
	}
	for _, args := range [][]string{p.initArgs, p.solveArgs, p.installArgs} {
		if err = runAPKWorker(ctx, r, p, w, args, device); err != nil {
			return err
		}
		if err = workerResourcesAbsent(r); err != nil {
			return err
		}
		if err = w.verify(); err != nil {
			return err
		}
		if err = validateAPKEmptyDatabase(w.target, r.Mapping); err != nil {
			return err
		}
	}
	// The disposable empty-world add retains the fixed probe file. The
	// manager must observe the scoped V3 attribute and prove the same
	// copy/readback path used for actual immutable revision publication.
	file := filepath.Join(w.target, apkFilecapProbeName)
	st, err = os.Lstat(file)
	if err != nil || !st.Mode().IsRegular() || st.Size() != 0 {
		return errors.New("P4_WORKER_DIAG_XATTR")
	}
	if err = noAPKXattrs(file); err == nil || err.Error() != "P4_ROOT_EXTENDED_METADATA" {
		return errors.New("P4_WORKER_DIAG_XATTR")
	}
	if err = apkStagingXattrs(file, st.Mode(), r.Mapping); err != nil {
		return fmt.Errorf("P4_WORKER_DIAG_XATTR: %w", err)
	}
	bits := filepath.Join(w.target, apkPrivilegeBitsProbeName)
	st, err = os.Lstat(bits)
	if err != nil || !st.Mode().IsRegular() || st.Size() != 0 || st.Mode() != (0600|os.ModeSetuid|os.ModeSetgid) {
		return errors.New("P4_ROOT_PRIVILEGE_BITS: probe source")
	}
	copyRoot := filepath.Join(p.directory, "probe-normalized")
	sum, err := apkRootTree(ctx, w.target, copyRoot, &r.Mapping, w.budget)
	if err != nil {
		return fmt.Errorf("P4_ROOT_COPY_MISMATCH: %w", err)
	}
	got, err := apkRootTree(ctx, copyRoot, "", nil, w.budget)
	if err != nil || got != sum {
		return errors.New("P4_ROOT_COPY_MISMATCH")
	}
	st, err = os.Lstat(filepath.Join(copyRoot, apkPrivilegeBitsProbeName))
	if err != nil || st.Mode() != 0400 || st.Size() != 0 {
		return errors.New("P4_ROOT_PRIVILEGE_BITS: probe destination")
	}
	st, err = os.Lstat(filepath.Join(copyRoot, apkReadableModeProbeName))
	if err != nil || st.Mode() != 0444 {
		return errors.New("P4_ROOT_COPY_MISMATCH: readable worker mode")
	}
	return w.verify()
}

// APKProbeFailureCodes uses the same fixed diagnostic allowlist as the
// production install transport. No raw execution output or internal path escapes.
func APKProbeFailureCodes(err error) string {
	return strings.Join(apkDiagnosticCodes(err), ",")
}
