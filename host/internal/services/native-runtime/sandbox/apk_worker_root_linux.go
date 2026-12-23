package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Diagnostic evidence for the actual immutable root and prepared stage at
// create time. Restrict collection to the known OCI paths and mount records;
// never collect contents of inputs or unrelated mounts. Security checks are
// independent of this diagnostic snapshot.
func apkWorkerFilesystemEvidence(p apkInstallPreparation, w apkWorkspace, bundle string) string {
	paths := []string{"/", apkWorkerRoot, managedRoot, p.directory, filepath.Join(p.directory, "input"), filepath.Join(p.directory, "input", "keys"), w.target, filepath.Join(w.target, "etc", "apk", "keys"), bundle}
	var out strings.Builder
	if w.loop != nil {
		fmt.Fprintf(&out, "workspace=owned-ext4-image loop_minor=%d hard_bytes=%d hard_inodes=%d\n", w.loop.Minor, w.budget.Bytes, w.budget.Inodes)
	} else {
		fmt.Fprintf(&out, "workspace=tmpfs hard_bytes=%d hard_inodes=%d\n", w.budget.Bytes, w.budget.Inodes)
	}
	selected := make(map[string]bool, len(paths))
	for _, path := range paths {
		selected[path] = true
		st, e := os.Lstat(path)
		if e != nil {
			fmt.Fprintf(&out, "stat %s unavailable\n", path)
			continue
		}
		s, ok := st.Sys().(*syscall.Stat_t)
		if !ok {
			fmt.Fprintf(&out, "stat %s unavailable\n", path)
			continue
		}
		fmt.Fprintf(&out, "stat %s mode=%#o uid=%d gid=%d dev=%d ino=%d\n", path, s.Mode, s.Uid, s.Gid, s.Dev, s.Ino)
	}
	raw, e := os.ReadFile("/proc/self/mountinfo")
	if e != nil {
		out.WriteString("mountinfo unavailable\n")
		return out.String()
	}
	for _, line := range strings.Split(string(raw), "\n") {
		left, right, ok := strings.Cut(line, " - ")
		f, fs := strings.Fields(left), strings.Fields(right)
		if !ok || len(f) < 6 || len(fs) < 1 || !selected[f[4]] {
			continue
		}
		fmt.Fprintf(&out, "mount id=%s parent=%s device=%s target=%s options=%s propagation=%s fs=%s\n", f[0], f[1], f[2], f[4], f[5], strings.Join(f[6:], ","), fs[0])
	}
	return out.String()
}

// Unlike a Native Guest's writable session overlay, the fixed worker image is
// deliberately immutable. All writable APK state lives in its verified stage.
// Prove that the root is release-owned, covered by one private readonly mount,
// and contains the existing OCI mount destinations before invoking the direct worker.
func checkAPKWorkerRootMount(raw, root string) error {
	covering := ""
	options := ""
	var optional []string
	count := 0
	for _, line := range strings.Split(raw, "\n") {
		left, _, ok := strings.Cut(line, " - ")
		f := strings.Fields(left)
		if !ok || len(f) < 6 {
			continue
		}
		p := f[4]
		if strings.HasPrefix(p, root+"/") {
			return errors.New("P4_WORKER_DIAG_ROOTFS")
		}
		if p != root && p != "/" && !strings.HasPrefix(root, p+"/") {
			continue
		}
		if len(p) < len(covering) {
			continue
		}
		if p == covering {
			count++
			continue
		}
		covering, options, optional, count = p, f[5], f[6:], 1
	}
	if covering != "/" || count != 1 || !strings.Contains(","+options+",", ",ro,") {
		return errors.New("P4_WORKER_DIAG_ROOTFS")
	}
	for _, field := range optional {
		if strings.HasPrefix(field, "shared:") || strings.HasPrefix(field, "master:") || strings.HasPrefix(field, "propagate_from:") {
			return errors.New("P4_WORKER_DIAG_ROOTFS")
		}
	}
	return nil
}
func verifyAPKWorkerRoot() error {
	raw, e := os.ReadFile("/proc/self/mountinfo")
	if e != nil {
		return e
	}
	if e = checkAPKWorkerRootMount(string(raw), apkWorkerRoot); e != nil {
		return e
	}
	for _, name := range []string{".", "dev", "proc", "tmp", "install", "install/input", "install/rootfs"} {
		if e = privateDir(filepath.Join(apkWorkerRoot, name)); e != nil {
			// Alpine /tmp is intentionally sticky/writable; the worker gets a private
			// tmpfs over it. Verify identity rather than requiring nonwritable mode.
			if name == "tmp" {
				p := filepath.Join(apkWorkerRoot, name)
				st, err := os.Lstat(p)
				resolved, re := filepath.EvalSymlinks(p)
				if err == nil && re == nil && st.IsDir() && resolved == p && st.Mode()&os.ModeSticky != 0 {
					if s, ok := st.Sys().(*syscall.Stat_t); ok && s.Uid == 0 && s.Gid == 0 {
						continue
					}
				}
			}
			return errors.New("P4_WORKER_DIAG_ROOTFS")
		}
	}
	return nil
}
