package update

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestNativeEgressBootstrapInventory(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "native-egress.arguments")
	uid := uint32(os.Geteuid())
	if args, err := readNativeEgressBootstrap(path, uid); err != nil || args != nil {
		t.Fatalf("unconfigured host must remain offline: %v %v", args, err)
	}
	const inventory = "eth0\n1.1.1.1\n65532\n203.0.113.0/24\n"
	write := func(s string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	write(inventory, 0600)
	want := []string{"eth0", "1.1.1.1", "65532", "203.0.113.0/24"}
	if args, err := readNativeEgressBootstrap(path, uid); err != nil || !reflect.DeepEqual(args, want) {
		t.Fatalf("canonical argument format: %v %v", args, err)
	}
	if _, err := readNativeEgressBootstrap(path, uid+1); err == nil {
		t.Fatal("foreign operator accepted")
	}
	for _, mode := range []os.FileMode{0644, 0660, 0666, 0700} {
		write(inventory, mode)
		if _, err := readNativeEgressBootstrap(path, uid); err == nil {
			t.Fatalf("unsafe inventory mode accepted: %o", mode)
		}
	}
	for _, bad := range []string{"", "eth0\n1.1.1.1\n65532\n", inventory + "\n", strings.Replace(inventory, "eth0", "eth0\r", 1), strings.Replace(inventory, "eth0", " eth0", 1), strings.Replace(inventory, "eth0", "eth\x000", 1), strings.Repeat("a", (256<<10)+1)} {
		write(bad, 0600)
		if _, err := readNativeEgressBootstrap(path, uid); err == nil {
			t.Fatalf("invalid inventory accepted (length %d)", len(bad))
		}
	}
	write(inventory, 0600)
	if err := os.Chmod(dir, 0777); err != nil {
		t.Fatal(err)
	}
	if _, err := readNativeEgressBootstrap(path, uid); err == nil {
		t.Fatal("writable inventory parent accepted")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "missing"), path); err != nil {
		t.Fatal(err)
	}
	if _, err := readNativeEgressBootstrap(path, uid); err == nil {
		t.Fatal("inventory symlink accepted")
	}
}
