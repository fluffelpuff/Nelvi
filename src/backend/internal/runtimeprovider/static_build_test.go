package runtimeprovider

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The runtime images intentionally build without CGO. Check both the actual
// compiler/linker and the dependency boundary; go list alone can succeed
// even when a transitive package has no source files for CGO_ENABLED=0.
func TestRuntimeConsumersDoNotRequireCGO(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	packages := []string{
		"./cmd/nelvi-service-controller", "./cmd/nelvi-app-runtime",
		"./cmd/nelvi-native-display", "./cmd/nelvi-native-rfb",
		"./cmd/nelvi-native-egress", "./cmd/nelvi-native-gateway",
		"./cmd/nelvi-runtime-smoke", "./cmd/nelvi-terminal-agent",
		"./cmd/nelvi-metrics-agent", "./cmd/nelvi-docker-read-proxy",
	}
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			run := func(args ...string) []byte {
				t.Helper()
				cmd := exec.Command("go", args...)
				cmd.Dir = root
				cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch)
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("CGO-free runtime %s failed: %v\n%s", args[0], err, out)
				}
				return out
			}
			out := run(append([]string{"list", "-deps"}, packages...)...)
			// The Dockerfile compiles the entire controller test package to
			// verify its provisioned APK trust, not just the selected test.
			testDeps := run("list", "-test", "-deps", "./internal/servicecontroller")
			for _, dep := range strings.Fields(string(out) + "\n" + string(testDeps)) {
				switch dep {
				case "nelvi/internal/pgclient", "nelvi/internal/redisclient", "nelvi/internal/narstore", "nelvi/internal/lockservice", "runtime/cgo":
					t.Fatalf("runtime consumer imports Core persistence or CGO: %s", dep)
				}
			}
			output := t.TempDir()
			run(append([]string{"build", "-trimpath", "-ldflags=-s -w", "-o", output}, packages...)...)
			for _, pkg := range packages {
				if info, err := os.Stat(filepath.Join(output, filepath.Base(pkg))); err != nil || info.Size() == 0 {
					t.Fatalf("missing built runtime executable %s: %v", pkg, err)
				}
			}
			run("test", "-c", "-o", filepath.Join(output, "controller.test"), "./internal/servicecontroller")
		})
	}
}
