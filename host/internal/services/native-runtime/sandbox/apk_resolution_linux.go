//go:build linux

package sandbox

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
)

// A resolution is not an executable revision. It binds the signed index
// snapshot and root set before the actual archive digests are known.
func (p APKRevisionPlan) snapshotID() (string, error) {
	c, err := p.canonicalInput(false)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(append([]byte("nelvi.native-runtime/v2:apk-snapshot\x00"), raw...))), nil
}

type apkSelectedPackage struct {
	Repository, Name, Version, Architecture, Checksum string
	Size                                              int64
}
type apkSelection struct {
	Snapshot string
	Packages []apkSelectedPackage
}

// Native APK chooses dependencies. Accept only exact local archive paths
// present in the independently verified signed snapshot; no stdout URL is
// ever used as network authority. No arbitrary path or extra root is trusted.
func parseAPKSelection(r io.Reader, plan APKRevisionPlan, indexes map[string]map[string]apkIndexEntry, maxBytes int64) (apkSelection, error) {
	var out apkSelection
	id, err := plan.snapshotID()
	if err != nil || maxBytes <= 0 || maxBytes > 1<<30 || r == nil {
		return out, errors.New("P4_INVALID_SELECTION_INPUT")
	}
	paths := map[string]apkSelectedPackage{}
	ambiguous := map[string]bool{}
	for _, repo := range plan.Repositories {
		entries, ok := indexes[repo.ID]
		if !ok {
			return out, errors.New("P4_SELECTION_INDEX_MISSING")
		}
		for _, e := range entries {
			if e.arch != plan.Architecture && e.arch != "noarch" {
				continue
			}
			if !apkName.MatchString(e.name) || !apkVersion.MatchString(e.version) {
				continue
			}
			path := "/install/input/repos/" + repo.ID + "/" + plan.Architecture + "/" + e.name + "-" + e.version + ".apk"
			if _, exists := paths[path]; exists {
				ambiguous[path] = true
			}
			paths[path] = apkSelectedPackage{repo.ID, e.name, e.version, e.arch, e.checksum, e.size}
		}
	}
	// Output is bounded independently of the compressed archive budget.
	const outputMax = 1 << 20
	limited := &io.LimitedReader{R: r, N: outputMax + 1}
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 4096), 4096)
	seen := map[string]bool{}
	for scanner.Scan() {
		line := strings.TrimPrefix(scanner.Text(), "file://")
		pkg, ok := paths[line]
		if !ok || ambiguous[line] || seen[pkg.Name] || pkg.Size <= 0 || pkg.Size > maxBytes || len(out.Packages) >= 4096 {
			return apkSelection{}, errors.New("P4_SELECTION_UNVERIFIED")
		}
		seen[pkg.Name] = true
		maxBytes -= pkg.Size
		out.Packages = append(out.Packages, pkg)
	}
	if scanner.Err() != nil || limited.N == 0 || len(out.Packages) == 0 {
		return apkSelection{}, errors.New("P4_SELECTION_OUTPUT_INVALID")
	}
	for _, name := range apkRuntimeRoots(plan.RequestedPackages) {
		if !seen[name] {
			return apkSelection{}, errors.New("P4_SELECTION_ROOT_MISSING")
		}
	}
	sort.Slice(out.Packages, func(i, j int) bool { return out.Packages[i].Name < out.Packages[j].Name })
	out.Snapshot = id
	return out, nil
}

func prepareAPKResolution(ctx context.Context, root, job string, plan APKRevisionPlan, trust apkTrust, maxBytes int64) (apkInstallPreparation, map[string]map[string]apkIndexEntry, error) {
	var out apkInstallPreparation
	c, err := plan.canonicalInput(false)
	if err != nil {
		return out, nil, err
	}
	if err = trust.check(c); err != nil || len(trust.keys) != len(c.Repositories) {
		return out, nil, errors.New("P4_RESOLUTION_AUTHORITY_MISMATCH")
	}
	id, err := c.snapshotID()
	if err != nil {
		return out, nil, err
	}
	cache, err := apkCacheDir(root)
	if err != nil {
		return out, nil, err
	}
	remaining := maxBytes
	indexes := make(map[string]map[string]apkIndexEntry, len(c.Repositories))
	for _, repo := range c.Repositories {
		_, entries, e := verifiedAPKRepository(ctx, cache, repo, &remaining)
		if e != nil {
			return out, nil, e
		}
		indexes[repo.ID] = entries
	}
	dir, err := stageAPKInputPlan(ctx, root, job, c, maxBytes, false)
	if err != nil {
		return out, nil, err
	}
	// --url only changes the output format; --simulate prevents archive writes
	// and reads while resolving the signed index-only snapshot.
	args := []string{"--root", "/install/rootfs", "--arch", c.Architecture, "--keys-dir", "/etc/apk/keys", "--repositories-file", "/install/input/repositories", "--no-network", "--no-cache", "fetch", "--recursive", "--url", "--simulate"}
	args = append(args, apkRuntimeRoots(c.RequestedPackages)...)
	return apkInstallPreparation{directory: dir, revision: id, resolveArgs: args}, indexes, nil
}

func readAPKSelection(ctx context.Context, w apkWorkspace, plan APKRevisionPlan, indexes map[string]map[string]apkIndexEntry, maxBytes int64) (apkSelection, error) {
	if err := w.verify(); err != nil {
		return apkSelection{}, err
	}
	fd, err := syscall.Open(filepath.Join(w.target, "selected"), syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return apkSelection{}, err
	}
	f := os.NewFile(uintptr(fd), "selected")
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return apkSelection{}, err
	}
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok || !st.Mode().IsRegular() || s.Nlink != 1 || s.Uid != w.mapping.Base || st.Size() <= 0 || st.Size() > 1<<20 {
		return apkSelection{}, errors.New("P4_SELECTION_FILE_UNSAFE")
	}
	return parseAPKSelection(apkContextReader{ctx, f}, plan, indexes, maxBytes)
}

// Caller holds the same manager lock and uses the same canonical allocation
// and worker lifecycle as installation. No package scripts are executed by
// fetch --url --simulate. A resolution cannot publish or start an application.
func (m *Manager) runAPKResolutionLocked(ctx context.Context, r Request, plan APKRevisionPlan, trust apkTrust, maxInput int64, budget apkWorkspaceBudget) (out apkSelection, result error) {
	phase := "P4_RESOLUTION_INDEX_VERIFY"
	defer func() {
		if result != nil {
			result = fmt.Errorf("%s: %w", phase, result)
		}
	}()
	if m == nil || m.create == nil || m.lifecycle == nil || m.installBlocked || ctx.Err() != nil {
		return out, errors.New("P4_RESOLUTION_MANAGER_UNAVAILABLE")
	}
	if _, ok := ctx.Deadline(); !ok {
		return out, errors.New("P4_RESOLUTION_DEADLINE_REQUIRED")
	}
	if err := workerResourcesAbsent(r); err != nil {
		return out, err
	}
	p, indexes, err := prepareAPKResolution(ctx, managedRoot, r.Session, plan, trust, maxInput)
	if err != nil {
		return out, err
	}
	if p.revision != r.Revision {
		return out, errors.New("P4_RESOLUTION_IDENTITY_MISMATCH")
	}
	// Only remove this exclusive stage after the worker and mounts are gone.
	defer func() {
		if workerResourcesAbsent(r) != nil || noAPKRevisionMounts(managedRoot, p.directory) != nil {
			m.installBlocked = true
			out = apkSelection{}
			result = errors.Join(result, errors.New("P4_RESOLUTION_RECOVERY_REQUIRED"))
			return
		}
		if e := os.RemoveAll(p.directory); e != nil {
			out = apkSelection{}
			result = errors.Join(result, e)
		}
	}()
	phase = "P4_RESOLUTION_WORKSPACE"
	w, err := mountAPKWorkspace(managedRoot, p, r.Mapping, budget)
	if err != nil {
		return out, err
	}
	defer func() {
		if workerResourcesAbsent(r) != nil {
			return
		}
		if e := releaseAPKWorkspace(w); e != nil {
			out = apkSelection{}
			result = errors.Join(result, e)
		}
	}()
	if err = exposeAPKInputs(filepath.Join(p.directory, "input")); err != nil {
		return out, err
	}
	for _, name := range []string{"etc", "etc/apk", "etc/apk/keys"} {
		dir := filepath.Join(w.target, name)
		if err = os.Mkdir(dir, 0700); err != nil {
			return out, err
		}
		// Public guest system directory; APK key directories remain private.
		if name == "etc" {
			if err = os.Chmod(dir, 0755); err != nil {
				return out, err
			}
		}
		if err = os.Chown(dir, int(r.Mapping.Base), int(r.Mapping.Base)); err != nil {
			return out, err
		}
	}
	device, err := backingDevice(p.directory)
	if err != nil {
		return out, err
	}
	phase = "P4_RESOLUTION_WORKER"
	if err = runAPKWorker(ctx, r, p, w, p.resolveArgs, device); err != nil {
		return out, err
	}
	if err = workerResourcesAbsent(r); err != nil {
		return out, err
	}
	phase = "P4_RESOLUTION_SELECTION"
	return readAPKSelection(ctx, w, plan, indexes, maxInput)
}
