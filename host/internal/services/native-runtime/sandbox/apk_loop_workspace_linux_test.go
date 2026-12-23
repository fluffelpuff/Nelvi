package sandbox

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

func TestAPKLoopRootWithoutFowner(t *testing.T) {
	const child = "NELVI_TEST_APK_LOOP_NO_FOWNER"
	if os.Getenv(child) != "1" {
		if os.Geteuid() != 0 {
			t.Skip("requires root for mapped ownership fixture")
		}
		cmd := exec.Command(os.Args[0], "-test.run=^TestAPKLoopRootWithoutFowner$", "-test.v")
		cmd.Env = append(os.Environ(), child+"=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("restricted capability fixture: %v\n%s", err, out)
		}
		if strings.Contains(string(out), "--- SKIP:") {
			t.Skipf("restricted capability fixture unavailable: %s", out)
		}
		return
	}
	// Linux capability ABI v3: two 32-bit sets of effective/permitted/inheritable.
	// Linux capabilities are thread-local. Keep the entire fixture on one
	// OS thread (also works in cgo-enabled test builds) and restore on exit.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	header := [2]uint32{0x20080522, 0}
	var data [6]uint32
	if _, _, e := syscall.Syscall(syscall.SYS_CAPGET, uintptr(unsafe.Pointer(&header[0])), uintptr(unsafe.Pointer(&data[0])), 0); e != 0 {
		t.Fatal(e)
	}
	if data[0]&3 != 3 {
		t.Skip("CHOWN and DAC_OVERRIDE required")
	}
	old, fixed := filepath.Join(t.TempDir(), "old"), filepath.Join(t.TempDir(), "fixed")
	for _, dir := range []string{old, fixed} {
		if e := os.Mkdir(dir, 0755); e != nil {
			t.Fatal(e)
		}
	}
	// Remove only effective FOWNER on this locked thread. The subprocess
	// isolates the change; the permitted set is retained for restoration.
	original := data
	data[0] &^= 1 << 3
	if _, _, e := syscall.Syscall(syscall.SYS_CAPSET, uintptr(unsafe.Pointer(&header[0])), uintptr(unsafe.Pointer(&data[0])), 0); e != 0 {
		t.Fatal(e)
	}
	defer func() {
		if _, _, e := syscall.Syscall(syscall.SYS_CAPSET, uintptr(unsafe.Pointer(&header[0])), uintptr(unsafe.Pointer(&original[0])), 0); e != 0 {
			t.Errorf("restore capability fixture: %v", e)
		}
	}()
	mapping := Mapping{Base: 65536}
	if e := os.Chown(old, int(mapping.Base), int(mapping.Base)); e != nil {
		t.Fatal(e)
	}
	if e := os.Chmod(old, 0700); !errors.Is(e, syscall.EPERM) {
		t.Fatalf("old ordering should fail without FOWNER: %v", e)
	}
	if e := prepareAPKLoopRoot(fixed, mapping); e != nil {
		t.Fatal(e)
	}
	st, e := os.Stat(fixed)
	if e != nil {
		t.Fatal(e)
	}
	s := st.Sys().(*syscall.Stat_t)
	if st.Mode().Perm() != 0700 || s.Uid != mapping.Base || s.Gid != mapping.Base {
		t.Fatalf("wrong root ownership or permissions: %v %d:%d", st.Mode(), s.Uid, s.Gid)
	}
}

func loopFixture(session string) apkLoopIntent {
	return apkLoopIntent{Version: 1, Session: session, Revision: strings.Repeat("b", 64), Stage: fileIdentity{1, 2}, Target: fileIdentity{1, 3}, Image: fileIdentity{1, 4}, Mapping: Mapping{Base: 65536}, Budget: apkWorkspaceBudget{16 << 20, 128}, Number: 9, Minor: 144}
}
func TestAPKLoopABIIdentity(t *testing.T) {
	if unsafe.Sizeof(apkLoopInfo{}) != 232 || unsafe.Sizeof(apkLoopConfig{}) != 304 || unsafe.Offsetof(apkLoopConfig{}.Info) != 8 {
		t.Fatal("loop ABI drift")
	}
	i := loopFixture("session-" + strings.Repeat("a", 24))
	if !i.valid() {
		t.Fatal("invalid fixture")
	}
	s := apkLoopInfo{Device: 1, Inode: 4, Number: 9, Flags: loopAutoClear}
	if !i.owns(s) {
		t.Fatal("owned loop rejected")
	}
	for _, bad := range []apkLoopInfo{{Device: 2, Inode: 4, Number: 9, Flags: loopAutoClear}, {Device: 1, Inode: 5, Number: 9, Flags: loopAutoClear}, {Device: 1, Inode: 4, Number: 9, Flags: 0}, {Device: 1, Inode: 4, Number: 9, Flags: loopAutoClear, Offset: 4096}, {Device: 1, Inode: 4, Number: 8, Flags: loopAutoClear}} {
		if i.owns(bad) {
			t.Fatal("foreign association accepted", bad)
		}
	}
	for _, bad := range []string{"8:144", "7:-1", "7:1048576", "7:2:3"} {
		if _, e := apkLoopMinor(bad); e == nil {
			t.Fatal("bad device", bad)
		}
	}
	if n, e := apkLoopMinor("7:144\n"); e != nil || n != 144 {
		t.Fatal(n, e)
	}
}
func TestAPKLoopGeometryMount(t *testing.T) {
	b := apkWorkspaceBudget{501 << 20, 200000}
	got, n, e := apkLoopGeometry(b)
	if e != nil || got != b || n == 0 || n > b.Inodes || n%64 != 0 {
		t.Fatal(got, n, e)
	}
	if _, _, e = apkLoopGeometry(apkWorkspaceBudget{4096, 128}); e == nil {
		t.Fatal("small filesystem accepted")
	}
	root := managedRoot
	i := loopFixture("session-" + strings.Repeat("a", 24))
	stage := root + "/cache/apk-staging/" + i.Session
	parent := "42 1 254:1 /data " + root + " rw - ext4 /dev/vda1 rw\n"
	mount := "43 42 7:144 / " + stage + "/rootfs rw,nosuid,nodev - ext4 /dev/loop9 rw\n"
	if id, e := apkLoopMount(parent+mount, root, stage, i); e != nil || id != "43" {
		t.Fatal(id, e)
	}
	for _, bad := range []string{strings.Replace(mount, "7:144", "7:145", 1), strings.Replace(mount, "nosuid,", "", 1), strings.Replace(mount, " - ext4", " shared:1 - ext4", 1), mount + mount, strings.Replace(mount, "/rootfs ", "/rootfs/sub ", 1)} {
		if _, e := apkLoopMount(parent+bad, root, stage, i); e == nil {
			t.Fatal("unsafe mount", bad)
		}
	}
}
func TestAPKLoopIntentAndPreallocation(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("root ownership fixture")
	}
	i := loopFixture("session-" + strings.Repeat("a", 24))
	stage := filepath.Join(t.TempDir(), i.Session)
	if e := os.Mkdir(stage, 0700); e != nil {
		t.Fatal(e)
	}
	f, e := os.OpenFile(filepath.Join(stage, apkLoopImageName), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	if e = f.Truncate(int64(i.Budget.Bytes)); e != nil {
		t.Fatal(e)
	}
	var st syscall.Stat_t
	if e = syscall.Fstat(int(f.Fd()), &st); e != nil {
		t.Fatal(e)
	}
	i.Image = fileIdentity{uint64(st.Dev), st.Ino}
	i.Stage = fileIdentity{i.Image.Device, 2}
	i.Target = fileIdentity{i.Image.Device, 3}
	if v, e := apkLoopImage(stage, i); e == nil {
		v.Close()
		t.Fatal("sparse reservation accepted")
	}
	if e = syscall.Fallocate(int(f.Fd()), 0, 0, int64(i.Budget.Bytes)); e != nil {
		t.Skipf("no fallocate: %v", e)
	}
	v, e := apkLoopImage(stage, i)
	if e != nil {
		t.Fatal(e)
	}
	v.Close()
	if e = writeAPKLoopIntent(stage, i); e != nil {
		t.Fatal(e)
	}
	if got, e := readAPKLoopIntent(stage); e != nil || got != i {
		t.Fatal(got, e)
	}
	if e = writeAPKLoopIntent(stage, i); e == nil {
		t.Fatal("overwrote intent")
	}
	if e = os.Chmod(filepath.Join(stage, apkLoopIntentName), 0644); e != nil {
		t.Fatal(e)
	}
	if _, e = readAPKLoopIntent(stage); e == nil {
		t.Fatal("unsafe permissions")
	}
}
