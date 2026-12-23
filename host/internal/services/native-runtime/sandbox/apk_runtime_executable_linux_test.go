package sandbox

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A minimal static ELF fixture for the fixed relay access test; never executed.
func testStaticRelay(arch string) []byte {
	b := make([]byte, 120)
	copy(b, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
	le := binary.LittleEndian
	le.PutUint16(b[16:], 2)
	le.PutUint16(b[18:], map[string]uint16{"aarch64": 183, "x86_64": 62}[arch])
	le.PutUint32(b[20:], 1)
	le.PutUint64(b[32:], 64)
	le.PutUint16(b[52:], 64)
	le.PutUint16(b[54:], 56)
	le.PutUint16(b[56:], 1)
	le.PutUint32(b[64:], 1)
	le.PutUint32(b[68:], 5)
	le.PutUint64(b[96:], uint64(len(b)))
	le.PutUint64(b[104:], uint64(len(b)))
	return b
}

func testWriteGuestFile(t *testing.T, root, name string, data []byte) {
	t.Helper()
	p := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0755); err != nil {
		t.Fatal(err)
	}
}

func testAPKLaunchRoot(t *testing.T, root string) {
	t.Helper()
	for _, name := range []string{"bin/bash", "bin/sh", "bin/busybox", "usr/bin/sway", "usr/bin/swaymsg", "usr/bin/wayvnc", "usr/bin/dbus-run-session", "usr/bin/dbus-daemon", "usr/bin/pulseaudio", "usr/bin/parec", "usr/bin/firefox"} {
		testWriteGuestFile(t, root, name, testStaticRelay("aarch64"))
	}
}

func TestAPKLaunchRootPreflight(t *testing.T) {
	root := t.TempDir()
	p := planFixture()
	testAPKLaunchRoot(t, root)
	if err := validateAPKLaunchRoot(root, p); err != nil {
		t.Fatal(err)
	}
	bash := filepath.Join(root, "bin/bash")
	if err := os.Chmod(bash, 0700); err != nil {
		t.Fatal(err)
	}
	if err := validateAPKLaunchRoot(root, p); err == nil || !strings.HasPrefix(err.Error(), "P4_RUNTIME_EXEC_BASH:") {
		t.Fatal(err)
	}
	if err := os.Remove(bash); err != nil {
		t.Fatal(err)
	}
	// Guest-absolute symlinks resolve inside the immutable root only.
	if err := os.Symlink("/usr/bin/bash", bash); err != nil {
		t.Fatal(err)
	}
	testWriteGuestFile(t, root, "usr/bin/bash", []byte("#!/bin/sh\nexit 0\n"))
	if err := validateAPKLaunchRoot(root, p); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(bash); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/proc/self/exe", bash); err != nil {
		t.Fatal(err)
	}
	if err := validateAPKLaunchRoot(root, p); err == nil {
		t.Fatal("host path escaped guest root")
	}
	if err := os.Remove(bash); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("bash", bash); err != nil {
		t.Fatal(err)
	}
	if err := validateAPKLaunchRoot(root, p); err == nil {
		t.Fatal("symlink cycle accepted")
	}
}

func TestAPKLaunchRootDelegatesLoader(t *testing.T) {
	root := t.TempDir()
	p := planFixture()
	testAPKLaunchRoot(t, root)
	// An executable script's interpreter and actual loader errors belong to
	// the isolated child, not a second manager-side dependency interpreter.
	testWriteGuestFile(t, root, "usr/bin/firefox", []byte("#!/missing/interpreter\n"))
	if err := validateAPKLaunchRoot(root, p); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "usr/bin/swaymsg")); err != nil {
		t.Fatal(err)
	}
	if err := validateAPKLaunchRoot(root, p); err == nil {
		t.Fatal("missing window query executable accepted")
	}
}
