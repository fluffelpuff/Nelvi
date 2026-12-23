package sandbox

import (
	"context"
	"debug/elf"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// directMount is generated exclusively from the existing trusted session or
// APK contract. No caller-supplied path, mount flags or arbitrary bind list.
type directMount struct {
	source, target   string
	readonly, noexec bool
	directory        bool
}

// The same fixed destinations are used by the manager and the trusted child.
// A worker has a release-owned read-only root and must never create targets.
func directRootTargets(worker bool) []struct{ name, code string } {
	targets := []struct{ name, code string }{
		{"proc", "NATIVE_DIRECT_ROOT_TARGET_PROC"},
		{"dev", "NATIVE_DIRECT_ROOT_TARGET_DEV"},
		{"tmp", "NATIVE_DIRECT_ROOT_TARGET_TMP"},
	}
	if !worker {
		targets = append(targets, struct{ name, code string }{"sys", "NATIVE_DIRECT_ROOT_TARGET_SYS"})
	}
	return targets
}

func validateDirectRootTargets(root string, worker bool) error {
	if err := directMountTarget(root, true); err != nil {
		return fmt.Errorf("NATIVE_DIRECT_ROOT_INVALID: %w", err)
	}
	for _, target := range directRootTargets(worker) {
		if err := directMountTarget(filepath.Join(root, target.name), true); err != nil {
			return fmt.Errorf("%s: %w", target.code, err)
		}
	}
	return nil
}

// Called only for a newly mounted, manager-owned session overlay, before
// launch. Never replace a symlink, file or other conflicting lower entry.
func prepareDirectGuestRootTargets(root string) error {
	if err := directMountTarget(root, true); err != nil {
		return fmt.Errorf("NATIVE_DIRECT_ROOT_INVALID: %w", err)
	}
	for _, target := range directRootTargets(false) {
		path := filepath.Join(root, target.name)
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			if err = os.Mkdir(path, 0700); err != nil {
				return fmt.Errorf("%s: %w", target.code, err)
			}
			// The manager uses umask 077; these directories are only mount
			// placeholders, not writable guest data. Do not chmod existing ones.
			if err = os.Chmod(path, 0755); err != nil {
				return fmt.Errorf("%s: %w", target.code, err)
			}
		} else if err != nil {
			return fmt.Errorf("%s: %w", target.code, err)
		}
		if err := directMountTarget(path, true); err != nil {
			return fmt.Errorf("%s: %w", target.code, err)
		}
	}
	return validateDirectRootTargets(root, false)
}

func (s directInitSpec) mounts() ([]directMount, error) {
	if s.Worker {
		stage := filepath.Join(managedRoot, "cache", "apk-staging", s.Session)
		return []directMount{
			{filepath.Join(stage, "input"), "/install/input", true, true, true},
			{filepath.Join(stage, "rootfs"), "/install/rootfs", false, false, true},
			{filepath.Join(stage, "input", "keys"), "/install/rootfs/etc/apk/keys", true, true, true},
		}, nil
	}
	var out []directMount
	if s.ProfileKey != "" {
		p, err := readProfile(managedRoot, s.ProfileKey)
		if err != nil || p.Mapping != s.Mapping {
			return nil, errors.New("NATIVE_DIRECT_PROFILE_IDENTITY")
		}
		out = append(out, directMount{filepath.Join(managedRoot, "profiles", s.ProfileKey, "data"), "/home/nelvi", false, true, true})
	}
	if s.Graphical {
		graphics := filepath.Join(managedRoot, "sessions", s.Session, "graphics")
		if _, err := profileDataIdentity(graphics, s.Mapping); err != nil {
			return nil, err
		}
		out = append(out, directMount{"/opt/nelvi-graphics", "/opt/nelvi-graphics", true, true, true}, directMount{graphics, "/tmp/nelvi-wayland", false, true, true})
		if s.GraphicsProtocol == "nelvi-ngs-v1" {
			out = append(out, directMount{"/usr/local/bin/nelvi-nwc", "/opt/nelvi-nwc", true, false, false})
		}
	}
	if s.PublicInternet {
		out = append(out, directMount{"/usr/local/bin/nelvi-native-relay", "/opt/nelvi-native-relay", true, false, false}, directMount{"/opt/nelvi-resolv.conf", "/etc/resolv.conf", true, true, false})
	}
	return out, nil
}

// The parent paths are protected by the manager until the launch gate. Reject
// symlinks in every component and unexpected special files. No guest has run
// yet; the profile data itself is not used as a path to any other mount.
func directMountTarget(path string, directory bool) error {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return fmt.Errorf("NATIVE_DIRECT_MOUNT_PATH: %s", path)
	}
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if (directory && !st.IsDir()) || (!directory && !st.Mode().IsRegular()) {
		return errors.New("NATIVE_DIRECT_MOUNT_TYPE")
	}
	return nil
}

func directBind(root string, m directMount, create bool) error {
	target := filepath.Join(root, m.target)
	if err := directMountTarget(m.source, m.directory); err != nil {
		return err
	}
	if create {
		if err := directEnsureTarget(root, m.target, m.directory); err != nil {
			return err
		}
	}
	if err := directMountTarget(target, m.directory); err != nil {
		return err
	}
	if err := syscall.Mount(m.source, target, "", syscall.MS_BIND, ""); err != nil {
		return fmt.Errorf("NATIVE_DIRECT_BIND: %s: %w", m.target, err)
	}
	flags := uintptr(syscall.MS_BIND | syscall.MS_REMOUNT | syscall.MS_NOSUID | syscall.MS_NODEV)
	if m.readonly {
		flags |= syscall.MS_RDONLY
	}
	if m.noexec {
		flags |= syscall.MS_NOEXEC
	}
	if err := syscall.Mount("", target, "", flags, ""); err != nil {
		return fmt.Errorf("NATIVE_DIRECT_BIND_FLAGS: %s: %w", m.target, err)
	}
	return nil
}

func directMountGuestPaths(s directInitSpec) error {
	mounts, err := s.mounts()
	if err != nil {
		return err
	}
	if s.Graphical {
		// /tmp is a newly-created private tmpfs, not the published app root.
		if err = os.Mkdir(filepath.Join(s.Root, "tmp", "nelvi-wayland"), 0700); err != nil {
			return err
		}
	}
	for _, m := range mounts {
		if err = directBind(s.Root, m, !s.Worker); err != nil {
			return err
		}
	}
	return nil
}

// Only the fixed destinations of the launch contract may be created in the
// private writable session overlay. A symlink in any parent is a hard failure.
func directEnsureTarget(root, dest string, directory bool) error {
	if !filepath.IsAbs(dest) || filepath.Clean(dest) != dest || dest == "/" {
		return errors.New("NATIVE_DIRECT_MOUNT_TARGET")
	}
	rel, err := filepath.Rel(root, filepath.Join(root, dest))
	if err != nil {
		return err
	}
	parts := strings.Split(rel, string(filepath.Separator))
	path := root
	for i, name := range parts {
		if name == "" || name == "." || name == ".." {
			return errors.New("NATIVE_DIRECT_MOUNT_TARGET")
		}
		path = filepath.Join(path, name)
		isDir := i < len(parts)-1 || directory
		_, err = os.Lstat(path)
		if os.IsNotExist(err) {
			if isDir {
				// These are only fixed mount placeholders in the private
				// not-yet-started overlay. Manager umask 077 must not make
				// newly created parents (e.g. /opt) inaccessible to the guest.
				if err = os.Mkdir(path, 0700); err == nil {
					err = os.Chmod(path, 0755)
				}
			} else {
				var f *os.File
				f, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0600)
				if err == nil {
					err = errors.Join(f.Chmod(0644), f.Close())
				}
			}
		}
		if err != nil {
			return err
		}
		if err = directMountTarget(path, isDir); err != nil {
			return err
		}
	}
	return nil
}

// Validate the fixed release-owned bind payloads *after* pivot, identity drop
// and seccomp. They are not part of the APK-published ELF closure. Scripts
// and configuration need read access, not an executable mount or mode.
// Do not accept arbitrary guest paths or change permissions here.
func validateDirectSystemFiles(root, arch string, publicInternet bool) error {
	files := []string{"/opt/nelvi-graphics/start.sh", "/opt/nelvi-graphics/sway.conf", "/opt/nelvi-graphics/wayvnc.conf"}
	if publicInternet {
		files = append(files, "/etc/resolv.conf", "/opt/nelvi-native-relay")
	}
	for _, name := range files {
		perm := os.FileMode(0004)
		if name == "/opt/nelvi-native-relay" {
			perm = 0005
		}
		path, err := guestAccessPath(root, name, perm)
		if err == nil {
			err = directMountTarget(filepath.Join(root, name), false)
		}
		if err == nil {
			var f *os.File
			f, err = os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
			if err == nil {
				st, e := f.Stat()
				if e != nil {
					err = e
				} else if !st.Mode().IsRegular() || st.Mode().Perm()&0222 != 0 || st.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 || st.Size() == 0 {
					err = errors.New("invalid read-only system file")
				} else {
					var b [1]byte
					_, err = f.Read(b[:])
				}
				err = errors.Join(err, f.Close())
			}
		}
		if err == nil && name == "/opt/nelvi-native-relay" {
			// The relay is a release-owned static Go executable, not an
			// APK binary. Verify the actual executable mapping too.
			err = validateStaticRelay(path, arch)
		}
		if err != nil {
			return fmt.Errorf("system file %s: %w", name, err)
		}
	}
	return nil
}

// Only the fixed, release-owned relay is inspected as an ELF object here.
// The guest's applications use the Linux loader instead of a second linker.
func validateStaticRelay(path, arch string) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	obj, err := elf.NewFile(f)
	if err != nil {
		return err
	}
	defer obj.Close()
	machine := map[string]elf.Machine{"x86_64": elf.EM_X86_64, "aarch64": elf.EM_AARCH64}[arch]
	if machine == 0 || obj.Machine != machine || obj.Class != elf.ELFCLASS64 || obj.Data != elf.ELFDATA2LSB || (obj.Type != elf.ET_EXEC && obj.Type != elf.ET_DYN) {
		return errors.New("invalid static relay architecture")
	}
	var executable bool
	for _, segment := range obj.Progs {
		if segment.Type == elf.PT_INTERP || segment.Type == elf.PT_DYNAMIC {
			return errors.New("invalid static relay")
		}
		if segment.Type == elf.PT_LOAD && segment.Flags&elf.PF_X != 0 && segment.Filesz > 0 {
			page := uint64(os.Getpagesize())
			mapped, e := syscall.Mmap(int(f.Fd()), int64(segment.Off/page*page), 1, syscall.PROT_READ|syscall.PROT_EXEC, syscall.MAP_PRIVATE)
			if e != nil {
				return e
			}
			if e = syscall.Munmap(mapped); e != nil {
				return e
			}
			executable = true
		}
	}
	if !executable {
		return errors.New("missing executable relay segment")
	}
	return nil
}

func validateDirectNWCExecutable(root, arch string) error {
	const name = "/opt/nelvi-nwc"
	path, e := guestExecutablePath(root, name)
	if e != nil {
		return e
	}
	if e = directMountTarget(filepath.Join(root, name), false); e != nil {
		return e
	}
	f, e := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if e != nil {
		return e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0555 || st.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 {
		return errors.New("NWC_EXECUTABLE_MODE")
	}
	elfFile, e := elf.NewFile(f)
	if e != nil {
		return e
	}
	defer elfFile.Close()
	machine := map[string]elf.Machine{"x86_64": elf.EM_X86_64, "aarch64": elf.EM_AARCH64}[arch]
	if elfFile.Machine != machine || elfFile.Class != elf.ELFCLASS64 || elfFile.Data != elf.ELFDATA2LSB || (elfFile.Type != elf.ET_EXEC && elfFile.Type != elf.ET_DYN) {
		return errors.New("NWC_EXECUTABLE_ARCH")
	}
	needed, e := elfFile.ImportedLibraries()
	if e != nil {
		return fmt.Errorf("NWC_EXECUTABLE_DEPENDENCIES: %w", e)
	}
	if e = validateNWCImports(arch, needed); e != nil {
		return e
	}
	for _, tag := range []elf.DynTag{elf.DT_RPATH, elf.DT_RUNPATH} {
		paths, err := elfFile.DynString(tag)
		if err != nil || len(paths) != 0 {
			return errors.New("NWC_EXECUTABLE_SEARCH_PATH")
		}
	}
	// The compositor is dynamically linked only in its own mapped guest; the
	// manager remains static. Accept the fixed Alpine musl interpreter only.
	interpreter := "/lib/ld-musl-" + arch + ".so.1"
	count := 0
	for _, p := range elfFile.Progs {
		if p.Type != elf.PT_INTERP {
			continue
		}
		count++
		if p.Filesz != uint64(len(interpreter)+1) {
			return errors.New("NWC_EXECUTABLE_INTERPRETER")
		}
		b := make([]byte, p.Filesz)
		if _, e = p.ReadAt(b, 0); e != nil {
			return e
		}
		if string(b) != interpreter+"\x00" {
			return errors.New("NWC_EXECUTABLE_INTERPRETER")
		}
	}
	if count != 1 {
		return errors.New("NWC_EXECUTABLE_INTERPRETER")
	}
	_, e = guestExecutablePath(root, interpreter)
	return e
}

// Match the build's ELF contract. The two static codecs must never appear
// as DT_NEEDED entries, even if a particular application's APK root has them.
func validateNWCImports(arch string, needed []string) error {
	if arch != "x86_64" && arch != "aarch64" {
		return errors.New("NWC_EXECUTABLE_ARCH")
	}
	want := map[string]bool{"libc.musl-" + arch + ".so.1": true, "libxkbcommon.so.0": true}
	for _, name := range needed {
		if !want[name] {
			return fmt.Errorf("NWC_EXECUTABLE_DEPENDENCIES: unexpected %q", name)
		}
		delete(want, name)
	}
	if len(want) != 0 {
		return errors.New("NWC_EXECUTABLE_DEPENDENCIES: required ELF dependency missing")
	}
	return nil
}

// Run the fixed release-owned binary, never an arbitrary application, after
// pivot, credential drop and stacked seccomp. Its actual guest loader checks
// all transitive libraries and relocations, not a manager-side approximation.
// This exits before the manager's start gate; no Wayland or control FDs pass.
func probeDirectNWCExecutable() error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/opt/nelvi-nwc", "--preflight")
	cmd.Env = []string{"PATH=/bin:/usr/bin", "HOME=/tmp", "GOMAXPROCS=2", "LC_ALL=C"}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("NATIVE_DIRECT_NWC_LOADER: %w", errors.Join(err, ctx.Err()))
	}
	return nil
}
