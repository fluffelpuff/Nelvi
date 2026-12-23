package runtimeprovider

import (
	"context"
	"errors"
	"strconv"
	"strings"
)

// NativeAPKPhase is the canonical, bounded progress vocabulary used by the
// existing job claim and private controller. No publisher-supplied text.
type NativeAPKPhase string

const (
	APKAuthority   NativeAPKPhase = "apk-authority"
	APKGateway     NativeAPKPhase = "apk-gateway"
	APKIndexes     NativeAPKPhase = "apk-indexes"
	APKResolve     NativeAPKPhase = "apk-resolve"
	APKDownload    NativeAPKPhase = "apk-download"
	APKRevision    NativeAPKPhase = "apk-revision"
	APKInstall     NativeAPKPhase = "apk-install"
	APKPublication NativeAPKPhase = "apk-publication"
)

func (p NativeAPKPhase) Progress() (int, string, bool) {
	switch p {
	case APKAuthority:
		return 20, "Verifying install authority", true
	case APKGateway:
		return 30, "Authorizing managed gateway", true
	case APKIndexes:
		return 40, "Acquiring signed repository indexes", true
	case APKResolve:
		return 50, "Verifying indexes and resolving APK dependencies", true
	case APKDownload:
		return 60, "Downloading selected APK archives", true
	case APKRevision:
		return 70, "Verifying immutable revision identity", true
	case APKInstall:
		return 80, "Verifying and installing APKs in isolated worker", true
	case APKPublication:
		return 95, "Verifying published revision and commit authority", true
	}
	return 0, "", false
}

type NativeAPKFailure struct {
	Phase NativeAPKPhase
	Codes []string
}

func (e *NativeAPKFailure) Error() string {
	return "phase=" + string(e.Phase) + "; codes=" + strings.Join(e.Codes, ",")
}
func (e *NativeAPKFailure) Code() string {
	if len(e.Codes) == 0 {
		return "P4_INSTALL_INTERNAL_FAILED"
	}
	for _, code := range e.Codes {
		switch code {
		case "P4_RESOLUTION_INDEX_VERIFY", "P4_RESOLUTION_WORKSPACE", "P4_RESOLUTION_WORKER", "P4_RESOLUTION_SELECTION", "P4_INSTALL_INPUT_VERIFY", "P4_INSTALL_WORKSPACE", "P4_INSTALL_ROOT_VERIFY", "P4_INSTALL_PUBLISH", "P4_APK_STAGE_1", "P4_APK_INIT_DB", "P4_APK_STAGE_2", "P4_APK_BASE_DATA", "P4_APK_STAGE_3":
			continue
		default:
			return code
		}
	}
	return e.Codes[0]
}
func ValidNativeAPKCodes(codes []string) bool {
	return validNativeRuntimeCodes(codes, nativeAPKDiagnosticCode)
}

// Session creation uses the same bounded release-owned vocabulary, with
// start-specific fallback/timeout and a numeric Linux errno, never raw text.
func ValidNativeSessionStartCodes(codes []string) bool {
	return validNativeRuntimeCodes(codes, func(code string) bool {
		if nativeAPKDiagnosticCode(code) || code == "NATIVE_START_PREPARATION_FAILED" || code == "NATIVE_RUNTIME_TIMEOUT" {
			return true
		}
		if raw, ok := strings.CutPrefix(code, "NATIVE_DIRECT_ERRNO_"); ok {
			n, err := strconv.Atoi(raw)
			return err == nil && n > 0 && n <= 4095 && strconv.Itoa(n) == raw
		}
		return false
	})
}

func validNativeRuntimeCodes(codes []string, allowed func(string) bool) bool {
	if len(codes) == 0 || len(codes) > 8 {
		return false
	}
	seen := map[string]bool{}
	for _, c := range codes {
		if !allowed(c) || seen[c] {
			return false
		}
		seen[c] = true
	}
	return true
}

// Wire errors are validated before the Core uses their code or message.
func ParseNativeAPKFailure(code, message string) (*NativeAPKFailure, bool) {
	phase, codes, ok := strings.Cut(message, "; codes=")
	if !ok || !strings.HasPrefix(phase, "phase=") {
		return nil, false
	}
	e := &NativeAPKFailure{NativeAPKPhase(strings.TrimPrefix(phase, "phase=")), strings.Split(codes, ",")}
	_, _, valid := e.Phase.Progress()
	return e, valid && ValidNativeAPKCodes(e.Codes) && e.Code() == code
}

// The only allowed error payload is a chain of known release-owned codes.
func NewNativeAPKFailure(phase NativeAPKPhase, err error) *NativeAPKFailure {
	var existing *NativeAPKFailure
	if errors.As(err, &existing) && ValidNativeAPKCodes(existing.Codes) {
		if _, _, ok := existing.Phase.Progress(); ok {
			return existing
		}
	}
	codes := []string{}
	seen := map[string]bool{}
	add := func(code string) {
		if len(codes) < 8 && nativeAPKDiagnosticCode(code) && !seen[code] {
			codes = append(codes, code)
			seen[code] = true
		}
	}
	var walk func(error, int)
	walk = func(e error, depth int) {
		if e == nil || depth > 24 || len(codes) >= 8 {
			return
		}
		if x, ok := e.(interface{ APKDiagnosticCodes() []string }); ok {
			for _, c := range x.APKDiagnosticCodes() {
				add(c)
			}
		}
		add(strings.SplitN(e.Error(), ":", 2)[0])
		if x, ok := e.(interface{ Unwrap() []error }); ok {
			for _, c := range x.Unwrap() {
				walk(c, depth+1)
			}
		} else {
			walk(errors.Unwrap(e), depth+1)
		}
	}
	walk(err, 0)
	if errors.Is(err, context.DeadlineExceeded) {
		add("P4_INSTALL_DEADLINE_EXCEEDED")
	}
	if errors.Is(err, context.Canceled) {
		add("P4_INSTALL_CANCELLED")
	}
	if len(codes) == 0 {
		add("P4_INSTALL_INTERNAL_FAILED")
	}
	return &NativeAPKFailure{phase, codes}
}

func nativeAPKDiagnosticCode(code string) bool {
	switch code {
	case "P10_COUNTER_DUPLICATE":
		return true
	case "P10_COUNTER_INVALID":
		return true
	case "P10_COUNTER_MISSING":
		return true
	case "P10_DIAGNOSTIC_BINDING_INVALID":
		return true
	case "P10_DIAGNOSTIC_CLEANUP_INVALID":
		return true
	case "P10_DIAGNOSTIC_CODE_INVALID":
		return true
	case "P10_DIAGNOSTIC_COMPONENT_INVALID":
		return true
	case "P10_DIAGNOSTIC_COUNTER_BOUND":
		return true
	case "P10_DIAGNOSTIC_COUNTER_INVALID":
		return true
	case "P10_DIAGNOSTIC_EXIT_INVALID":
		return true
	case "P10_DIAGNOSTIC_ID_INVALID":
		return true
	case "P10_DIAGNOSTIC_IMMUTABLE":
		return true
	case "P10_DIAGNOSTIC_PHASE_INVALID":
		return true
	case "P10_DIAGNOSTIC_STAGE_INVALID":
		return true
	case "P10_DIAGNOSTIC_UNAVAILABLE":
		return true
	case "P10_GATEWAY_DIAGNOSTIC_INVALID":
		return true
	case "P10_GATEWAY_DIAGNOSTIC_UNAVAILABLE":
		return true
	case "P10_GATEWAY_EVIDENCE_ALREADY_ACTIVE":
		return true
	case "P10_GATEWAY_EVIDENCE_BOUND":
		return true
	case "P10_GATEWAY_EVIDENCE_CAPACITY":
		return true
	case "P10_GATEWAY_EVIDENCE_DIRECTORY_CHANGED":
		return true
	case "P10_GATEWAY_EVIDENCE_INVALID":
		return true
	case "P10_GATEWAY_EVIDENCE_NOT_ACTIVE":
		return true
	case "P10_GATEWAY_EVIDENCE_UNAVAILABLE":
		return true
	case "P10_GATEWAY_EVIDENCE_UNSAFE":
		return true
	case "P10_RAW_DIAGNOSTIC_BOUND":
		return true
	case "P10_RAW_DIAGNOSTIC_CAPACITY":
		return true
	case "P10_RAW_DIAGNOSTIC_INVALID":
		return true
	case "P10_RAW_DIAGNOSTIC_UNAVAILABLE":
		return true
	case "P10_RAW_DIAGNOSTIC_UNSAFE":
		return true
	case "P10_RUNTIME_INTERRUPTED":
		return true
	case "P10_SESSION_CHANGED":
		return true
	case "P3_BACKING_IDENTITY":
		return true
	case "P3_BACKING_IS_PARTITION_OR_UNKNOWN":
		return true
	case "P3_CGROUP2_MOUNT_EVIDENCE_CHANGED":
		return true
	case "P3_CGROUP2_WRITABLE_REQUIRED":
		return true
	case "P3_CGROUP_MEMBERSHIP_MISMATCH":
		return true
	case "P3_CGROUP_MISMATCH":
		return true
	case "P3_CGROUP_MOUNT_AMBIGUOUS":
		return true
	case "P3_CGROUP_MOUNT_FLAGS_INVALID":
		return true
	case "P3_CGROUP_MOUNT_IDENTITY_CHANGED_OR_READONLY":
		return true
	case "P3_CGROUP_MOUNT_NOT_NAMESPACE_ROOT":
		return true
	case "P3_CGROUP_MOUNT_PROPAGATION":
		return true
	case "P3_CGROUP_NESTED_MOUNT":
		return true
	case "P3_CGROUP_PARENT_POLICY", "P3_MANAGER_RESOURCE_POLICY", "P3_RESOURCE_EVIDENCE_INVALID", "P3_RESOURCE_MEMORY_ADMISSION":
		return true
	case "P3_CGROUP_ROOT_NOT_EMPTY":
		return true
	case "P3_CGROUP_ROOT_NOT_EXCLUSIVE":
		return true
	case "P3_CGROUP_TREE_ALREADY_PRESENT":
		return true
	case "P3_CONTROLLER_NOT_DELEGATED":
		return true
	case "P3_CONTROLLER_UNAVAILABLE":
		return true
	case "P3_DEVICE_IDENTITY":
		return true
	case "P3_IDENTITY_MAPPING_MISMATCH":
		return true
	case "P3_INVALID_ARGUMENT":
		return true
	case "P3_INVALID_BACKING_DEVICE":
		return true
	case "P3_INVALID_EXECUTABLE":
		return true
	case "P3_INVALID_MAPPING":
		return true
	case "P3_INVALID_MOUNT_DEVICE":
		return true
	case "P3_INVALID_SESSION_SPEC":
		return true
	case "P3_IO_LIMIT_MISMATCH":
		return true
	case "P3_MANAGED_VOLUME_NOT_MOUNTED":
		return true
	case "P3_MANAGER_CAPABILITY_EVIDENCE_MISSING":
		return true
	case "P3_MANAGER_CAPABILITY_MISMATCH":
		return true
	case "P3_MANAGER_CGROUP_MOVE_UNVERIFIED":
		return true
	case "P3_MANAGER_NOT_AT_CGROUP_ROOT":
		return true
	case "P3_MANAGER_NOT_PID1":
		return true
	case "P3_MANAGER_NOT_ROOT_PID1":
		return true
	case "P3_MANAGER_NO_NEW_PRIVS_REQUIRED":
		return true
	case "P3_MANAGER_SECCOMP_FILTER_REQUIRED":
		return true
	case "P3_MANAGER_SECCOMP_REQUIRED":
		return true
	case "P3_MAPPING_CONFLICT":
		return true
	case "P3_NAMESPACE_SHARED":
		return true
	case "P3_NESTED_SECCOMP_FILTER_MISSING":
		return true
	case "P3_OVERLAY_MOUNT":
		return true
	case "P3_PRIVATE_CGROUP_REMOUNT":
		return true
	case "P3_REVISION_UNVERIFIED":
		return true
	case "P3_RUNC_CREATE":
		return true
	case "P3_RUNC_STATE_MISMATCH":
		return true
	case "P3_RUNTIME_STATE":
		return true
	case "P3_SECCOMP_EVIDENCE_AMBIGUOUS":
		return true
	case "P3_SECCOMP_EVIDENCE_INVALID":
		return true
	case "P3_TRUSTED_MANAGER_REQUIRED":
		return true
	case "P3_UNSAFE_DIRECTORY":
		return true
	case "P3_UNSAFE_DIRECTORY_OWNER":
		return true
	case "P3_UNSUPPORTED_STACKED_DEVICE":
		return true
	case "P4_ACQUISITION_BLOB_UNAVAILABLE":
		return true
	case "P4_ACQUISITION_BUDGET":
		return true
	case "P4_ACQUISITION_INPUT_MISMATCH":
		return true
	case "P4_APK_STAGE_1":
		return true
	case "P4_APK_INIT_DB", "P4_APK_EMPTY_DB_INVALID":
		return true
	case "P4_APK_STAGE_2":
		return true
	case "P4_APK_BASE_DATA", "P4_APK_BASE_DATA_INVALID":
		return true
	case "P4_APK_STAGE_3":
		return true
	case "P4_BLOB_DIGEST_OR_SIZE_MISMATCH":
		return true
	case "P4_CONFLICTING_REPOSITORY_KEY":
		return true
	case "P4_DEPLOYMENT_DECLARATION_INVALID":
		return true
	case "P4_DEPLOYMENT_IMAGE_CHANGED":
		return true
	case "P4_DEPLOYMENT_POLICY_INVALID":
		return true
	case "P4_DEPLOYMENT_POLICY_UNAVAILABLE":
		return true
	case "P4_DEPLOYMENT_REPOSITORY_URL_INVALID":
		return true
	case "P4_DUPLICATE_INDEX":
		return true
	case "P4_DUPLICATE_INDEX_FIELD":
		return true
	case "P4_DUPLICATE_INDEX_RECORD":
		return true
	case "P4_DUPLICATE_OR_EMPTY_INSTALLED_FIELD":
		return true
	case "P4_DUPLICATE_PACKAGE_FIELD":
		return true
	case "P4_DUPLICATE_PKGINFO":
		return true
	case "P4_EMPTY_INDEX":
		return true
	case "P4_FOREIGN_OR_NESTED_WORKSPACE_MOUNT":
		return true
	case "P4_INCOMPLETE_VERIFIED_PACKAGE_SET":
		return true
	case "P4_INDEX_TRAILING_MEMBER":
		return true
	case "P4_INSTALLED_DATABASE_BUDGET":
		return true
	case "P4_INSTALLED_PACKAGE_SET_INCOMPLETE":
		return true
	case "P4_INSTALLED_PACKAGE_SET_MISMATCH":
		return true
	case "P4_INSTALL_AUTHORITY_LOST":
		return true
	case "P4_INSTALL_AUTHORITY_REQUIRED":
		return true
	case "P4_INSTALL_CANCELLED":
		return true
	case "P4_INSTALL_DEADLINE_EXCEEDED":
		return true
	case "P4_INSTALL_DEADLINE_REQUIRED":
		return true
	case "P4_INSTALL_DECLARATION_DENIED":
		return true
	case "P4_INSTALL_INPUT_BOUND":
		return true
	case "P4_INSTALL_INPUT_DIGEST":
		return true
	case "P4_INSTALL_INPUT_EXTRA":
		return true
	case "P4_INSTALL_INPUT_INVALID":
		return true
	case "P4_INSTALL_INPUT_MISSING":
		return true
	case "P4_INSTALL_INPUT_UNEXPECTED":
		return true
	case "P4_INSTALL_INPUT_VERIFY":
		return true
	case "NATIVE_DIRECT_BIND":
		return true
	case "NATIVE_DIRECT_BIND_FLAGS":
		return true
	case "NATIVE_DIRECT_CAPABILITY":
		return true
	case "NATIVE_DIRECT_CAP_DROP":
		return true
	case "NATIVE_DIRECT_CAP_POLICY":
		return true
	case "NATIVE_DIRECT_CGROUP_FD_IDENTITY":
		return true
	case "NATIVE_DIRECT_CGROUP_IDENTITY":
		return true
	case "NATIVE_DIRECT_CGROUP_MEMBERSHIP":
		return true
	case "NATIVE_DIRECT_CGROUP_RECOVERY_REQUIRED":
		return true
	case "NATIVE_DIRECT_CGROUP_REQUIRED":
		return true
	case "NATIVE_DIRECT_CHILD_COUNT":
		return true
	case "NATIVE_DIRECT_CHILD_IDENTITY":
		return true
	case "NATIVE_DIRECT_CHILD_MISSING":
		return true
	case "NATIVE_DIRECT_CHILD_PID":
		return true
	case "NATIVE_DIRECT_CLONE":
		return true
	case "NATIVE_DIRECT_CREDENTIALS":
		return true
	case "NATIVE_DIRECT_CREDENTIALS_AMBIGUOUS":
		return true
	case "NATIVE_DIRECT_DEADLINE_REQUIRED":
		return true
	case "NATIVE_DIRECT_DEV":
		return true
	case "NATIVE_DIRECT_DEVICE_ABI":
		return true
	case "NATIVE_DIRECT_DEVICE_ATTACH":
		return true
	case "NATIVE_DIRECT_DEVICE_BIND":
		return true
	case "NATIVE_DIRECT_DEVICE_CGROUP":
		return true
	case "NATIVE_DIRECT_DEVICE_IDENTITY":
		return true
	case "NATIVE_DIRECT_DEVICE_INFO":
		return true
	case "NATIVE_DIRECT_DEVICE_LOAD":
		return true
	case "NATIVE_DIRECT_DEVICE_VERIFY":
		return true
	case "NATIVE_DIRECT_ENV_OVERRIDE":
		return true
	case "NATIVE_DIRECT_NWC_ABI", "NATIVE_DIRECT_NWC_LOADER", "NATIVE_DIRECT_NWC_CONTROL":
		return true
	case "NATIVE_DIRECT_GRAPHICS_PREFLIGHT":
		return true
	case "NATIVE_DIRECT_EXEC_IDENTITY":
		return true
	case "NATIVE_DIRECT_EXIT_REPORT_INVALID":
		return true
	case "NATIVE_DIRECT_EXIT_REPORT_MISMATCH":
		return true
	case "NATIVE_DIRECT_EXIT_REPORT_MISSING":
		return true
	case "NATIVE_DIRECT_EXIT_UNVERIFIED":
		return true
	case "NATIVE_DIRECT_FREEZE_EVIDENCE":
		return true
	case "NATIVE_DIRECT_INIT_ARGUMENT":
		return true
	case "NATIVE_DIRECT_INIT_BOUND":
		return true
	case "NATIVE_DIRECT_INIT_IDENTITY":
		return true
	case "NATIVE_DIRECT_INIT_POLICY":
		return true
	case "NATIVE_DIRECT_INIT_SPEC":
		return true
	case "NATIVE_DIRECT_LIMITS_INVALID":
		return true
	case "NATIVE_DIRECT_LIMIT_WRITE":
		return true
	case "NATIVE_DIRECT_MANAGER_IDENTITY":
		return true
	case "NATIVE_DIRECT_MAPPED_IDENTITY":
		return true
	case "NATIVE_DIRECT_MAPPING":
		return true
	case "NATIVE_DIRECT_MOUNT_PATH":
		return true
	case "NATIVE_DIRECT_MOUNT_TARGET":
		return true
	case "NATIVE_DIRECT_MOUNT_TYPE":
		return true
	case "NATIVE_DIRECT_OLD_ROOT":
		return true
	case "NATIVE_DIRECT_PID_IDENTITY":
		return true
	case "NATIVE_DIRECT_PID_INVALID":
		return true
	case "NATIVE_DIRECT_PIVOT":
		return true
	case "NATIVE_DIRECT_PROC":
		return true
	case "NATIVE_DIRECT_PROCESS_REQUIRED":
		return true
	case "NATIVE_DIRECT_PROFILE_BINDING":
		return true
	case "NATIVE_DIRECT_PROFILE_IDENTITY":
		return true
	case "NATIVE_DIRECT_PROPAGATION":
		return true
	case "NATIVE_DIRECT_READY_CODE":
		return true
	case "NATIVE_DIRECT_RELAY_CONTROL_LOST":
		return true
	case "NATIVE_DIRECT_RELAY_EXITED":
		return true
	case "NATIVE_DIRECT_RELAY_MESSAGE":
		return true
	case "NATIVE_DIRECT_RELAY_SEND":
		return true
	case "NATIVE_DIRECT_RELAY_STATE":
		return true
	case "NATIVE_DIRECT_ROOT_BIND":
		return true
	case "NATIVE_DIRECT_ROOT_BINDING":
		return true
	case "NATIVE_DIRECT_ROOT_FLAGS":
		return true
	case "NATIVE_DIRECT_ROOT_INVALID":
		return true
	case "NATIVE_DIRECT_ROOT_TARGET", "NATIVE_DIRECT_ROOT_TARGET_PROC", "NATIVE_DIRECT_ROOT_TARGET_DEV", "NATIVE_DIRECT_ROOT_TARGET_TMP", "NATIVE_DIRECT_ROOT_TARGET_SYS", "NATIVE_DIRECT_ROOT_NOT_TRAVERSABLE":
		return true
	case "NATIVE_DIRECT_SECCOMP":
		return true
	case "NATIVE_DIRECT_SECCOMP_ACTION":
		return true
	case "NATIVE_DIRECT_SECCOMP_ARGUMENT":
		return true
	case "NATIVE_DIRECT_SECCOMP_COMPARISON":
		return true
	case "NATIVE_DIRECT_SECCOMP_DEFAULT":
		return true
	case "NATIVE_DIRECT_SECCOMP_ERRNO":
		return true
	case "NATIVE_DIRECT_SECCOMP_JUMP":
		return true
	case "NATIVE_DIRECT_SECCOMP_MASK":
		return true
	case "NATIVE_DIRECT_SECCOMP_PROGRAM":
		return true
	case "NATIVE_DIRECT_SECCOMP_RULE":
		return true
	case "NATIVE_DIRECT_SECCOMP_SIZE":
		return true
	case "NATIVE_DIRECT_SECCOMP_TSYNC":
		return true
	case "NATIVE_DIRECT_SESSION_INVALID":
		return true
	case "NATIVE_DIRECT_SESSION_REQUIRED":
		return true
	case "NATIVE_DIRECT_START_NOT_AUTHORIZED":
		return true
	case "NATIVE_DIRECT_START_STATE":
		return true
	case "NATIVE_DIRECT_SUPERVISOR_EXITED":
		return true
	case "NATIVE_DIRECT_SUPERVISOR_IDENTITY":
		return true
	case "NATIVE_DIRECT_SYS":
		return true
	case "NATIVE_DIRECT_TMP":
		return true
	case "NATIVE_DIRECT_USER_CLONE":
		return true
	case "NATIVE_DIRECT_WORKER_SPEC", "NATIVE_DIRECT_WORKER_CAP_POLICY":
		return true
	case "P4_APK_OCI_PROBE_CONTROL_FORBIDDEN":
		return true
	case "P4_APK_OCI_PROBE_MANAGER_REQUIRED":
		return true
	case "P4_APK_OCI_PROBE_OUTPUT_INVALID":
		return true
	case "P4_APK_OCI_PROBE_OUTPUT_OWNER":
		return true
	case "P4_APK_OCI_PROBE_RECOVERY_REQUIRED":
		return true
	case "P4_APK_OCI_PROBE_WORKER_REMAINS":
		return true
	case "P4_INSTALL_INTERNAL_FAILED":
		return true
	case "P4_INSTALL_MANIFEST_RESOLUTION_MISMATCH":
		return true
	case "P4_INSTALL_POLICY_CHANGED":
		return true
	case "P4_INSTALL_POLICY_IDENTITY_MISMATCH":
		return true
	case "P4_INSTALL_PROGRESS_DENIED":
		return true
	case "P4_INSTALL_PUBLICATION_UNVERIFIED":
		return true
	case "P4_INSTALL_PUBLISH":
		return true
	case "P4_INSTALL_RECEIPT_INVALID":
		return true
	case "P4_INSTALL_RECOVERY_REQUIRED":
		return true
	case "P4_INSTALL_REQUEST_BOUND":
		return true
	case "P4_INSTALL_REQUEST_INVALID":
		return true
	case "P4_INSTALL_RESPONSE_BOUND":
		return true
	case "P4_INSTALL_RESPONSE_INVALID":
		return true
	case "P4_INSTALL_ROOT_VERIFY":
		return true
	case "P4_INSTALL_SOURCE_MISMATCH":
		return true
	case "P4_INSTALL_TRANSPORT_FAILED":
		return true
	case "P4_INSTALL_TRANSPORT_UNAVAILABLE":
		return true
	case "P4_INSTALL_UNVERIFIED":
		return true
	case "P4_INSTALL_WORKSPACE":
		return true
	case "P4_INVALID_BLOB":
		return true
	case "P4_INVALID_BLOB_BOUND":
		return true
	case "P4_INVALID_BLOB_DIGEST":
		return true
	case "P4_INVALID_CONTROLLER_INSTALL":
		return true
	case "P4_INVALID_GZIP_MEMBER":
		return true
	case "P4_INVALID_INDEX_ENTRY":
		return true
	case "P4_INVALID_INDEX_LINE":
		return true
	case "P4_INVALID_INDEX_RECORD":
		return true
	case "P4_INVALID_INSTALLED_RECORD":
		return true
	case "P4_INVALID_INSTALLED_VALIDATION":
		return true
	case "P4_INVALID_METADATA_ENTRY":
		return true
	case "P4_INVALID_RESOLUTION":
		return true
	case "P4_INVALID_RESOLVED_INSTALL":
		return true
	case "P4_INVALID_RSA_KEY":
		return true
	case "P4_INVALID_SELECTION_INPUT":
		return true
	case "P4_INVALID_SIGNATURE_ENTRY":
		return true
	case "P4_INVALID_STAGE_JOB":
		return true
	case "P4_INVALID_WORKSPACE_BUDGET":
		return true
	case "P4_INVALID_WORKSPACE_PATH":
		return true
	case "P4_MANAGER_UNAVAILABLE":
		return true
	case "P4_METADATA_ENTRY_LIMIT":
		return true
	case "P4_METADATA_LIMIT":
		return true
	case "P4_PACKAGE_DATA_DIGEST":
		return true
	case "P4_PACKAGE_DATA_MISSING":
		return true
	case "P4_PACKAGE_IDENTITY_MISMATCH":
		return true
	case "P4_PACKAGE_NOT_IN_SIGNED_INDEX":
		return true
	case "P4_PACKAGE_INDEX_RECORD_MISSING", "P4_PACKAGE_INDEX_CHECKSUM_MISMATCH", "P4_PACKAGE_INDEX_SIZE_MISMATCH":
		return true
	case "P4_PINNED_INPUT_UNAVAILABLE":
		return true
	case "P4_PUBLICATION_BUDGET_MISMATCH":
		return true
	case "P4_RELEASE_REPOSITORY_TRUST_UNAVAILABLE":
		return true
	case "P4_REPOSITORY_AUTHORITY_MISMATCH":
		return true
	case "P4_REPOSITORY_BASE_INVALID":
		return true
	case "P4_REPOSITORY_KEY_NOT_APPROVED":
		return true
	case "P4_REPOSITORY_NOT_APPROVED":
		return true
	case "P4_RESOLUTION_AUTHORITY_MISMATCH":
		return true
	case "P4_RESOLUTION_DEADLINE_REQUIRED":
		return true
	case "P4_RESOLUTION_IDENTITY_MISMATCH":
		return true
	case "P4_RESOLUTION_INDEX_VERIFY":
		return true
	case "P4_RESOLUTION_INPUT_INVALID":
		return true
	case "P4_RESOLUTION_MANAGER_UNAVAILABLE":
		return true
	case "P4_RESOLUTION_RECOVERY_REQUIRED":
		return true
	case "P4_RESOLUTION_REVISION_ALREADY_SET":
		return true
	case "P4_RESOLUTION_REVISION_INVALID":
		return true
	case "P4_RESOLUTION_SELECTION":
		return true
	case "P4_RESOLUTION_SELECTION_INVALID":
		return true
	case "P4_RESOLUTION_WORKER":
		return true
	case "P4_RESOLUTION_WORKSPACE":
		return true
	case "P4_REVISION_EXISTS":
		return true
	case "P4_REVISION_UNVERIFIED":
		return true
	case "P4_ROOT_BUDGET_REQUIRED":
		return true
	case "P4_ROOT_BYTE_BUDGET":
		return true
	case "P4_ROOT_COPY_MISMATCH":
		return true
	case "P4_ROOT_EXTENDED_METADATA":
		return true
	case "P4_ROOT_EXTERNAL_LINK":
		return true
	case "P4_ROOT_FILE_CHANGED":
		return true
	case "P4_ROOT_FOREIGN_MOUNT":
		return true
	case "P4_ROOT_FOREIGN_OWNER":
		return true
	case "P4_ROOT_ID":
		return true
	case "P4_ROOT_INODE_BUDGET":
		return true
	case "P4_ROOT_INTEGRITY_MISMATCH":
		return true
	case "P4_ROOT_LINK_ENCODING":
		return true
	case "P4_ROOT_NOT_DIRECTORY":
		return true
	case "P4_ROOT_OWNER":
		return true
	case "P4_ROOT_PATH":
		return true
	case "P4_RUNTIME_PACKAGE_MISSING", "P4_RUNTIME_EXEC_BASH", "P4_RUNTIME_EXEC_SHELL", "P4_RUNTIME_EXEC_BUSYBOX", "P4_RUNTIME_EXEC_SWAY", "P4_RUNTIME_EXEC_WAYVNC", "P4_RUNTIME_EXEC_DBUS", "P4_RUNTIME_EXEC_LAUNCHER":
		return true
	case "P4_ROOT_PLAN_MISMATCH":
		return true
	case "P4_ROOT_PRIVILEGE_BITS":
		return true
	case "P4_ROOT_PUBLICATION_LAYOUT":
		return true
	case "P4_ROOT_PUBLICATION_METADATA":
		return true
	case "P4_ROOT_RELEASE_REQUIRED":
		return true
	case "P4_ROOT_SPECIAL_FILE":
		return true
	case "P4_ROOT_STAT":
		return true
	case "P4_ROOT_WRITABLE_OR_UNSUPPORTED_MODE":
		return true
	case "P4_SELECTION_FILE_UNSAFE":
		return true
	case "P4_SELECTION_INDEX_MISSING":
		return true
	case "P4_SELECTION_OUTPUT_INVALID":
		return true
	case "P4_SELECTION_ROOT_MISSING":
		return true
	case "P4_SELECTION_UNVERIFIED":
		return true
	case "P4_STAGE_BUDGET_EXCEEDED":
		return true
	case "P4_TRAILING_METADATA":
		return true
	case "P4_TRUSTED_MANAGER_REQUIRED":
		return true
	case "P4_UNSAFE_CACHE_OBJECT":
		return true
	case "P4_UNSAFE_INSTALLED_DATABASE":
		return true
	case "P4_UNSAFE_WORKER_INPUT":
		return true
	case "P4_UNTRUSTED_SIGNATURE":
		return true
	case "P4_VERIFY_BUDGET":
		return true
	case "P4_WORKER_BUDGET_REQUIRED":
		return true
	case "P4_WORKER_COMMAND_NOT_PREPARED":
		return true
	case "P4_WORKER_OCI_CONFIG_INVALID", "P4_WORKER_DIAG_MOUNT_SETNS_EINVAL", "P4_WORKER_DIAG_MOUNT_REMAP", "P4_WORKER_CLEANUP_DIAG_MOUNT_SETNS_EINVAL", "P4_WORKER_CLEANUP_DIAG_MOUNT_REMAP":
		return true
	case "P4_WORKER_CREATE":
		return true
	case "P4_WORKER_CREATE_UNVERIFIED":
		return true
	case "P4_WORKER_DIAG_PACKAGE_SCRIPT", "P4_WORKER_CLEANUP_DIAG_PACKAGE_SCRIPT":
		return true
	case "P4_WORKER_DIAG_XATTR", "P4_WORKER_CLEANUP_DIAG_XATTR":
		return true
	case "P4_WORKER_DIAG_DATABASE", "P4_WORKER_CLEANUP_DIAG_DATABASE":
		return true
	case "P4_WORKER_DIAG_DEPENDENCY":
		return true
	case "P4_WORKER_DIAG_EXEC":
		return true
	case "P4_WORKER_DIAG_ROOTFS":
		return true
	case "P4_WORKER_DIAG_BIND_MOUNT":
		return true
	case "P4_WORKER_DIAG_CGROUP":
		return true
	case "P4_WORKER_DIAG_PIVOT_ROOT":
		return true
	case "P4_WORKER_CLEANUP_DIAG_ROOTFS":
		return true
	case "P4_WORKER_CLEANUP_DIAG_BIND_MOUNT":
		return true
	case "P4_WORKER_CLEANUP_DIAG_CGROUP":
		return true
	case "P4_WORKER_CLEANUP_DIAG_PIVOT_ROOT":
		return true
	case "P4_WORKER_CLEANUP_DIAG_MOUNT":
		return true
	case "P4_WORKER_CLEANUP_DIAG_PERMISSION":
		return true
	case "P4_WORKER_CLEANUP_DIAG_SECCOMP":
		return true
	case "P4_WORKER_CLEANUP_DIAG_SIGNATURE":
		return true
	case "P4_WORKER_CLEANUP_DIAG_DEPENDENCY":
		return true
	case "P4_WORKER_CLEANUP_DIAG_NO_SPACE":
		return true
	case "P4_WORKER_CLEANUP_DIAG_EXEC":
		return true
	case "P4_WORKER_CLEANUP_DIAG_OTHER":
		return true
	case "P4_WORKER_DIAG_MOUNT":
		return true
	case "P4_WORKER_DIAG_NO_SPACE":
		return true
	case "P4_WORKER_DIAGNOSTIC_UNAVAILABLE":
		return true
	case "P4_INSTALL_OS_EPERM":
		return true
	case "P4_INSTALL_OS_EACCES":
		return true
	case "P4_INSTALL_OS_EBUSY":
		return true
	case "P4_INSTALL_OS_ENOSPC":
		return true
	case "P4_INSTALL_OS_ENOENT":
		return true
	case "P4_INSTALL_OS_EINVAL":
		return true
	case "P4_INSTALL_OS_EIO":
		return true
	case "P4_WORKER_EXIT_SIGSYS":
		return true
	case "P4_WORKER_OOM_KILL", "P4_WORKER_RESOURCE_EVIDENCE_UNAVAILABLE", "P4_APK_INSTALLED_SIZE_MISSING", "P4_WORKSPACE_SIGNED_SIZE_BUDGET", "P4_WORKSPACE_DISK_QUOTA_UNAVAILABLE", "P4_WORKSPACE_DISK_QUOTA_MISMATCH", "P4_WORKSPACE_DISK_SPACE", "P4_WORKSPACE_DISK_INTENT", "P4_WORKSPACE_DISK_IDENTITY", "P4_WORKSPACE_DISK_PROJECT_IN_USE", "P4_WORKSPACE_DISK_ENFORCEMENT", "P4_WORKSPACE_LOOP_UNAVAILABLE", "P4_WORKSPACE_LOOP_IDENTITY", "P4_WORKSPACE_LOOP_INTENT", "P4_WORKSPACE_LOOP_CAPACITY", "P4_WORKSPACE_LOOP_FORMAT", "P4_WORKSPACE_LOOP_MOUNT", "P4_WORKSPACE_LOOP_NODE", "P4_WORKSPACE_LOOP_CONTROL", "P4_WORKSPACE_LOOP_CONFIGURE":
		return true
	case "P4_WORKER_EXIT_SIGNALLED":
		return true
	case "P4_WORKER_EXIT_NONZERO":
		return true
	case "P4_WORKER_DIAG_OTHER":
		return true
	case "P4_WORKER_DIAG_PERMISSION":
		return true
	case "P4_WORKER_DIAG_SECCOMP":
		return true
	case "P4_WORKER_DIAG_SIGNATURE":
		return true
	case "P4_WORKER_EXIT":
		return true
	case "P4_WORKER_FOREIGN_STATE":
		return true
	case "P4_WORKER_MANAGER_NOT_PID1":
		return true
	case "P4_WORKER_NOT_MANAGER_CHILD":
		return true
	case "P4_WORKER_PID_MISMATCH":
		return true
	case "P4_WORKER_RECOVERY_REQUIRED":
		return true
	case "P4_WORKER_RESOURCE_EXISTS":
		return true
	case "P4_WORKER_REVISION_MISMATCH":
		return true
	case "P4_WORKER_STAGE_MISMATCH":
		return true
	case "P4_WORKER_START":
		return true
	case "P4_WORKER_STILL_POPULATED":
		return true
	case "P4_WORKER_STOP_UNVERIFIED":
		return true
	case "P4_WORKER_UNKNOWN_STATE":
		return true
	case "P4_WORKER_UNSAFE_KEY_TARGET":
		return true
	case "P4_WORKSPACE_ALREADY_MOUNTED":
		return true
	case "P4_WORKSPACE_CAPACITY_MISMATCH":
		return true
	case "P4_WORKSPACE_FOREIGN_PARENT":
		return true
	case "P4_WORKSPACE_MANAGED_VOLUME_REQUIRED":
		return true
	case "P4_WORKSPACE_MOUNT":
		return true
	case "P4_WORKSPACE_MOUNT_FLAGS":
		return true
	case "P4_WORKSPACE_MOUNT_IDENTITY":
		return true
	case "P4_WORKSPACE_MOUNT_MISSING":
		return true
	case "P4_WORKSPACE_NOT_EMPTY":
		return true
	case "P4_WORKSPACE_NOT_VERIFIED_STAGE":
		return true
	case "P4_WORKSPACE_OWNER_MISMATCH":
		return true
	case "P4_WORKSPACE_PARENT_PROPAGATION":
		return true
	case "P4_WORKSPACE_PROPAGATION":
		return true
	case "P4_WORKSPACE_RECOVERY_REQUIRED":
		return true
	case "P4_WORKSPACE_RELEASE_UNVERIFIED":
		return true
	case "P5_BOOT_ID_REQUIRED":
		return true
	case "P5_BUNDLE_CLEANUP_UNVERIFIED":
		return true
	case "P5_BUNDLE_IDENTITY_MISMATCH":
		return true
	case "P5_BUNDLE_INTENT_MISMATCH":
		return true
	case "P5_BUNDLE_UNEXPECTED_ENTRY":
		return true
	case "P5_CGROUP_FREEZE_UNVERIFIED":
		return true
	case "P5_CGROUP_OWNER":
		return true
	case "P5_CREATED_OVERLAY_UNVERIFIED":
		return true
	case "P5_CREATED_STATE_UNVERIFIED":
		return true
	case "P5_DIRECTORY_NOT_MANAGER_OWNED":
		return true
	case "P5_FOREIGN_SESSION_MOUNT":
		return true
	case "P5_INTERRUPTED_LOCAL_CONSTRUCTION":
		return true
	case "P5_INVALID_BINDING":
		return true
	case "P5_INVALID_SESSION_RECORD":
		return true
	case "P5_MANAGER_CLOSING":
		return true
	case "P5_MOUNT_WITHOUT_BUNDLE":
		return true
	case "P5_PEER_IDENTITY_UNVERIFIED":
		return true
	case "P5_PRESTART_STATE_UNVERIFIED":
		return true
	case "P5_PROCESS_ABSENCE_UNVERIFIED":
		return true
	case "P5_PROCESS_EXIT_UNVERIFIED":
		return true
	case "P5_PROC_START_INVALID":
		return true
	case "P5_PROC_STAT_INVALID":
		return true
	case "P5_RECOVERY_REQUIRED":
		return true
	case "P5_RESOURCE_EVIDENCE_UNAVAILABLE":
		return true
	case "P5_ROOTFS_NOT_EMPTY":
		return true
	case "P5_RUNC_PID_MISMATCH":
		return true
	case "P5_RUNTIME_OWNERSHIP_UNVERIFIED":
		return true
	case "P5_RUNTIME_PAUSE_UNVERIFIED":
		return true
	case "P5_SESSION_AUTHORIZATION_REQUIRED":
		return true
	case "P5_SESSION_BINDING_IMMUTABLE":
		return true
	case "P5_SESSION_BINDING_MISMATCH":
		return true
	case "P5_SESSION_BUNDLE_EXISTS":
		return true
	case "P5_SESSION_CGROUP_IDENTITY":
		return true
	case "P5_SESSION_DEADLINE_REQUIRED":
		return true
	case "P5_SESSION_EPOCH_NOT_REPLACED":
		return true
	case "P5_SESSION_ID_ALREADY_USED":
		return true
	case "P5_SESSION_INTENT_REQUIRED":
		return true
	case "P5_SESSION_JOURNAL_BLOCKED":
		return true
	case "P5_SESSION_MOUNT_FLAGS":
		return true
	case "P5_SESSION_MOUNT_IDENTITY":
		return true
	case "P5_SESSION_MOUNT_PROPAGATION":
		return true
	case "P5_SESSION_NAMESPACE_CONFLICT":
		return true
	case "P5_SESSION_NAMESPACE_IDENTITY":
		return true
	case "P5_SESSION_NOT_AUTHORIZED":
		return true
	case "P5_SESSION_OVERLAY_PATHS":
		return true
	case "P5_SESSION_PAUSE_BINDING_UNAVAILABLE":
		return true
	case "P5_SESSION_PAUSE_STATE_UNVERIFIED":
		return true
	case "P5_SESSION_PAUSE_UNAVAILABLE":
		return true
	case "P5_SESSION_PID_IDENTITY":
		return true
	case "P5_SESSION_RECORD_EXISTS":
		return true
	case "P5_SESSION_RECORD_NAME":
		return true
	case "P5_SESSION_RECORD_TOO_LARGE":
		return true
	case "P5_SESSION_RECOVERY":
		return true
	case "P5_SESSION_RECOVERY_REQUIRED":
		return true
	case "P5_SESSION_STOP_BUDGET_REQUIRED":
		return true
	case "P5_SESSION_UNMOUNT_UNVERIFIED":
		return true
	case "P5_STOPPED_PID_PRESENT":
		return true
	case "P5_STOP_UNVERIFIED":
		return true
	case "P5_TERMINAL_MOUNT_PRESENT":
		return true
	case "P5_TRUSTED_SESSION_MANAGER_REQUIRED":
		return true
	case "P5_UNEXPECTED_CHILD":
		return true
	case "P5_UNKNOWN_RUNC_STATE":
		return true
	case "P5_UNOWNED_SESSION_BUNDLE":
		return true
	case "P5_UNRECONCILED_RUNTIME_STATE":
		return true
	case "P5_UNSAFE_SESSION_RECORD":
		return true
	case "P6_APK_SOURCE_DEADLINE_REQUIRED":
		return true
	case "P6_APK_SOURCE_DIGEST_DENIED":
		return true
	case "P6_APK_SOURCE_FETCH_FAILED":
		return true
	case "P6_APK_SOURCE_NOT_AUTHORIZED":
		return true
	case "P6_APK_SOURCE_PEER_DENIED":
		return true
	case "P6_APK_SOURCE_REQUEST_FAILED":
		return true
	case "P6_APK_SOURCE_RESPONSE_DENIED":
		return true
	case "P6_APK_SOURCE_TARGET_DENIED":
		return true
	case "P6_APK_SOURCE_TRANSPORT_DENIED":
		return true
	case "P6_GATEWAY_ACK_FAILED":
		return true
	case "P6_GATEWAY_ACTIVATION_CANCELLED":
		return true
	case "P6_GATEWAY_AUTHORITY_LOST":
		return true
	case "P6_GATEWAY_AUTHORITY_REQUIRED":
		return true
	case "P6_GATEWAY_BINDING_INVALID":
		return true
	case "P6_GATEWAY_CANONICAL_AUTHORITY_LOST":
		return true
	case "P6_GATEWAY_CLEANUP_UNVERIFIED":
		return true
	case "P6_GATEWAY_CONNECT_FAILED":
		return true
	case "P6_GATEWAY_CONTROL_LOST":
		return true
	case "P6_GATEWAY_CONTROL_SOCKET_BUSY":
		return true
	case "P6_GATEWAY_CONTROL_SOCKET_UNSAFE":
		return true
	case "P6_GATEWAY_DIRECTORY_INVALID":
		return true
	case "P6_GATEWAY_DIRECTORY_OWNER":
		return true
	case "P6_GATEWAY_DNS_SCOPE_DENIED":
		return true
	case "P6_GATEWAY_GUARD_OR_SOCKET_LOST":
		return true
	case "P6_GATEWAY_GUARD_UNAVAILABLE":
		return true
	case "P6_GATEWAY_IDENTITY_CHANGED":
		return true
	case "P6_GATEWAY_INSTALL_INVALID":
		return true
	case "P6_GATEWAY_INVENTORY_INVALID":
		return true
	case "P6_GATEWAY_LEASE_LOST":
		return true
	case "P6_GATEWAY_LINUX_REQUIRED":
		return true
	case "P6_GATEWAY_LISTENER_LOST":
		return true
	case "P6_GATEWAY_PEER_INVALID":
		return true
	case "P6_GATEWAY_POLICY_UNAVAILABLE":
		return true
	case "P6_GATEWAY_PROCESS_CREDENTIALS_UNVERIFIED":
		return true
	case "P6_GATEWAY_READER_MOUNT_CHANGED":
		return true
	case "P6_GATEWAY_READER_MOUNT_INVALID":
		return true
	case "P6_GATEWAY_RELAY_LOST":
		return true
	case "P6_GATEWAY_RELAY_UNVERIFIED":
		return true
	case "P6_GATEWAY_REPOSITORY_INVALID":
		return true
	case "P6_GATEWAY_RUNTIME_IDENTITY_LOST":
		return true
	case "P6_GATEWAY_RUNTIME_IDENTITY_UNVERIFIED":
		return true
	case "P6_GATEWAY_RUNTIME_MAPPING_UNVERIFIED":
		return true
	case "P6_GATEWAY_RUNTIME_NOT_RUNNING":
		return true
	case "P6_GATEWAY_RUNTIME_OWNER_MISMATCH":
		return true
	case "P6_GATEWAY_RUNTIME_UNAVAILABLE":
		return true
	case "P6_GATEWAY_SCOPE_CHECKPOINT":
		return true
	case "P6_GATEWAY_SCOPE_DENIED":
		return true
	case "P6_GATEWAY_SCOPE_ENDED":
		return true
	case "P6_GATEWAY_SCOPE_FRAME_INVALID":
		return true
	case "P6_GATEWAY_SCOPE_INVALID":
		return true
	case "P6_GATEWAY_SCOPE_TRAILING_DATA":
		return true
	case "P6_GATEWAY_SESSION_AUTHORITY_REQUIRED":
		return true
	case "P6_GATEWAY_SESSION_INVALID":
		return true
	case "P6_GATEWAY_SOCKET_ALREADY_PRESENT":
		return true
	case "P6_GATEWAY_SOCKET_ATTACHMENT_SOURCE_UNVERIFIED":
		return true
	case "P6_GATEWAY_SOCKET_BINDING_INVALID":
		return true
	case "P6_GATEWAY_SOCKET_CHANGED":
		return true
	case "P6_GATEWAY_SOCKET_DIRECTORY_INVALID":
		return true
	case "P6_GATEWAY_SOCKET_IDENTITY_INVALID":
		return true
	case "P6_GATEWAY_SOCKET_IDENTITY_LOST":
		return true
	case "P6_GATEWAY_SOCKET_INVALID":
		return true
	case "P6_GATEWAY_SOCKET_OWNER":
		return true
	case "P6_GATEWAY_SOCKET_UNAVAILABLE":
		return true
	case "P6_GATEWAY_TARGET_OR_SCOPE_DENIED":
		return true
	case "P6_GATEWAY_UNAVAILABLE":
		return true
	case "P6_NETWORK_ACTIVE_TUNNEL":
		return true
	case "P6_NETWORK_DEFAULT_ROUTE_INVALID":
		return true
	case "P6_NETWORK_DEFAULT_ROUTE_MISSING":
		return true
	case "P6_NETWORK_EVIDENCE_UNAVAILABLE":
		return true
	case "P6_NETWORK_FORWARDING_IPV4_UNREADABLE", "P6_NETWORK_FORWARDING_IPV6_UNREADABLE", "P6_NETWORK_FORWARDING_IPV4_ENABLED", "P6_NETWORK_FORWARDING_IPV6_ENABLED", "P6_NETWORK_FORWARDING_IPV4_INVALID", "P6_NETWORK_FORWARDING_IPV6_INVALID":
		return true
	case "NATIVE_DIRECT_INIT_FAILED", "NATIVE_DIRECT_NETWORK_SYSCTL_IDENTITY", "NATIVE_DIRECT_NETWORK_SYSCTL_MAPPING", "NATIVE_DIRECT_NETWORK_SYSCTL_FILESYSTEM", "NATIVE_DIRECT_NETWORK_SYSCTL_HANDLE", "NATIVE_DIRECT_NETWORK_USERNS", "NATIVE_DIRECT_NETWORK_NETNS", "NATIVE_DIRECT_NETWORK_NETNS_OWNER", "NATIVE_DIRECT_NETWORK_FORWARDING_IPV4_READ", "NATIVE_DIRECT_NETWORK_FORWARDING_IPV4_WRITE", "NATIVE_DIRECT_NETWORK_FORWARDING_IPV4_INVALID", "NATIVE_DIRECT_NETWORK_FORWARDING_IPV4_READBACK", "NATIVE_DIRECT_NETWORK_FORWARDING_IPV6_READ", "NATIVE_DIRECT_NETWORK_FORWARDING_IPV6_WRITE", "NATIVE_DIRECT_NETWORK_FORWARDING_IPV6_INVALID", "NATIVE_DIRECT_NETWORK_FORWARDING_IPV6_READBACK":
		return true
	case "P6_NETWORK_FORWARDING_UNVERIFIED":
		return true
	case "P6_NETWORK_INTERFACE_EVIDENCE_INVALID":
		return true
	case "P6_NETWORK_LOOPBACK_UNVERIFIED":
		return true
	case "P6_NETWORK_NAMESPACE_CHANGED":
		return true
	case "P6_NETWORK_NAMESPACE_COMMAND":
		return true
	case "P6_NETWORK_NAMESPACE_OWNER":
		return true
	case "P6_NETWORK_NAMESPACE_SHARED":
		return true
	case "P6_NETWORK_NONLOOPBACK_ADDRESS":
		return true
	case "P6_NETWORK_NONLOOPBACK_ROUTE":
		return true
	case "P6_NETWORK_PID_INVALID":
		return true
	case "P6_NETWORK_ROUTED_GATEWAY":
		return true
	case "P6_NETWORK_ROUTE_EVIDENCE_INVALID":
		return true
	case "P6_NETWORK_ROUTE_SOURCE":
		return true
	case "P6_NETWORK_ROUTE_TYPE":
		return true
	case "P6_NETWORK_RULES_CHAIN":
		return true
	case "P6_NETWORK_RULES_CHANGED":
		return true
	case "P6_NETWORK_RULES_COUNT":
		return true
	case "P6_NETWORK_RULES_EXIST":
		return true
	case "P6_NETWORK_RULES_INVALID":
		return true
	case "P6_NETWORK_RULES_MISSING":
		return true
	case "P6_NETWORK_RULES_PROOF_MISSING":
		return true
	case "P6_NETWORK_RULES_RULE":
		return true
	case "P6_NETWORK_RULES_TABLE":
		return true
	case "P6_NETWORK_RULES_UNEXPECTED":
		return true
	case "P6_NETWORK_UNEXPECTED_INTERFACE":
		return true
	case "P7_COMPOSITOR_DIRECTORY_BOUND":
		return true
	case "P7_COMPOSITOR_OUTPUT_INVALID":
		return true
	case "P7_COMPOSITOR_OUTPUT_UNAVAILABLE":
		return true
	case "P7_COMPOSITOR_REPLY_BOUND":
		return true
	case "P7_COMPOSITOR_REPLY_INVALID":
		return true
	case "P7_COMPOSITOR_REQUEST_FAILED":
		return true
	case "P7_COMPOSITOR_REQUEST_INVALID":
		return true
	case "P7_COMPOSITOR_RESIZE_REJECTED":
		return true
	case "P7_COMPOSITOR_SOCKET_AMBIGUOUS":
		return true
	case "P7_COMPOSITOR_SOCKET_UNAVAILABLE":
		return true
	case "P7_DISPLAY_SIZE_INVALID":
		return true
	case "P7_DISPLAY_SIZE_UNVERIFIED":
		return true
	case "P7_GRAPHICS_ALREADY_ATTACHED":
		return true
	case "P7_GRAPHICS_BINDING_UNAVAILABLE":
		return true
	case "P7_GRAPHICS_BUNDLE_IDENTITY":
		return true
	case "P7_GRAPHICS_BUNDLE_UNEXPECTED":
		return true
	case "P7_GRAPHICS_DIRECTORY_IDENTITY":
		return true
	case "P7_GRAPHICS_NOT_READY":
		return true
	case "P7_GRAPHICS_PEER_CGROUP":
		return true
	case "P7_GRAPHICS_PEER_IDENTITY":
		return true
	case "P7_GRAPHICS_PEER_NAMESPACE":
		return true
	case "P7_GRAPHICS_PROCESS_CHANGED":
		return true
	case "P7_GRAPHICS_PROCESS_UNVERIFIED":
		return true
	case "P7_GRAPHICS_SESSION_UNAVAILABLE":
		return true
	case "P7_GRAPHICS_SOCKET_IDENTITY":
		return true
	case "P7_GRAPHICS_SOCKET_NAME":
		return true
	case "P7_GRAPHICS_TRANSPORT":
		return true
	case "P7_MANAGER_CLOSING":
		return true
	case "P7_RFB_FRAME_UNVERIFIED":
		return true
	case "P7_TRUSTED_MANAGER_REQUIRED":
		return true
	case "P8_CANONICAL_APK_REVISION_REQUIRED":
		return true
	case "P8_CANONICAL_BINDING_CHANGED":
		return true
	case "P8_CANONICAL_BINDING_REQUIRED":
		return true
	case "P8_CANONICAL_REVISION_MISMATCH":
		return true
	case "P8_CONTROL_CONNECT_FAILED":
		return true
	case "P8_CONTROL_DIRECTORY_IDENTITY":
		return true
	case "P8_CONTROL_DIRECTORY_UNAVAILABLE":
		return true
	case "P8_CONTROL_INVENTORY_UNVERIFIED":
		return true
	case "P8_CONTROL_MOUNT_REQUIRED":
		return true
	case "P8_CONTROL_MULTIPLE_MOUNTS":
		return true
	case "P8_CONTROL_PEER_DENIED":
		return true
	case "P8_CONTROL_PEER_INVALID":
		return true
	case "P8_CONTROL_REQUEST_BOUND":
		return true
	case "P8_CONTROL_REQUEST_FAILED":
		return true
	case "P8_CONTROL_RESPONSE_BOUND":
		return true
	case "P8_CONTROL_RESPONSE_INVALID":
		return true
	case "P8_CONTROL_RESPONSE_MISSING_OBSERVATION":
		return true
	case "P8_CONTROL_RESPONSE_UNVERIFIED":
		return true
	case "P8_CONTROL_SOCKET_CHANGED":
		return true
	case "P8_CONTROL_SOCKET_EXISTS":
		return true
	case "P8_CONTROL_SOCKET_IDENTITY":
		return true
	case "P8_CONTROL_SOCKET_UNAVAILABLE":
		return true
	case "P8_CONTROL_STREAM_TIMEOUT":
		return true
	case "P8_CONTROL_STREAM_UNVERIFIED":
		return true
	case "P8_CONTROL_TARGET_DENIED":
		return true
	case "P8_GRAPHICS_BINDING_UNAVAILABLE":
		return true
	case "P8_GRAPHICS_NOT_READY":
		return true
	case "P8_GRAPHICS_OBSERVATION_UNVERIFIED":
		return true
	case "P8_GRAPHICS_READINESS_UNVERIFIED":
		return true
	case "P8_INVALID_APK_EXECUTION_RESOLUTION":
		return true
	case "P8_INVALID_CANONICAL_SESSION":
		return true
	case "P8_INVALID_SESSION":
		return true
	case "P8_INVENTORY_BOUND":
		return true
	case "P8_MANAGER_UNAVAILABLE":
		return true
	case "P8_MAPPING_EXHAUSTED":
		return true
	case "P8_PROFILE_ALREADY_EXISTS":
		return true
	case "P8_PROFILE_BINDING_INVALID":
		return true
	case "P8_PROFILE_DATA_IDENTITY":
		return true
	case "P8_PROFILE_DATA_OWNERSHIP":
		return true
	case "P8_PROFILE_FLUSH_FAILED":
		return true
	case "P8_PROFILE_FLUSH_IDENTITY":
		return true
	case "P8_PROFILE_MAPPING_MISMATCH":
		return true
	case "P8_PROFILE_METADATA_INVALID":
		return true
	case "P8_PROFILE_NAME_INVALID":
		return true
	case "P8_PROFILE_STAGE_AUTHORITY":
		return true
	case "P8_PROFILE_STAGE_DATA_IDENTITY":
		return true
	case "P8_PROFILE_STAGE_NOT_EMPTY":
		return true
	case "P8_PROFILE_STAGE_OWNER_EXISTS":
		return true
	case "P8_PROFILE_STAGE_UNKNOWN_ENTRY":
		return true
	case "P8_PROVIDER_BINDING_INVALID":
		return true
	case "P8_PUBLISHED_REVISION_AUTHORITY_MISMATCH":
		return true
	case "P8_RUNTIME_ACTION_UNSUPPORTED":
		return true
	case "P8_RUNTIME_AUTHORITY_REQUIRED":
		return true
	case "P8_RUNTIME_AUTHORITY_UNAVAILABLE":
		return true
	case "P8_RUNTIME_CAPABILITY_UNAVAILABLE":
		return true
	case "P8_RUNTIME_CLEANUP_UNVERIFIED":
		return true
	case "P8_RUNTIME_INVENTORY_BOUND":
		return true
	case "P8_RUNTIME_INVENTORY_IDENTITY":
		return true
	case "P8_RUNTIME_OBSERVATION_BINDING":
		return true
	case "P8_RUNTIME_OBSERVATION_CHANGED":
		return true
	case "P8_RUNTIME_OBSERVATION_CONFLICT":
		return true
	case "P8_RUNTIME_OWNER_MISMATCH":
		return true
	case "P8_RUNTIME_PROCESS_UNVERIFIED":
		return true
	case "P8_RUNTIME_RECOVERY_REQUIRED":
		return true
	case "P8_RUNTIME_START_UNVERIFIED":
		return true
	case "P8_SESSION_ABSENCE_UNVERIFIED":
		return true
	case "P8_SESSION_JOURNAL_BLOCKED":
		return true
	case "P8_SESSION_OWNER_MISMATCH":
		return true
	case "P8_SESSION_OWNER_UNVERIFIED":
		return true
	case "P8_SIGNED_APK_RESOLVER_UNAVAILABLE":
		return true
	case "P8_TERMINAL_RESOURCES_PRESENT":
		return true
	case "P8_UNEXPECTED_BINDING":
		return true
	case "P8_UNKNOWN_RUNTIME_STATE":
		return true
	case "P8_UNSUPPORTED_ACTION_PAYLOAD":
		return true
	}
	return false
}
