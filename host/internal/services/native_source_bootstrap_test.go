package services

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNativeSourceBootstrapRefresh(t *testing.T) {
	if (runtime.GOOS != "linux" && runtime.GOOS != "darwin") || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		t.Skip("unsupported host")
	}
	for _, tool := range []string{"bash", "sh", "find", "sort", "awk", "mktemp"} {
		if _, e := exec.LookPath(tool); e != nil {
			t.Skip(tool)
		}
	}
	if _, e := exec.LookPath("shasum"); e != nil {
		if _, e = exec.LookPath("sha256sum"); e != nil {
			t.Skip("SHA-256 tool unavailable")
		}
	}
	root := t.TempDir()
	write := func(name, data string, mode os.FileMode) {
		t.Helper()
		p := filepath.Join(root, name)
		if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(p, []byte(data), mode); e != nil {
			t.Fatal(e)
		}
	}
	for _, name := range []string{"nelvi.sh", "host/tools/source-digest.sh"} {
		raw, e := os.ReadFile(filepath.Join("../../..", name))
		if e != nil {
			t.Fatal(e)
		}
		write(name, string(raw), 0700)
	}
	write("VERSION", "26.11.0.2611303\n", 0600)
	write("host/go.mod", "module fixture\n", 0600)
	write("src/backend/go.mod", "module backend\n", 0600)
	name := "nelvi-host-" + runtime.GOOS + "-" + runtime.GOARCH
	manager := "#!/bin/sh\nprintf 'manager\\n'\n"
	write("bin/"+name, manager, 0700)
	write("bin/nelvi-host.sha256", fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(manager)), name), 0600)
	for _, f := range []string{"nelvi-native-egress.sha256", "nelvi-native-egress-linux-amd64", "nelvi-native-egress-linux-arm64"} {
		write("bin/"+f, "fixture\n", 0600)
	}
	write("fake/docker", "#!/bin/sh\nexit 0\n", 0700)
	write("fake/go", "#!/bin/sh\nexit 0\n", 0700)
	write("host/tools/build.sh", `#!/bin/sh
set -eu
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
printf 'rebuilt\n' >> "$ROOT/rebuilds"
bash "$ROOT/host/tools/source-digest.sh" > "$ROOT/bin/nelvi-source.sha256"
`, 0700)
	run := func() (string, error) {
		cmd := exec.Command("sh", filepath.Join(root, "nelvi.sh"))
		cmd.Env = append(os.Environ(), "PATH="+filepath.Join(root, "fake")+string(os.PathListSeparator)+os.Getenv("PATH"))
		b, e := cmd.CombinedOutput()
		return string(b), e
	}
	for i := 0; i < 3; i++ {
		if i == 2 {
			write("host/runtime.go", "package fixture\n", 0600)
		}
		out, e := run()
		if e != nil || !strings.Contains(out, "manager") {
			t.Fatalf("%d: %s %v", i, out, e)
		}
	}
	b, e := os.ReadFile(filepath.Join(root, "rebuilds"))
	if e != nil || string(b) != "rebuilt\nrebuilt\n" {
		t.Fatalf("rebuilds: %q %v", b, e)
	}
	write("bin/"+name, "invalid", 0700)
	out, e := run()
	if e == nil || !strings.Contains(out, "hash mismatch") {
		t.Fatalf("tampered manager accepted: %s %v", out, e)
	}
}
