package update

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestControllerBuildDiagnosticIsBoundedAndSecretSafe(t *testing.T) {
	b := &controllerBuildOutput{}
	b.Write([]byte(strings.Repeat("x", controllerBuildDiagnosticLimit*2)))
	b.Write([]byte("private-token=never-disclose\nnelvi/internal/pgclient: build constraints exclude all Go files"))
	if len(b.tail) > controllerBuildDiagnosticLimit || !strings.HasPrefix(b.reason(), "GO_BUILD_CONSTRAINTS_EXCLUDE_PACKAGE") {
		t.Fatal("build diagnostic missing or unbounded")
	}
	cmd := exec.CommandContext(context.Background(), "sh", "-c", "printf '%s\\n' 'private-token=never-disclose' 'lookup auth.docker.io: server misbehaving' >&2; exit 1")
	err := runImageBuild(context.Background(), cmd, "CONTROLLER")
	if err == nil || !strings.Contains(err.Error(), "DOCKER_BUILD_DNS_FAILED") || strings.Contains(err.Error(), "never-disclose") {
		t.Fatalf("unexpected diagnostic: %v", err)
	}
	cmd = exec.CommandContext(context.Background(), "sh", "-c", "echo private-token=never-disclose; exit 1")
	err = runImageBuild(context.Background(), cmd, "CONTROLLER")
	if err == nil || !strings.Contains(err.Error(), "DOCKER_BUILD_FAILED_UNCLASSIFIED") || strings.Contains(err.Error(), "never-disclose") {
		t.Fatalf("unsafe fallback: %v", err)
	}
}

func TestControllerBuildDiagnosticMissingLibpq(t *testing.T) {
	for _, diagnostic := range []string{
		"internal/pgclient/client.go:6:10: fatal error: libpq-fe.h: No such file or directory",
		"/usr/bin/ld: cannot find -lpq: No such file or directory",
		"ld: library not found for -lpq",
	} {
		b := &controllerBuildOutput{}
		b.Write([]byte("private-token=never-disclose\n" + diagnostic))
		if got := b.reason(); got != "GO_BUILD_LIBPQ_DEPENDENCY_MISSING (libpq-dev)" {
			t.Errorf("unexpected libpq diagnostic: %s", got)
		}
	}
}

func TestImageBuildDiagnosticIdentifiesActualComponent(t *testing.T) {
	for _, component := range []string{"CONTROLLER", "NATIVE_RUNTIME", "NATIVE_GATEWAY", "NATIVE_RUNTIME_BASE", "MANAGED_SERVICE_RUNTIME"} {
		cmd := exec.Command("sh", "-c", "echo 'undefined: missingFunction private-token=never-disclose' >&2; exit 1")
		err := runImageBuild(context.Background(), cmd, component)
		if err == nil || !strings.HasPrefix(err.Error(), component+"_IMAGE_BUILD_FAILED: GO_COMPILATION_FAILED") || strings.Contains(err.Error(), "never-disclose") {
			t.Fatalf("wrong diagnostic for %s: %v", component, err)
		}
	}
}

func TestNativeCodecBuildDiagnostics(t *testing.T) {
	for _, marker := range []string{
		"NWC_CODEC_BUILD_DIFFUTILS_REQUIRED", "NWC_CODEC_BUILD_VPX_CONFIGURE_FAILED",
		"NWC_CODEC_BUILD_VPX_COMPILE_FAILED", "NWC_CODEC_BUILD_VPX_INSTALL_FAILED",
		"NWC_CODEC_BUILD_OPUS_CONFIGURE_FAILED", "NWC_CODEC_BUILD_OPUS_COMPILE_FAILED",
		"NWC_CODEC_BUILD_OPUS_INSTALL_FAILED", "NWC_BUILD_PROBE_NOT_EXECUTED",
		"NWC_BUILD_PROBE_FAILED", "NWC_CODEC_BUILD_ELF_DEPENDENCIES",
		"NWC_BUILD_PROBE_OPUS_FAILED", "NWC_BUILD_PROBE_VP8_FAILED", "NWC_BUILD_PROBE_GTK_FAILED", "NWC_BUILD_PROBE_XKB_FAILED",
		"NWC_CODEC_BUILD_PKG_CONFIG_INVALID", "NWC_CODEC_BUILD_LINK_FAILED", "NWC_TARGET_IMAGE_SELFTEST_FAILED", "NWC_SELFTEST_BOOTSTRAP", "NWC_SELFTEST_OPUS", "NWC_SELFTEST_VP8",
		"NWC_CODEC_BUILD_DOWNLOAD_FAILED", "NWC_CODEC_BUILD_INTEGRITY_FAILED", "NWC_CODEC_BUILD_ARTIFACT_MISSING", "NWC_CODEC_BUILD_SHARED_LIBRARY", "NWC_CODEC_BUILD_ARCH_UNSUPPORTED",
	} {
		b := &controllerBuildOutput{}
		b.Write([]byte("private-token=never-disclose\n#38 54.49 " + marker + "\n"))
		if got := b.reason(); got != marker {
			t.Errorf("unexpected native build diagnostic: %s", got)
		}
	}
	b := &controllerBuildOutput{}
	b.Write([]byte("diff missing: Try installing diffutils via your package manager."))
	if got := b.reason(); got != "NWC_CODEC_BUILD_DIFFUTILS_REQUIRED" {
		t.Fatal(got)
	}
}

func TestNativeImageBuildPrivateLog(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	cmd := exec.Command("sh", "-c", "printf '%s\\n' 'private-token=never-disclose' 'fatal error: opus/opus.h: No such file or directory' >&2; exit 1")
	err := runImageBuild(context.Background(), cmd, "NATIVE_RUNTIME", dir)
	if err == nil || !strings.Contains(err.Error(), "NWC_BUILD_PROBE_OPUS_FAILED") || strings.Contains(err.Error(), "never-disclose") {
		t.Fatal(err)
	}
	logs, e := filepath.Glob(filepath.Join(dir, "native-image-build-*.log"))
	if e != nil || len(logs) != 1 || !strings.Contains(err.Error(), logs[0]) {
		t.Fatal(logs, e, err)
	}
	st, e := os.Stat(logs[0])
	if e != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, e)
	}
	data, e := os.ReadFile(logs[0])
	if e != nil || !strings.Contains(string(data), "private-token=never-disclose") || !strings.Contains(string(data), "opus/opus.h") {
		t.Fatal(e)
	}
	if e := runImageBuild(context.Background(), exec.Command("sh", "-c", "echo OK"), "NATIVE_RUNTIME", dir); e != nil {
		t.Fatal(e)
	}
	after, _ := filepath.Glob(filepath.Join(dir, "native-image-build-*.log"))
	if len(after) != 1 {
		t.Fatal(after)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if e = os.Symlink(dir, alias); e != nil {
		t.Fatal(e)
	}
	if _, e = openImageBuildLog(alias); e == nil {
		t.Fatal("symlink log directory accepted")
	}
	public := filepath.Join(t.TempDir(), "public")
	if e = os.Mkdir(public, 0755); e != nil {
		t.Fatal(e)
	}
	if _, e = openImageBuildLog(public); e == nil {
		t.Fatal("non-private directory accepted")
	}
}

func TestNativeImageBuildLogBounded(t *testing.T) {
	f, err := openImageBuildLog(filepath.Join(t.TempDir(), "logs"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b := &controllerBuildOutput{log: f, remaining: 8}
	for _, s := range []string{"0123456789", "NWC_BUILD_PROBE_VP8_FAILED"} {
		if n, e := b.Write([]byte(s)); n != len(s) || e != nil {
			t.Fatal(n, e)
		}
	}
	st, e := f.Stat()
	if e != nil || st.Size() != 8 || !b.truncated || b.reason() != "NWC_BUILD_PROBE_VP8_FAILED" {
		t.Fatal(st, e, b.truncated, b.reason())
	}
}

func TestNativeBuildReportsMultipleProbeFailures(t *testing.T) {
	b := &controllerBuildOutput{}
	b.Write([]byte("#30 8.00 NWC_BUILD_PROBE_OPUS_FAILED\n#30 9.00 NWC_BUILD_PROBE_VP8_FAILED\n#30 10.00 NWC_BUILD_PROBES_FAILED: OPUS VP8 private-token=never-disclose\n"))
	if got := b.reason(); got != "NWC_BUILD_PROBES_FAILED (OPUS, VP8)" {
		t.Fatal(got)
	}
}
