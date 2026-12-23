//go:build linux

package servicecontroller

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestManagedNativeGuardState(t *testing.T) {
	raw := "nelvi.native-egress-guard/v1\n9.9.9.9\n192.168.0.0/16\n"
	dns, deny, err := parseManagedEgressState(raw)
	if err != nil || dns.String() != "9.9.9.9:53" || len(deny) != 1 {
		t.Fatal(dns, deny, err)
	}
	for _, bad := range []string{"", raw + "0.0.0.0/0\n", raw + "192.168.0.1/16\n", raw + "::1/128\n"} {
		if _, _, err := parseManagedEgressState(bad); err == nil {
			t.Fatal("invalid guard accepted")
		}
	}
	if os.Geteuid() != 0 {
		t.Skip("root ownership fixture")
	}
	path := filepath.Join(t.TempDir(), "guard-state")
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, _, err := readManagedEgressState(path, now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readManagedEgressState(path, now.Add(4*time.Second)); err == nil {
		t.Fatal("stale state accepted")
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readManagedEgressState(path, now); err == nil {
		t.Fatal("wrong mode accepted")
	}
}

func TestManagedNativeGuardStateRejectsUntrustedObjects(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("root ownership fixture")
	}
	const raw = "nelvi.native-egress-guard/v1\n9.9.9.9\n192.168.0.0/16\n"
	for _, kind := range []string{"symlink", "fifo", "directory", "foreign owner", "empty", "oversized", "future"} {
		t.Run(kind, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "guard-state")
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			switch kind {
			case "symlink":
				must(os.WriteFile(path+".target", []byte(raw), 0600))
				must(os.Symlink(path+".target", path))
			case "fifo":
				must(syscall.Mkfifo(path, 0600))
			case "directory":
				must(os.Mkdir(path, 0700))
			case "foreign owner":
				must(os.WriteFile(path, []byte(raw), 0600))
				must(os.Chown(path, 65532, 65532))
			case "empty":
				must(os.WriteFile(path, nil, 0600))
			case "oversized":
				must(os.WriteFile(path, []byte(strings.Repeat("x", 256<<10)), 0600))
			case "future":
				must(os.WriteFile(path, []byte(raw), 0600))
				future := time.Now().Add(time.Minute)
				must(os.Chtimes(path, future, future))
			}
			if _, _, err := readManagedEgressState(path, time.Now()); err == nil {
				t.Fatal("untrusted guard accepted")
			}
		})
	}
}
