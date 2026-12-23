package sandbox

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// Local ephemeral evidence, not an installed root, job record or authority.
// A future isolated executor must perform every command and prove teardown
// before installed-state validation. This type does not run apk or scripts.
type apkInstallPreparation struct {
	directory, revision                          string
	expected                                     map[string]apkIndexEntry
	verifyArgs, initArgs, solveArgs, installArgs []string
	resolveArgs                                  []string
	diskProbe                                    bool
}

// Use the very same verified input, private workspace, worker and offline
// apk add path. Installing the data-only base package first makes account
// availability independent of the solver's package installation order.
func (p apkInstallPreparation) baseDataPreparation(arch string) (apkInstallPreparation, error) {
	if _, ok := p.expected[apkBaseDataPackage]; !ok || (arch != "aarch64" && arch != "x86_64") {
		return apkInstallPreparation{}, errors.New("P4_APK_BASE_DATA_INVALID")
	}
	p.installArgs = append(apkOfflinePrefix(arch), "add", apkBaseDataPackage)
	return p, nil
}

// Called only after worker teardown and workspace/parent identity checks.
// Never read the Host-System account database or follow package-owned links.
func validateAPKBaseAudioGroup(root string, mapping Mapping) error {
	invalid := errors.New("P4_APK_BASE_DATA_INVALID")
	if !mapping.valid() || checkAPKWorkerTargets(root, mapping) != nil {
		return invalid
	}
	fd, err := syscall.Open(filepath.Join(root, "etc", "group"), syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return invalid
	}
	f := os.NewFile(uintptr(fd), "apk-base-group")
	defer f.Close()
	var st syscall.Stat_t
	const limit = 64 << 10
	if syscall.Fstat(fd, &st) != nil || st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Nlink != 1 || st.Uid != mapping.Base || st.Gid != mapping.Base || st.Mode&0022 != 0 || st.Size > limit {
		return invalid
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(raw) > limit {
		return invalid
	}
	count := 0
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Split(line, ":")
		if fields[0] != "audio" {
			continue
		}
		if len(fields) != 4 {
			return invalid
		}
		gid, e := strconv.ParseUint(fields[2], 10, 32)
		if e != nil || gid == 0 || gid >= mappingSize {
			return invalid
		}
		count++
	}
	if count != 1 {
		return invalid
	}
	return nil
}

// Fixed argv for release-owned apk inside the isolated install namespace.
// The solver preflight is not assembly. Native apk add must still verify
// archives, solve dependencies and run scripts inside the isolated job.
func apkNativeCommands(p APKRevisionPlan) (verify, initDB, solve, install []string, err error) {
	install, err = p.OfflineAPKArgs()
	if err != nil {
		return nil, nil, nil, nil, err
	}
	c, err := p.canonical()
	if err != nil {
		return nil, nil, nil, nil, err
	}
	prefix := apkOfflinePrefix(c.Architecture)
	verify = append(append([]string(nil), prefix...), "verify")
	for _, pkg := range c.Packages {
		verify = append(verify, "/install/input/repos/"+pkg.Repository+"/"+c.Architecture+"/"+pkg.Name+"-"+pkg.Version+".apk")
	}
	// APK v2 removes CREATE and WRITE in simulation mode. Initialize the
	// empty database using the same offline worker, with no package operands.
	initDB = append(apkOfflinePrefix(c.Architecture), "--initdb", "add")
	solve = append([]string{"--simulate"}, install...)
	return verify, initDB, solve, install, nil
}

// Extend existing verification and staging. Expected installed identities come
// from verified signed packages; no partial evidence escapes failed checks.
func prepareAPKInstall(ctx context.Context, root, job string, p APKRevisionPlan, trust apkTrust, maxBytes int64) (apkInstallPreparation, error) {
	var out apkInstallPreparation
	revision, err := p.RevisionID()
	if err != nil {
		return out, err
	}
	verify, initDB, solve, install, err := apkNativeCommands(p)
	if err != nil {
		return out, err
	}
	expected := make(map[string]apkIndexEntry)
	if err = collectAPKSnapshot(ctx, root, p, trust, maxBytes, func(entry apkIndexEntry) { expected[entry.name] = entry }); err != nil {
		return out, err
	}
	if len(expected) != len(p.Packages) {
		return out, errors.New("P4_INCOMPLETE_VERIFIED_PACKAGE_SET")
	}
	dir, err := stageAPKInputs(ctx, root, job, p, maxBytes)
	if err != nil {
		return out, err
	}
	return apkInstallPreparation{directory: dir, revision: revision, expected: expected, verifyArgs: verify, initArgs: initDB, solveArgs: solve, installArgs: install}, nil
}

// Only inspect the exact private workspace after its worker has been stopped.
// APK must have created an empty world and installed database, not seeded
// dependencies or an existing package database. Reject links and foreign owners.
func validateAPKEmptyDatabase(root string, mapping Mapping) error {
	if !mapping.valid() {
		return errors.New("P4_APK_EMPTY_DB_INVALID")
	}
	for _, path := range [][]string{{"etc", "apk", "world"}, {"lib", "apk", "db", "installed"}} {
		if err := validateAPKEmptyDBFile(root, mapping.Base, path); err != nil {
			return fmt.Errorf("P4_APK_EMPTY_DB_INVALID: %w", err)
		}
	}
	return nil
}

func validateAPKEmptyDBFile(root string, owner uint32, path []string) error {
	fd, err := syscall.Open(root, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { syscall.Close(fd) }()
	for _, name := range path[:len(path)-1] {
		var st syscall.Stat_t
		if err = syscall.Fstat(fd, &st); err != nil {
			return err
		}
		if st.Uid != owner || st.Gid != owner || st.Mode&0022 != 0 {
			return errors.New("unexpected database directory owner or permissions")
		}
		next, e := syscall.Openat(fd, name, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
		if e != nil {
			return e
		}
		syscall.Close(fd)
		fd = next
	}
	var st syscall.Stat_t
	if err = syscall.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Uid != owner || st.Gid != owner || st.Mode&0022 != 0 {
		return errors.New("unexpected database directory owner or permissions")
	}
	file, err := syscall.Openat(fd, path[len(path)-1], syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(file), "apk-empty-database")
	defer f.Close()
	if err = syscall.Fstat(file, &st); err != nil {
		return err
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Nlink != 1 || st.Uid != owner || st.Gid != owner || st.Mode&0022 != 0 || st.Size > 4096 {
		return errors.New("unsafe database file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return err
	}
	if len(raw) > 4096 || len(strings.TrimSpace(string(raw))) != 0 {
		return errors.New("database is not empty")
	}
	return nil
}

// Check the native APK v2 installed database after the future isolated job
// has exited and its writers are independently stopped. The manager must
// open the reader from the owned root. The database alone cannot prove
// payload integrity, script safety, immutable publication or readiness.
func (p apkInstallPreparation) validateInstalled(ctx context.Context, reader io.Reader, maxBytes int64) error {
	if !digest.MatchString(p.revision) || len(p.expected) == 0 || reader == nil || maxBytes <= 0 || maxBytes == int64(^uint64(0)>>1) {
		return errors.New("P4_INVALID_INSTALLED_VALIDATION")
	}
	limited := &io.LimitedReader{R: apkContextReader{ctx, reader}, N: maxBytes + 1}
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	fields := map[string]string{}
	seen := map[string]bool{}
	record := false
	flush := func() error {
		if !record {
			return nil
		}
		name := fields["P"]
		want, ok := p.expected[name]
		archMatches := fields["A"] == want.arch || (want.archiveArch != "" && fields["A"] == want.archiveArch)
		if !ok || seen[name] || fields["V"] != want.version || !archMatches || fields["C"] != want.checksum || len(fields) != 4 {
			return errors.New("P4_INSTALLED_PACKAGE_SET_MISMATCH")
		}
		seen[name] = true
		fields = map[string]string{}
		record = false
		return nil
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if err := flush(); err != nil {
				return err
			}
			continue
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok || len(key) != 1 {
			return errors.New("P4_INVALID_INSTALLED_RECORD")
		}
		record = true
		switch key {
		case "P", "V", "A", "C":
			if _, exists := fields[key]; exists || val == "" {
				return errors.New("P4_DUPLICATE_OR_EMPTY_INSTALLED_FIELD")
			}
			fields[key] = val
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if limited.N == 0 {
		return errors.New("P4_INSTALLED_DATABASE_BUDGET")
	}
	if err := flush(); err != nil {
		return err
	}
	if len(seen) != len(p.expected) {
		return fmt.Errorf("P4_INSTALLED_PACKAGE_SET_INCOMPLETE: %d/%d", len(seen), len(p.expected))
	}
	return ctx.Err()
}

// validateInstalledRoot is the filesystem boundary for post-install checking.
// A trusted executor must first prove there are no remaining job processes
// or mounts writing the staged root. Traverse fixed components with no-follow
// descriptors; the installed database must be a single-link regular file.
// This does not publish or accept the root as executable.
func (p apkInstallPreparation) validateInstalledRoot(ctx context.Context, maxBytes int64) error {
	if err := privateDir(p.directory); err != nil {
		return err
	}
	fd, err := syscall.Open(p.directory, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { syscall.Close(fd) }()
	for _, name := range []string{"rootfs", "lib", "apk", "db"} {
		next, err := syscall.Openat(fd, name, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		syscall.Close(fd)
		fd = next
	}
	installed, err := syscall.Openat(fd, "installed", syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(installed), "installed")
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	info, ok := st.Sys().(*syscall.Stat_t)
	if !ok || !st.Mode().IsRegular() || info.Nlink != 1 || st.Size() <= 0 || st.Size() > maxBytes {
		return errors.New("P4_UNSAFE_INSTALLED_DATABASE")
	}
	return p.validateInstalled(ctx, f, maxBytes)
}
