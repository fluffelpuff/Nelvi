//go:build nelvi_native_lab

package update

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLabPrepareDistributedAgent(t *testing.T) {
	for _, kind := range []string{"regular", "symlink", "parent-symlink", "directory", "non-executable", "checksum-mismatch", "missing", "oversized"} {
		t.Run(kind, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			write := func(rel string, data []byte, mode os.FileMode) {
				t.Helper()
				p := filepath.Join(root, rel)
				if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, data, mode); err != nil {
					t.Fatal(err)
				}
			}
			// Exercise the actual source-matched branch, not the compiler fallback.
			proof := strings.Repeat("a", 64)
			write("host/tools/source-digest.sh", []byte("printf '%s\\n' '"+proof+"'\n"), 0700)
			write("bin/nelvi-source.sha256", []byte(proof+"\n"), 0600)
			name := "nelvi-native-egress-linux-arm64"
			data := bytes.Repeat([]byte("agent"), 700000) // larger than SafeFile metadata limit
			write("bin/nelvi-native-egress.sha256", []byte(labDigest(data)+"  "+name+"\n"), 0600)
			path := filepath.Join(root, "bin", name)
			switch kind {
			case "regular":
				write("bin/"+name, data, 0755)
			case "symlink":
				write("target", data, 0755)
				if err := os.Symlink(filepath.Join(root, "target"), path); err != nil {
					t.Fatal(err)
				}
			case "parent-symlink":
				write("bin/"+name, data, 0755)
				if err := os.Rename(filepath.Join(root, "bin"), filepath.Join(root, "real-bin")); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(root, "real-bin"), filepath.Join(root, "bin")); err != nil {
					t.Fatal(err)
				}
			case "directory":
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			case "non-executable":
				write("bin/"+name, data, 0600)
			case "checksum-mismatch":
				write("bin/"+name, []byte("changed"), 0755)
			case "oversized":
				write("bin/"+name, []byte("agent"), 0755)
				if err := os.Truncate(path, (16<<20)+1); err != nil {
					t.Fatal(err)
				}
			}
			l := nativeLab{ctx: context.Background(), root: root, arch: "arm64"}
			dst := filepath.Join(root, "staged-agent")
			err = l.prepareAgentBinary(dst)
			if kind != "regular" {
				if err == nil {
					t.Fatal("unsafe input accepted")
				}
				if _, statErr := os.Lstat(dst); !os.IsNotExist(statErr) {
					t.Fatalf("unexpected output: %v", statErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(dst)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("staged binary differs: %v", err)
			}
			st, err := os.Stat(dst)
			if err != nil || st.Mode().Perm() != 0700 {
				t.Fatalf("unsafe output mode: %v", err)
			}
		})
	}
}

func TestLabGuardPath(t *testing.T) {
	l := nativeLab{name: "nelvi-native-lab-0123456789abcdef01234567"}
	if l.guardPath() != "/run/nelvi-native-lab-0123456789abcdef01234567-egress" || l.guardPath() == nativeEgressDir {
		t.Fatal("Lab and production transport overlap")
	}
	script := filepath.Join("..", "..", "tools", "native-lab-egress.sh")
	if out, e := exec.Command("bash", "-n", script).CombinedOutput(); e != nil {
		t.Fatalf("supervisor syntax: %v %s", e, out)
	}
	for _, path := range []string{nativeEgressDir, "/tmp/foreign", "/run/nelvi-native-lab-0123456789abcdef01234567-egress/../nelvi-native-egress"} {
		if e := exec.Command("bash", script, "stop", path, strings.Repeat("a", 64), strings.Repeat("b", 64)).Run(); e == nil {
			t.Fatalf("foreign guard path accepted: %s", path)
		}
	}
}
