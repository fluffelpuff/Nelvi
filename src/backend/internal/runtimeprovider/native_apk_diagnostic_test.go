package runtimeprovider

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestNativeAPKDiagnosticCanonicalChain(t *testing.T) {
	got := NewNativeAPKFailure(APKResolve, errors.Join(fmt.Errorf("P4_RESOLUTION_WORKER: %w", errors.New("P4_WORKER_CREATE: /private/path")), errors.New("P6_GATEWAY_AUTHORITY_LOST"), errors.New("P4_UNKNOWN_SECRET")))
	if got.Code() != "P4_WORKER_CREATE" || !strings.Contains(got.Error(), "P6_GATEWAY_AUTHORITY_LOST") || strings.Contains(got.Error(), "private") || strings.Contains(got.Error(), "SECRET") {
		t.Fatal(got)
	}
	if _, ok := ParseNativeAPKFailure(got.Code(), got.Error()); !ok {
		t.Fatal("canonical failure rejected")
	}
	for _, bad := range []string{"phase=apk-resolve; codes=P4_UNKNOWN_SECRET", "phase=secret; codes=P4_WORKER_CREATE", "phase=apk-resolve; codes=P4_WORKER_CREATE,P4_WORKER_CREATE", "phase=apk-resolve; codes=P4_WORKER_CREATE: secret"} {
		if _, ok := ParseNativeAPKFailure("P4_WORKER_CREATE", bad); ok {
			t.Fatal("untrusted failure accepted", bad)
		}
	}
}
func TestNativeAPKPhaseMilestones(t *testing.T) {
	previous := 0
	for _, p := range []NativeAPKPhase{APKAuthority, APKGateway, APKIndexes, APKResolve, APKDownload, APKRevision, APKInstall, APKPublication} {
		n, m, ok := p.Progress()
		if !ok || n <= previous || n >= 100 || m == "" {
			t.Fatal(p, n, m)
		}
		previous = n
	}
}

func TestAPKWorkerSpecificAndCleanupCodesAcrossTransport(t *testing.T) {
	for _, c := range []string{"ROOTFS", "BIND_MOUNT", "CGROUP", "PIVOT_ROOT", "MOUNT_REMAP", "MOUNT_SETNS_EINVAL", "DATABASE", "XATTR", "PACKAGE_SCRIPT"} {
		primary := "P4_WORKER_DIAG_" + c
		cleanup := "P4_WORKER_CLEANUP_DIAG_" + c
		got := NewNativeAPKFailure(APKResolve, errors.Join(errors.New("P4_WORKER_CREATE"), errors.New(primary), errors.New(cleanup)))
		if got.Code() != "P4_WORKER_CREATE" || !strings.Contains(got.Error(), primary) || !strings.Contains(got.Error(), cleanup) {
			t.Fatal(got)
		}
		if _, ok := ParseNativeAPKFailure(got.Code(), got.Error()); !ok {
			t.Fatal(got)
		}
	}
}

func TestNativeDirectAPKDiagnosticCodes(t *testing.T) {
	for _, code := range []string{"NATIVE_DIRECT_WORKER_SPEC", "NATIVE_DIRECT_WORKER_CAP_POLICY", "NATIVE_DIRECT_CAPABILITY", "NATIVE_DIRECT_BIND_FLAGS", "NATIVE_DIRECT_EXIT_REPORT_MISSING", "P4_APK_OCI_PROBE_OUTPUT_INVALID", "P4_APK_EMPTY_DB_INVALID", "P4_APK_BASE_DATA_INVALID"} {
		if !ValidNativeAPKCodes([]string{code, "P4_INSTALL_OS_EPERM"}) {
			t.Fatal(code)
		}
		failure := NewNativeAPKFailure(APKInstall, errors.New(code))
		if failure.Code() != code {
			t.Fatal(failure)
		}
		if _, ok := ParseNativeAPKFailure(failure.Code(), failure.Error()); !ok {
			t.Fatal(failure)
		}
	}
	if ValidNativeAPKCodes([]string{"NATIVE_DIRECT_UNRECOGNIZED_SECRET"}) {
		t.Fatal("unapproved code accepted")
	}
}

func TestNativeResourceAdmissionDiagnostic(t *testing.T) {
	for _, c := range []string{"P3_CGROUP_PARENT_POLICY", "P3_MANAGER_RESOURCE_POLICY", "P3_RESOURCE_EVIDENCE_INVALID", "P3_RESOURCE_MEMORY_ADMISSION"} {
		if !ValidNativeAPKCodes([]string{"P4_APK_STAGE_3", c}) {
			t.Fatalf("resource code rejected: %s", c)
		}
	}
}

func TestNativeGuestGraphicsPreflightCode(t *testing.T) {
	if !ValidNativeSessionStartCodes([]string{"NATIVE_DIRECT_GRAPHICS_PREFLIGHT", "NATIVE_DIRECT_ERRNO_13"}) {
		t.Fatal("preflight diagnostic lost")
	}
}

func TestNativeNWCStartupDiagnostics(t *testing.T) {
	for _, code := range []string{"NATIVE_DIRECT_NWC_ABI", "NATIVE_DIRECT_NWC_LOADER", "NATIVE_DIRECT_NWC_CONTROL"} {
		if !ValidNativeSessionStartCodes([]string{code}) {
			t.Fatal(code)
		}
	}
}
