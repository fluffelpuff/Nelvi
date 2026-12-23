package sandbox

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"unsafe"
)

// Only the canonical offline add command (not verify, resolve, initdb or
// simulate) needs to materialize package file capabilities. In the disposable
// platform probe the same add command has an empty world. The manager and all
// Native Guests retain their original masks. No application controls this argv.
const directWorkerCaps uint64 = (1 << 0) | (1 << 1) | (1 << 6) | (1 << 7) | (1 << 18)
const directAPKInstallCaps uint64 = directWorkerCaps | (1 << 31) // CAP_SETFCAP

func apkWorkerCapabilityMask(argv []string) uint64 {
	for _, arch := range []string{"aarch64", "x86_64"} {
		prefix := append([]string{"/sbin/apk"}, apkOfflinePrefix(arch)...)
		prefix = append(prefix, "add")
		if len(argv) < len(prefix) || !equalAPKArgs(argv[:len(prefix)], prefix) {
			continue
		}
		valid := true
		for _, name := range argv[len(prefix):] {
			if !apkName.MatchString(name) {
				valid = false
				break
			}
		}
		if valid {
			return directAPKInstallCaps
		}
	}
	return directWorkerCaps
}

func apkWorkerCapabilityNames(mask uint64) []string {
	names := []string{"CAP_CHOWN", "CAP_DAC_OVERRIDE", "CAP_SETUID", "CAP_SETGID", "CAP_SYS_CHROOT"}
	if mask == directAPKInstallCaps {
		names = append(names, "CAP_SETFCAP")
	}
	return names
}

const apkCapabilityXattr = "security.capability"
const apkFilecapProbeName = ".nelvi-filecap-probe"
const apkPrivilegeBitsProbeName = ".nelvi-privilege-bits-probe"
const apkReadableModeProbeName = ".nelvi-readable-mode-probe"

// Linux returns version 3 capabilities to the manager outside the mapped
// user namespace. Accept only the exact staged namespace root ID, a legal
// capability header, and the defined capability structure. The value is not
// copied or interpreted as a permission grant in the published root.
func validAPKStagingFileCapability(raw []byte, mapping Mapping) bool {
	if len(raw) != 24 || !mapping.valid() {
		return false
	}
	magic := binary.LittleEndian.Uint32(raw)
	return (magic == 0x03000000 || magic == 0x03000001) && binary.LittleEndian.Uint32(raw[20:]) == mapping.Base
}

// This is an exception only for the stopped, mapped staging tree. All other
// metadata remains forbidden, including ACLs, user.*, trusted.* and symlink
// capabilities. Freshly created destination files get no xattrs; the existing
// strict noAPKXattrs readback still rejects every attribute on publication.
func apkStagingXattrs(path string, mode os.FileMode, mapping Mapping) error {
	p, err := syscall.BytePtrFromString(path)
	if err != nil {
		return err
	}
	var names [256]byte
	n, _, errno := syscall.Syscall(syscall.SYS_LLISTXATTR, uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&names[0])), uintptr(len(names)))
	if errno == syscall.ERANGE {
		return errors.New("P4_ROOT_EXTENDED_METADATA")
	}
	if errno != 0 {
		return errno
	}
	if n == 0 {
		return nil
	}
	if n > uintptr(len(names)) || !mode.IsRegular() || string(names[:n]) != apkCapabilityXattr+"\x00" {
		return errors.New("P4_ROOT_EXTENDED_METADATA")
	}
	name, _ := syscall.BytePtrFromString(apkCapabilityXattr)
	var value [24]byte
	n, _, errno = syscall.Syscall6(syscall.SYS_LGETXATTR, uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&value[0])), uintptr(len(value)), 0, 0)
	if errno != 0 || n > uintptr(len(value)) || !validAPKStagingFileCapability(value[:n], mapping) {
		return errors.New("P4_ROOT_EXTENDED_METADATA")
	}
	return nil
}

// Executed by the mapped worker bootstrap after the launch gate, with its
// final credentials, no-new-privileges and stacked Seccomp already applied.
// This fixed non-executable disposable file proves the actual kernel and
// filesystem permit namespaced file capabilities. No unsigned package, fake
// APK result, arbitrary user path, extra utility or manager capability is used.
func probeAPKInstallFileCapability(retainForPlatformProbe bool) (result error) {
	const path = "/install/rootfs/" + apkFilecapProbeName
	fd, err := syscall.Open(path, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0600)
	if err != nil {
		return fmt.Errorf("P4_WORKER_DIAG_XATTR: probe create: %w", err)
	}
	defer func() {
		e := syscall.Close(fd)
		if !retainForPlatformProbe || result != nil || e != nil {
			e = errors.Join(e, syscall.Unlink(path))
		}
		if e != nil {
			result = errors.Join(result, fmt.Errorf("P4_WORKER_DIAG_XATTR: probe cleanup: %w", e))
		}
	}()
	var value [20]byte
	binary.LittleEndian.PutUint32(value[:], 0x02000001)
	binary.LittleEndian.PutUint32(value[4:], 1<<23) // CAP_SYS_NICE; never executed
	name, _ := syscall.BytePtrFromString(apkCapabilityXattr)
	_, _, errno := syscall.Syscall6(syscall.SYS_FSETXATTR, uintptr(fd), uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&value[0])), uintptr(len(value)), 0, 0)
	if errno != 0 {
		return fmt.Errorf("P4_WORKER_DIAG_XATTR: probe set: %w", errno)
	}
	var got [24]byte
	n, _, errno := syscall.Syscall6(syscall.SYS_FGETXATTR, uintptr(fd), uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&got[0])), uintptr(len(got)), 0, 0)
	if errno != 0 || n != uintptr(len(value)) || !bytes.Equal(got[:len(value)], value[:]) {
		return errors.New("P4_WORKER_DIAG_XATTR: probe readback")
	}
	if retainForPlatformProbe {
		modeFD, e := syscall.Open("/install/rootfs/"+apkReadableModeProbeName, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0666)
		if e != nil {
			return fmt.Errorf("P4_ROOT_COPY_MISMATCH: worker umask probe: %w", e)
		}
		var modeStat syscall.Stat_t
		e = errors.Join(syscall.Fstat(modeFD, &modeStat), syscall.Close(modeFD))
		if e != nil || modeStat.Mode&0777 != 0644 {
			return fmt.Errorf("P4_ROOT_COPY_MISMATCH: worker umask mode=%o: %v", modeStat.Mode&0777, e)
		}
		// A separate non-executable empty file proves both bits survive the
		// actual mapped worker's filesystem operations. It is never executed
		// and exists only in the disposable empty-world platform probe.
		fd, err := syscall.Open("/install/rootfs/"+apkPrivilegeBitsProbeName, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0600)
		if err != nil {
			return fmt.Errorf("P4_ROOT_PRIVILEGE_BITS: probe create: %w", err)
		}
		var st syscall.Stat_t
		err = syscall.Fchmod(fd, 06600)
		if err == nil {
			err = syscall.Fstat(fd, &st)
		}
		err = errors.Join(err, syscall.Close(fd))
		if err != nil || st.Mode&07777 != 06600 {
			return fmt.Errorf("P4_ROOT_PRIVILEGE_BITS: probe mode=%o: %v", st.Mode&07777, err)
		}
	}
	return nil
}

// Ignore progress records rather than mistaking a package named libmount for
// a mount syscall failure. All actual errors and unstructured output survive.
func apkInstallProgressLine(line string) bool {
	if !strings.HasPrefix(line, "(") {
		return false
	}
	n, _, ok := strings.Cut(line[1:], ") installing ")
	if !ok {
		return false
	}
	a, b, ok := strings.Cut(n, "/")
	if !ok || a == "" || b == "" {
		return false
	}
	for _, c := range a + b {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
