//go:build linux

package servicecontroller

import (
	"io"
	"nelvi/internal/runtimeprovider"
	"net/http"
	"strings"
	"testing"
)

func TestNativeAPKRuntimeDiagnosticBoundary(t *testing.T) {
	for _, tc := range []struct{ body, want string }{{`{"codes":["P4_RESOLUTION_WORKSPACE","P4_WORKSPACE_PARENT_PROPAGATION"]}`, "P4_WORKSPACE_PARENT_PROPAGATION"}, {`{"codes":["P4_WORKER_CREATE","P4_WORKER_DIAG_PERMISSION"]}`, "P4_WORKER_CREATE"}, {`{"codes":["P4_FAKE_SECRET"]}`, "P4_INSTALL_RESPONSE_INVALID"}, {`{"codes":["P4_WORKER_CREATE"],"raw":"secret"}`, "P4_INSTALL_RESPONSE_INVALID"}, {strings.Repeat("x", 4097), "P4_INSTALL_RESPONSE_BOUND"}} {
		r := &http.Response{StatusCode: 503, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(tc.body))}
		got := runtimeprovider.NewNativeAPKFailure(runtimeprovider.APKResolve, readNativeAPKRuntimeFailure(r))
		if got.Code() != tc.want {
			t.Fatal(got, tc.want)
		}
	}
	r := &http.Response{StatusCode: 503, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"codes":["P4_RESOLUTION_WORKER","P4_WORKER_CREATE","P4_WORKER_DIAG_MOUNT_SETNS_EINVAL"]}`))}
	got := runtimeprovider.NewNativeAPKFailure(runtimeprovider.APKResolve, readNativeAPKRuntimeFailure(r))
	if got.Code() != "P4_WORKER_CREATE" || !strings.Contains(got.Error(), "P4_WORKER_DIAG_MOUNT_SETNS_EINVAL") {
		t.Fatal(got)
	}
}

func TestNativeSessionStartFailureCodes(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"codes":["NATIVE_DIRECT_ROOT_TARGET_SYS","NATIVE_DIRECT_ERRNO_13"]}`, "NATIVE_DIRECT_ROOT_TARGET_SYS,NATIVE_DIRECT_ERRNO_13"},
		{`{"codes":["NATIVE_RUNTIME_TIMEOUT"]}`, "NATIVE_RUNTIME_TIMEOUT"},
		{`{"codes":["NATIVE_START_PREPARATION_FAILED"]}`, "NATIVE_START_PREPARATION_FAILED"},
		{`{"codes":["NATIVE_DIRECT_ERRNO_4096"]}`, "P8_CONTROL_RESPONSE_INVALID"},
		{`{"codes":["NATIVE_DIRECT_ERRNO_013"]}`, "P8_CONTROL_RESPONSE_INVALID"},
		{`{"codes":["/private/root/sys"]}`, "P8_CONTROL_RESPONSE_INVALID"},
		{`{"codes":["NATIVE_DIRECT_ROOT_TARGET_SYS","NATIVE_DIRECT_ROOT_TARGET_SYS"]}`, "P8_CONTROL_RESPONSE_INVALID"},
		{`{"codes":["NATIVE_DIRECT_ROOT_TARGET_SYS"],"raw":"secret"}`, "P8_CONTROL_RESPONSE_INVALID"},
	} {
		r := &http.Response{StatusCode: 503, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(tc.body))}
		if err := readNativeSessionStartFailure(r); err == nil || err.Error() != tc.want {
			t.Fatalf("%s: %v", tc.body, err)
		}
	}
}
