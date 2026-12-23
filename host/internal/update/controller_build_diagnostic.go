package update

import (
	"context"
	"fmt"
	"nelvi.host/internal/hostpath"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// Keep only a bounded tail of local build output. Never return raw Docker
// output: it can contain registry credentials, URLs or other host secrets.
const controllerBuildDiagnosticLimit = 64 << 10

type controllerBuildOutput struct {
	tail      []byte
	log       *os.File
	remaining int64
	truncated bool
	logFailed bool
}

func (b *controllerBuildOutput) Write(p []byte) (int, error) {
	n := len(p)
	if b.log != nil && !b.logFailed {
		size := int64(n)
		if size > b.remaining {
			size = b.remaining
			b.truncated = true
		}
		if size > 0 {
			written, err := b.log.Write(p[:int(size)])
			b.remaining -= int64(written)
			if err != nil || int64(written) != size {
				b.logFailed = true
			}
		}
	}
	if n >= controllerBuildDiagnosticLimit {
		b.tail = append(b.tail[:0], p[n-controllerBuildDiagnosticLimit:]...)
		return n, nil
	}
	if excess := len(b.tail) + n - controllerBuildDiagnosticLimit; excess > 0 {
		copy(b.tail, b.tail[excess:])
		b.tail = b.tail[:len(b.tail)-excess]
	}
	b.tail = append(b.tail, p...)
	return n, nil
}

func (b *controllerBuildOutput) reason() string {
	text := strings.ToLower(string(b.tail))
	switch {
	case strings.Contains(text, "nwc_codec_build_download_failed"):
		return "NWC_CODEC_BUILD_DOWNLOAD_FAILED"
	case strings.Contains(text, "nwc_codec_build_integrity_failed"):
		return "NWC_CODEC_BUILD_INTEGRITY_FAILED"
	case strings.Contains(text, "nwc_codec_build_artifact_missing"):
		return "NWC_CODEC_BUILD_ARTIFACT_MISSING"
	case strings.Contains(text, "nwc_codec_build_shared_library"):
		return "NWC_CODEC_BUILD_SHARED_LIBRARY"
	case strings.Contains(text, "nwc_codec_build_arch_unsupported"):
		return "NWC_CODEC_BUILD_ARCH_UNSUPPORTED"
	case strings.Contains(text, "nwc_codec_build_diffutils_required"), strings.Contains(text, "diff missing: try installing diffutils"):
		return "NWC_CODEC_BUILD_DIFFUTILS_REQUIRED"
	case strings.Contains(text, "nwc_codec_build_vpx_configure_failed"):
		return "NWC_CODEC_BUILD_VPX_CONFIGURE_FAILED"
	case strings.Contains(text, "nwc_codec_build_vpx_compile_failed"):
		return "NWC_CODEC_BUILD_VPX_COMPILE_FAILED"
	case strings.Contains(text, "nwc_codec_build_vpx_install_failed"):
		return "NWC_CODEC_BUILD_VPX_INSTALL_FAILED"
	case strings.Contains(text, "nwc_codec_build_opus_configure_failed"):
		return "NWC_CODEC_BUILD_OPUS_CONFIGURE_FAILED"
	case strings.Contains(text, "nwc_codec_build_opus_compile_failed"):
		return "NWC_CODEC_BUILD_OPUS_COMPILE_FAILED"
	case strings.Contains(text, "nwc_codec_build_opus_install_failed"):
		return "NWC_CODEC_BUILD_OPUS_INSTALL_FAILED"
	case strings.Contains(text, "nwc_build_probes_failed:"):
		for _, line := range strings.Split(text, "\n") {
			_, summary, ok := strings.Cut(line, "nwc_build_probes_failed:")
			if !ok {
				continue
			}
			var failed []string
			for _, name := range strings.Fields(summary) {
				switch name {
				case "opus", "vp8", "gtk", "xkb":
					failed = append(failed, strings.ToUpper(name))
				}
			}
			if len(failed) != 0 {
				return "NWC_BUILD_PROBES_FAILED (" + strings.Join(failed, ", ") + ")"
			}
		}
		return "NWC_BUILD_PROBES_FAILED"
	case strings.Contains(text, "nwc_build_probe_not_executed"):
		return "NWC_BUILD_PROBE_NOT_EXECUTED"
	case strings.Contains(text, "nwc_build_probe_opus_failed"), strings.Contains(text, "fatal error: opus/opus.h: no such file or directory"), strings.Contains(text, "fatal error: opus.h: no such file or directory"):
		return "NWC_BUILD_PROBE_OPUS_FAILED"
	case strings.Contains(text, "nwc_build_probe_vp8_failed"):
		return "NWC_BUILD_PROBE_VP8_FAILED"
	case strings.Contains(text, "nwc_build_probe_gtk_failed"):
		return "NWC_BUILD_PROBE_GTK_FAILED"
	case strings.Contains(text, "nwc_build_probe_xkb_failed"):
		return "NWC_BUILD_PROBE_XKB_FAILED"
	case strings.Contains(text, "nwc_codec_build_pkg_config_invalid"):
		return "NWC_CODEC_BUILD_PKG_CONFIG_INVALID"
	case strings.Contains(text, "nwc_codec_build_link_failed"):
		return "NWC_CODEC_BUILD_LINK_FAILED"
	case strings.Contains(text, "nwc_selftest_vp8"):
		return "NWC_SELFTEST_VP8"
	case strings.Contains(text, "nwc_selftest_opus"):
		return "NWC_SELFTEST_OPUS"
	case strings.Contains(text, "nwc_selftest_bootstrap"):
		return "NWC_SELFTEST_BOOTSTRAP"
	case strings.Contains(text, "nwc_preflight_catalog"):
		return "NWC_PREFLIGHT_CATALOG"
	case strings.Contains(text, "nwc_bootstrap_identity"):
		return "NWC_BOOTSTRAP_IDENTITY"
	case strings.Contains(text, "nwc_preflight_xkb"):
		return "NWC_PREFLIGHT_XKB"
	case strings.Contains(text, "nwc_target_image_selftest_failed"):
		return "NWC_TARGET_IMAGE_SELFTEST_FAILED"
	case strings.Contains(text, "nwc_build_probe_failed"):
		return "NWC_BUILD_PROBE_FAILED"
	case strings.Contains(text, "nwc_codec_build_elf_dependencies"):
		return "NWC_CODEC_BUILD_ELF_DEPENDENCIES"
	case strings.Contains(text, "libpq-fe.h: no such file or directory"), strings.Contains(text, "cannot find -lpq"), strings.Contains(text, "library not found for -lpq"):
		return "GO_BUILD_LIBPQ_DEPENDENCY_MISSING (libpq-dev)"
	case strings.Contains(text, "build constraints exclude all go files"):
		return "GO_BUILD_CONSTRAINTS_EXCLUDE_PACKAGE (check CGO and build tags)"
	case strings.Contains(text, "no space left on device"):
		return "DOCKER_STORAGE_FULL"
	case strings.Contains(text, "server misbehaving"), strings.Contains(text, "no such host"), strings.Contains(text, "temporary failure in name resolution"):
		return "DOCKER_BUILD_DNS_FAILED"
	case strings.Contains(text, "toomanyrequests"), strings.Contains(text, "429 too many requests"):
		return "DOCKER_REGISTRY_RATE_LIMIT"
	case strings.Contains(text, "failed to authorize"), strings.Contains(text, "pull access denied"), strings.Contains(text, "unauthorized"):
		return "DOCKER_REGISTRY_AUTH_FAILED"
	case strings.Contains(text, "failed to load metadata"), strings.Contains(text, "failed to resolve source metadata"):
		return "DOCKER_BASE_IMAGE_METADATA_FAILED"
	case strings.Contains(text, "cannot connect to the docker daemon"):
		return "DOCKER_DAEMON_UNAVAILABLE"
	case strings.Contains(text, "secret nelvi_build_authorization"):
		return "DOCKER_BUILD_AUTHORIZATION_FAILED"
	case strings.Contains(text, "undefined:"), strings.Contains(text, "cannot use "), strings.Contains(text, "syntax error:"), strings.Contains(text, "import cycle not allowed"):
		return "GO_COMPILATION_FAILED"
	default:
		return "DOCKER_BUILD_FAILED_UNCLASSIFIED"
	}
}

// A private local build log is opt-in by the canonical caller. The full log
// never enters the public error or API; the returned path is local only.
// Preserve up to 32 MiB plus the diagnostic tail if the build was very noisy.
func openImageBuildLog(dir string) (*os.File, error) {
	if err := hostpath.NoSymlinkPath(dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if err := hostpath.NoSymlinkPath(dir); err != nil {
		return nil, err
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() || st.Mode().Perm() != 0700 {
		return nil, fmt.Errorf("BUILD_LOG_DIRECTORY_NOT_PRIVATE")
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid != uint32(os.Geteuid()) {
		return nil, fmt.Errorf("BUILD_LOG_DIRECTORY_OWNER")
	}
	return os.CreateTemp(dir, "native-image-build-*.log")
}

func runImageBuild(ctx context.Context, cmd *exec.Cmd, component string, privateDir ...string) error {
	output := &controllerBuildOutput{remaining: 32 << 20}
	if len(privateDir) == 1 {
		var e error
		output.log, e = openImageBuildLog(privateDir[0])
		output.logFailed = e != nil
	}
	// os/exec serializes writes when stdout and stderr share the same writer.
	cmd.Stdout, cmd.Stderr = output, output
	err := cmd.Run()
	suffix := ""
	if output.log != nil {
		if err != nil && output.truncated && !output.logFailed {
			if _, e := output.log.Write([]byte("\n[nelvi: build log clipped; final diagnostic tail follows]\n")); e != nil {
				output.logFailed = true
			}
			if _, e := output.log.Write(output.tail); e != nil {
				output.logFailed = true
			}
		}
		if e := output.log.Close(); e != nil {
			output.logFailed = true
		}
		if err == nil {
			_ = os.Remove(output.log.Name())
		} else {
			suffix = fmt.Sprintf(" (private build log: %s)", output.log.Name())
		}
	}
	if err != nil {
		if output.logFailed {
			suffix += " (private build log incomplete or unavailable)"
		}
		if ctx.Err() != nil {
			return fmt.Errorf("%s_IMAGE_BUILD_FAILED: DOCKER_BUILD_INTERRUPTED: %w%s", component, ctx.Err(), suffix)
		}
		return fmt.Errorf("%s_IMAGE_BUILD_FAILED: %s: %w%s", component, output.reason(), err, suffix)
	}
	return nil
}
