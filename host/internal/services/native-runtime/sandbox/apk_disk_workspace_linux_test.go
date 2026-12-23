package sandbox

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

func TestAPKDiskSignedBudget(t *testing.T) {
	const mib = 1 << 20
	entries := map[string]apkIndexEntry{
		"large": {size: 55 * mib, installedSize: 160 * mib, hasInstalledSize: true},
		"small": {size: 2 * mib, installedSize: 0, hasInstalledSize: true},
	}
	policy := apkWorkspaceBudget{Bytes: 512 * mib, Inodes: 200000}
	got, err := apkDiskBudget(entries, policy)
	want := uint64(162*mib + 162*mib/4 + 64*mib)
	if err != nil || got.Bytes != want || got.Inodes != policy.Inodes {
		t.Fatal(got, err)
	}
	policy.Bytes = 170 * mib
	if got, err = apkDiskBudget(entries, policy); err != nil || got != policy {
		t.Fatal(got, err)
	}
	policy.Bytes = 161 * mib
	if _, err = apkDiskBudget(entries, policy); err == nil {
		t.Fatal("expanded budget ignored")
	}
	policy.Bytes = 512 * mib
	entries["unknown"] = apkIndexEntry{size: 1}
	if _, err = apkDiskBudget(entries, policy); err == nil {
		t.Fatal("missing signed I accepted")
	}
	delete(entries, "unknown")
	entries["overflow"] = apkIndexEntry{size: 1, installedSize: ^uint64(0), hasInstalledSize: true}
	if _, err = apkDiskBudget(entries, policy); err == nil {
		t.Fatal("overflow accepted")
	}
}

func TestAPKDiskIndexInstalledSize(t *testing.T) {
	raw := "P:busybox\nV:1.0-r0\nA:aarch64\nC:Q1" + base64.StdEncoding.EncodeToString(make([]byte, 20)) + "\nS:4096\n"
	for _, suffix := range []string{"I:-1\n", "I:9223372036854775808\n", "I:4\nI:5\n", "I:no\n"} {
		if _, err := apkIndexEntries([]byte(raw + suffix)); err == nil {
			t.Fatal("invalid installed size accepted", suffix)
		}
	}
	for _, suffix := range []string{"I:0\n", "I:4096\n"} {
		entries, err := apkIndexEntries([]byte(raw + suffix))
		if err != nil {
			t.Fatal(err)
		}
		if !entries["busybox\x001.0-r0\x00aarch64"].hasInstalledSize {
			t.Fatal("missing I")
		}
	}
}

func TestAPKDiskQuotaMountAndCapacity(t *testing.T) {
	root := managedRoot
	stage := root + "/cache/apk-staging/session-0123456789abcdef01234567"
	good := "42 1 254:1 /data " + root + " rw - ext4 /dev/vda1 rw,prjquota\n"
	if err := apkDiskMountEvidence(good, root, stage); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{strings.Replace(good, ",prjquota", "", 1), strings.Replace(good, "ext4", "tmpfs", 1), strings.Replace(good, "rw -", "ro -", 1), strings.Replace(good, " - ext4", " shared:1 - ext4", 1), good + strings.Replace(good, root, stage+"/rootfs", 1), good + good, strings.Replace(good, "rw,prjquota", "", 1)} {
		if apkDiskMountEvidence(bad, root, stage) == nil {
			t.Fatal("accepted mount", bad)
		}
	}
	budget := apkWorkspaceBudget{Bytes: 16 << 20, Inodes: 128}
	fs := syscall.Statfs_t{Type: apkExt4Magic, Bsize: 4096, Bavail: (96 << 20) / 4096, Ffree: 256}
	if err := apkDiskFreeSpace(fs, budget, budget); err != nil {
		t.Fatal(err)
	}
	fs.Bavail--
	if apkDiskFreeSpace(fs, budget, budget) == nil {
		t.Fatal("free block bound ignored")
	}
	fs.Bavail++
	fs.Ffree--
	if apkDiskFreeSpace(fs, budget, budget) == nil {
		t.Fatal("free inode bound ignored")
	}
	if apkDiskFreeSpace(fs, budget, apkWorkspaceBudget{Bytes: budget.Bytes, Inodes: ^uint64(0)}) == nil {
		t.Fatal("overflow accepted")
	}
}

func TestAPKDiskQuotaIntentAndABI(t *testing.T) {
	// Linux stable UAPI layouts are identical on the two supported 64-bit ABIs.
	if unsafe.Sizeof(apkProjectAttrs{}) != 28 || unsafe.Sizeof(apkProjectQuota{}) != 72 || unsafe.Offsetof(apkProjectQuota{}.Valid) != 64 || directSyscalls["quotactl_fd"] != 443 {
		t.Fatal("quota ABI drift")
	}
	if os.Geteuid() != 0 {
		t.Skip("owned intent fixture requires root")
	}
	stage := filepath.Join(t.TempDir(), "session-"+strings.Repeat("a", 24))
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	i := apkDiskIntent{Version: 1, Session: filepath.Base(stage), Revision: strings.Repeat("b", 64), Stage: fileIdentity{1, 2}, Root: fileIdentity{1, 3}, Mapping: Mapping{Base: 65536}, Budget: apkWorkspaceBudget{16 << 20, 128}}
	if err := writeAPKDiskIntent(stage, i); err != nil {
		t.Fatal(err)
	}
	if got, err := readAPKDiskIntent(stage); err != nil || got != i {
		t.Fatal(got, err)
	}
	if err := writeAPKDiskIntent(stage, i); err == nil {
		t.Fatal("existing intent overwritten")
	}
	if err := os.Chmod(filepath.Join(stage, apkDiskIntentName), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := readAPKDiskIntent(stage); err == nil {
		t.Fatal("unsafe intent accepted")
	}
	bad := i
	bad.Root.Device = 2
	if bad.valid() {
		t.Fatal("foreign project accepted")
	}
	bad = i
	bad.Root.Inode = 1 << 32
	if bad.valid() {
		t.Fatal("project ID overflow accepted")
	}
	q := apkProjectQuota{HardBlocks: i.Budget.Bytes / 1024, HardInodes: i.Budget.Inodes}
	if !q.matches(i.Budget) || q.unlimited() {
		t.Fatal("limit readback mismatch")
	}
	q.SoftInodes = 1
	if q.matches(i.Budget) {
		t.Fatal("unexpected soft limit accepted")
	}
}

func TestAPKWorkerOOMEvidence(t *testing.T) {
	for _, tc := range []struct {
		before, after   string
		killed, invalid bool
	}{
		{"oom 0\noom_kill 0\n", "oom 1\noom_kill 1\n", true, false},
		{"oom_kill 1\n", "oom_kill 1\n", false, false},
		{"oom_kill 2\n", "oom_kill 1\n", false, true},
		{"oom_kill 0\n", "oom 1\n", false, true},
		{"oom_kill 0\n", "oom_kill 1\noom_kill 2\n", false, true},
	} {
		got, err := apkWorkerOOM(tc.before, tc.after)
		if got != tc.killed || (err != nil) != tc.invalid {
			t.Fatal(tc, got, err)
		}
	}
	if s := apkWorkerExitEvidence(syscall.WaitStatus(syscall.SIGKILL), true); !strings.Contains(s, "signal=9") {
		t.Fatal(s)
	}
	if s := apkWorkerExitEvidence(syscall.WaitStatus(7<<8), true); s != "exit=code code=7" {
		t.Fatal(s)
	}
	if s := apkWorkerExitEvidence(0, false); s != "exit=unavailable" {
		t.Fatal(s)
	}
}
