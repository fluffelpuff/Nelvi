package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeAppIdentity(t *testing.T) {
	for _, home := range []string{"/tmp/home", "/home/nelvi"} {
		root := t.TempDir()
		etc := filepath.Join(root, "etc")
		if err := os.Mkdir(etc, 0755); err != nil {
			t.Fatal(err)
		}
		original := map[string]string{"passwd": "root:x:0:0:root:/root:/bin/sh\nmessagebus:x:100:101:D-Bus:/var/empty:/sbin/nologin", "group": "root:x:0:\nmessagebus:x:101:\n"}
		for name, data := range original {
			if err := os.WriteFile(filepath.Join(etc, name), []byte(data), 0444); err != nil {
				t.Fatal(err)
			}
		}
		for i := 0; i < 2; i++ {
			if err := prepareNativeAppIdentity(root, home); err != nil {
				t.Fatal(err)
			}
		}
		for name, account := range map[string]string{"passwd": "nelvi:x:65532:65532:Nelvi:" + home + ":/sbin/nologin\n", "group": "nelvi:x:65532:\n"} {
			path := filepath.Join(etc, name)
			got, err := os.ReadFile(path)
			if err != nil || string(got) != strings.TrimSuffix(original[name], "\n")+"\n"+account {
				t.Fatalf("%s: %q, %v", name, got, err)
			}
			st, err := os.Stat(path)
			if err != nil || st.Mode().Perm() != 0444 {
				t.Fatalf("%s permissions: %v %v", name, st, err)
			}
		}
	}
}
func TestNativeAppIdentityMissingDatabases(t *testing.T) {
	root := t.TempDir()
	if err := prepareNativeAppIdentity(root, "/home/nelvi"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"passwd", "group"} {
		if _, err := guestAccessPath(root, "/etc/"+name, 0004); err != nil {
			t.Fatal(err)
		}
	}
}
func TestNativeAppIdentityRejectsSymlink(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "etc"), 0755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(outside, "group")
	if err := os.WriteFile(p, []byte("unchanged"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(p, filepath.Join(root, "etc", "group")); err != nil {
		t.Fatal(err)
	}
	if err := prepareNativeAppIdentity(root, "/home/nelvi"); err == nil {
		t.Fatal("symlink accepted")
	}
	if got, err := os.ReadFile(p); err != nil || string(got) != "unchanged" {
		t.Fatalf("external file changed: %q %v", got, err)
	}
}
