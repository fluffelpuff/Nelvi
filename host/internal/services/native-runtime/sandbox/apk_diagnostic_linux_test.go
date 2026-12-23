package sandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestAPKDiagnosticPreservesCodesAndRejectsRawText(t *testing.T) {
	cause := errors.Join(fmt.Errorf("P4_WORKER_CREATE: %w", &os.PathError{Op: "mount", Path: "/private/secret", Err: syscall.EPERM}), errors.New("P4_WORKER_DIAG_PERMISSION"), errors.New("P4_UNRECOGNIZED_SECRET"))
	w := httptest.NewRecorder()
	writeAPKDiagnostic(w, fmt.Errorf("P4_RESOLUTION_WORKER: %w", cause))
	if w.Code != 503 || w.Header().Get("Content-Type") != "application/json" {
		t.Fatal(w.Code, w.Header())
	}
	var got struct {
		Codes []string `json:"codes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"P4_RESOLUTION_WORKER", "P4_WORKER_CREATE", "P4_WORKER_DIAG_PERMISSION", "P4_INSTALL_OS_EPERM"} {
		if !slices.Contains(got.Codes, code) {
			t.Fatalf("missing %s: %v", code, got.Codes)
		}
	}
	if strings.Contains(strings.ToLower(w.Body.String()), "secret") {
		t.Fatal("raw diagnostic escaped")
	}
}
func TestAPKWorkerDiagnosticBoundedTail(t *testing.T) {
	d, err := newAPKWorkerDiagnostic()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.write.WriteString(strings.Repeat("x", apkWorkerDiagnosticLimit*3) + " ERROR: unable to select packages: private text"); err != nil {
		t.Fatal(err)
	}
	if code := d.finish(); code != "P4_WORKER_DIAG_DEPENDENCY" {
		t.Fatal(code)
	}
	if len(d.tail) > apkWorkerDiagnosticLimit {
		t.Fatal("unbounded diagnostic")
	}
	if code := classifyAPKWorkerDiagnostic("runc: operation not permitted"); code != "P4_WORKER_DIAG_PERMISSION" {
		t.Fatal(code)
	}
}

func TestAPKWorkerOperationClassification(t *testing.T) {
	for _, c := range []struct{ raw, code string }{
		{"error mounting rootfs: operation not permitted", "ROOTFS"},
		{"error mounting /install/input to rootfs: permission denied", "BIND_MOUNT"},
		{"failed to write cgroup.subtree_control: mount error", "CGROUP"},
		{"pivot_root: operation not permitted", "PIVOT_ROOT"},
		{"ERROR: Unable to read database state: No such file or directory\nERROR: Failed to open apk database: No such file or directory", "DATABASE"},
		{"mount failed: invalid argument", "MOUNT"},
		{"(81/187) Installing libmount (2.41.6-r1)\nERROR: Failed to set xattrs on usr/bin/.apk.fd9cc421: Operation not permitted\n1 error; 621 MiB in 187 packages", "XATTR"},
		{"(81/187) Installing libmount (2.41.6-r1)\nERROR: Operation not permitted", "PERMISSION"},
		{"ERROR: pulseaudio-17.0-r5.post-install: script exited with error 1", "PACKAGE_SCRIPT"},
		{"P4_WORKER_DIAG_XATTR: probe set: operation not permitted", "XATTR"},
		{"time=\"now\" level=debug msg=\"setting up cgroup and seccomp\"\ntime=\"now\" level=error msg=\"error spawning mount remapping thread: mount source thread: join container mntns: setns: invalid argument\"", "MOUNT_SETNS_EINVAL"},
		{"level=error msg=\"mount source thread: open container mntns: operation not permitted\"", "MOUNT_REMAP"},
	} {
		if got := classifyAPKWorkerDiagnostic(c.raw); got != "P4_WORKER_DIAG_"+c.code {
			t.Fatal(got, c)
		}
		if !apkDiagnosticCode("P4_WORKER_DIAG_"+c.code) || !apkDiagnosticCode("P4_WORKER_CLEANUP_DIAG_"+c.code) {
			t.Fatal(c)
		}
	}
}

func TestAPKWorkerOCISpecEvidenceProtectedAndBounded(t *testing.T) {
	l, r := lifecycleFixture(t)
	d, clean, err := openAPKWorkerDiagnostics(l.root, r.Status.Binding.Session, "resolve")
	if err != nil {
		t.Fatal(err)
	}
	path := d.sink.Name()
	// Deliberately exceed the diagnostic budget without rejecting an otherwise
	// valid OCI spec. The local beginning/end and the original runc error survive.
	spec := []byte(`{"start":"private-begin","process":"` + strings.Repeat("x", rawDiagnosticLimit*2) + `","root":"private-end"}`)
	if err = d.recordOCIContext(spec, "test-spec-identity", "mode=0700 uid=0 gid=0"); err != nil {
		t.Fatal(err)
	}
	if _, err = d.write.WriteString("level=debug msg=\"cgroup\"\n" + strings.Repeat("z", rawDiagnosticLimit*2) + "\nlevel=error msg=\"mount source thread: join container mntns: setns: invalid argument\"\n"); err != nil {
		t.Fatal(err)
	}
	var result error = errors.New("P4_WORKER_CREATE")
	finishAPKWorkerDiagnostics(d, clean, true, nil, &result)
	if !slices.Contains(apkDiagnosticCodes(result), "P4_WORKER_DIAG_MOUNT_SETNS_EINVAL") {
		t.Fatal(result)
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) > rawDiagnosticLimit || !strings.Contains(string(raw), "private-begin") || !strings.Contains(string(raw), "private-end") || !strings.Contains(string(raw), "OCI spec middle omitted") || !strings.Contains(string(raw), "join container mntns") {
		t.Fatal("lost bounded context", err)
	}
	if err = checkRawDiagnostic(path); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(apkDiagnosticCodes(result), " "), "private") {
		t.Fatal("raw context leaked")
	}
}

func TestAPKWorkerRetainsSeparateDiagnostics(t *testing.T) {
	l, r := lifecycleFixture(t)
	id := r.Status.Binding.Session
	primary, cleanup, e := openAPKWorkerDiagnostics(l.root, id, "resolve")
	if e != nil {
		t.Fatal(e)
	}
	first := primary.sink.Name()
	second := cleanup.sink.Name()
	if _, e = primary.write.WriteString("runc create: pivot_root: /private/root"); e != nil {
		t.Fatal(e)
	}
	if _, e = cleanup.write.WriteString("runc delete: cgroup still populated"); e != nil {
		t.Fatal(e)
	}
	primary.finish()
	var failure error = errors.New("P4_WORKER_CREATE")
	finishAPKWorkerDiagnostics(primary, cleanup, true, errors.New("P4_WORKER_STILL_POPULATED"), &failure)
	for _, code := range []string{"P4_WORKER_CREATE", "P4_WORKER_DIAG_PIVOT_ROOT", "P4_WORKER_RECOVERY_REQUIRED", "P4_WORKER_CLEANUP_DIAG_CGROUP"} {
		if !slices.Contains(apkDiagnosticCodes(failure), code) {
			t.Fatal(code, failure)
		}
	}
	for path, want := range map[string]string{first: "runc create: pivot_root: /private/root", second: "runc delete: cgroup still populated"} {
		if e = checkRawDiagnostic(path); e != nil {
			t.Fatal(e)
		}
		got, e := os.ReadFile(path)
		if e != nil || string(got) != want {
			t.Fatal(string(got), e)
		}
	}
	if first == second {
		t.Fatal("mixed sinks")
	}
	next, cleanNext, e := openAPKWorkerDiagnostics(l.root, id, "resolve")
	if e != nil {
		t.Fatal(e)
	}
	if next.sink.Name() == first {
		t.Fatal("retry overwrote prior evidence")
	}
	path := next.sink.Name()
	var success error
	finishAPKWorkerDiagnostics(next, cleanNext, false, nil, &success)
	if success != nil {
		t.Fatal(success)
	}
	if _, e = os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("success log retained", e)
	}
	now := time.Now()
	old := now.Add(-8 * 24 * time.Hour)
	for _, path := range []string{first, second} {
		if e = os.Chtimes(path, old, old); e != nil {
			t.Fatal(e)
		}
	}
	if e = l.pruneRawDiagnostics(now); e != nil {
		t.Fatal(e)
	}
	for _, path := range []string{first, second} {
		if _, e = os.Stat(path); !os.IsNotExist(e) {
			t.Fatal("expired worker log retained", e)
		}
	}
}

func TestAPKWorkerPersistentBoundAndCleanupOnlyFailure(t *testing.T) {
	l, r := lifecycleFixture(t)
	primary, cleanup, e := openAPKWorkerDiagnostics(l.root, r.Status.Binding.Session, "install")
	if e != nil {
		t.Fatal(e)
	}
	path := primary.sink.Name()
	if _, e = primary.write.WriteString(strings.Repeat("x", rawDiagnosticLimit*3) + " pivot_root"); e != nil {
		t.Fatal(e)
	}
	if _, e = cleanup.write.WriteString("cgroup delete failed"); e != nil {
		t.Fatal(e)
	}
	var failure error
	finishAPKWorkerDiagnostics(primary, cleanup, false, errors.New("P4_WORKER_STILL_POPULATED"), &failure)
	if failure == nil || slices.Contains(apkDiagnosticCodes(failure), "P4_WORKER_DIAG_PIVOT_ROOT") || !slices.Contains(apkDiagnosticCodes(failure), "P4_WORKER_CLEANUP_DIAG_CGROUP") {
		t.Fatal(failure)
	}
	got, e := os.ReadFile(path)
	if e != nil || !strings.HasSuffix(string(got), " pivot_root") {
		t.Fatal("original final error lost", e)
	}
	st, e := os.Stat(path)
	if e != nil || st.Size() != rawDiagnosticLimit {
		t.Fatal(st, e)
	}
}

func TestAPKWorkerRootMountContract(t *testing.T) {
	const root = "/opt/nelvi-apk-worker"
	const good = "10 1 0:1 / / ro,relatime - overlay overlay rw\n"
	if e := checkAPKWorkerRootMount(good, root); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{
		strings.Replace(good, "ro,relatime", "rw,relatime", 1),
		strings.Replace(good, " - overlay", " master:17 - overlay", 1),
		good + "11 10 0:2 / /opt/nelvi-apk-worker/dev rw - tmpfs tmpfs rw\n",
		good + "11 10 0:2 / /opt/nelvi-apk-worker ro - ext4 /dev/foreign ro\n",
		good + "11 10 0:2 / /opt ro - ext4 /dev/foreign ro\n",
		good + good,
		"",
	} {
		if e := checkAPKWorkerRootMount(bad, root); e == nil {
			t.Fatal("accepted unsafe mount", bad)
		}
	}
}

func TestDirectAPKProbeDiagnosticCodes(t *testing.T) {
	for _, code := range []string{"NATIVE_DIRECT_WORKER_SPEC", "NATIVE_DIRECT_CAPABILITY", "NATIVE_DIRECT_BIND_FLAGS", "NATIVE_DIRECT_EXIT_REPORT_MISSING", "P4_APK_OCI_PROBE_OUTPUT_INVALID", "P4_WORKSPACE_LOOP_ROOT_CHMOD", "P4_WORKSPACE_LOOP_ROOT_CHOWN", "P4_APK_PROBE_WORKSPACE", "P4_APK_PROBE_CAPACITY"} {
		err := fmt.Errorf("%s: %w", code, &os.PathError{Op: "mount", Path: "/private/secret", Err: syscall.EPERM})
		got := APKProbeFailureCodes(err)
		if got != code+",P4_INSTALL_OS_EPERM" {
			t.Fatalf("%s: %s", code, got)
		}
	}
	if got := APKProbeFailureCodes(errors.New("NATIVE_DIRECT_UNRECOGNIZED_SECRET")); got != "P4_INSTALL_INTERNAL_FAILED" {
		t.Fatal(got)
	}
}
