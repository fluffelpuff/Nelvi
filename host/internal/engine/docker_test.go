package engine

import (
	"bytes"
	"context"
	"nelvi.host/internal/instances"
	"testing"
)

func TestDockerDesktopAliases(t *testing.T) {
	actual := "/host_mnt/Users/example/Library/Application Support/Nelvi/instances/a/runtime"
	expected := "/Users/example/Library/Application Support/Nelvi/instances/a/runtime"
	if !exactPath(actual, expected, true) {
		t.Fatal("desktop alias rejected")
	}
	if exactPath(actual, expected, false) {
		t.Fatal("untrusted alias accepted")
	}
	if exactPath("/host_mnt/Users/mallory/elsewhere", expected, true) {
		t.Fatal("foreign source accepted")
	}
}
func TestWritableOrWrongMountRejected(t *testing.T) {
	v := Container{Mounts: []Mount{{Type: "bind", Source: "/Users/allowed/runtime", Destination: "/nelvi/instance/runtime", RW: true}}}
	if checkedMount(v, "/nelvi/instance/runtime", "/Users/allowed/runtime", false) == nil {
		t.Fatal("RW accepted")
	}
	v.Mounts[0].RW = false
	if checkedMount(v, "/nelvi/instance/runtime", "/Users/other/runtime", false) == nil {
		t.Fatal("wrong source accepted")
	}
}

func TestDirectInstanceRejectedBeforeDocker(t *testing.T) {
	c := Client{Context: "outer"}
	inst := instances.Instance{ID: "testhost", Engine: "docker"}
	if _, err := c.ForInstance(context.Background(), t.TempDir(), inst); err == nil || err.Error() != "INVALID_INSTANCE_ENGINE" {
		t.Fatalf("direct mode accepted: %v", err)
	}
	inst.Engine = "dind"
	if _, err := c.Audit(context.Background(), t.TempDir(), inst, false); err == nil || err.Error() != "DIND_REQUIRES_INSTANCE_ENGINE" {
		t.Fatalf("outer context accepted: %v", err)
	}
}

func TestRuntimeTransportCannotFallBackToHost(t *testing.T) {
	for _, c := range []Client{{}, {Context: "outer"}} {
		if _, err := c.dockerArgs([]string{"ps"}, true, false); err == nil {
			t.Fatal("outer transport accepted")
		}
		if _, err := c.dockerArgs([]string{"ps"}, true, true); err == nil {
			t.Fatal("outer stream accepted")
		}
		if _, err := c.dockerArgs([]string{"inspect", "nelvi-dind-test"}, false, false); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPrivateDiagnosticWriterDrainsExcess(t *testing.T) {
	var b bytes.Buffer
	w := truncatingWriter{w: &b, remaining: 5}
	for _, s := range []string{"abc", "defg", "more"} {
		if n, err := w.Write([]byte(s)); n != len(s) || err != nil {
			t.Fatalf("n=%d err=%v", n, err)
		}
	}
	if b.String() != "abcde" {
		t.Fatalf("unexpected bounded diagnostic: %q", b.String())
	}
}

func TestInnerSeccompTransportAndEvidence(t *testing.T) {
	p := []byte(`{"defaultAction":"SCMP_ACT_ERRNO","syscalls":[{"names":["read"],"action":"SCMP_ACT_ALLOW"}]}`)
	args := append([]string{"create", "--name", "test"}, SeccompCreateArgs(p)...)
	args = append(args, "image")
	prepared, input, e := prepareSeccompInput(args, true)
	if e != nil || input != string(p) || prepared[len(prepared)-2] != "seccomp=/dev/stdin" || args[len(args)-2] == prepared[len(prepared)-2] {
		t.Fatal(prepared, e)
	}
	if _, _, e = prepareSeccompInput(args, false); e == nil {
		t.Fatal("outer transport accepted")
	}
	c := Client{Context: "outer", InnerContainer: "nelvi-dind-test"}
	argv, e := c.dockerArgs(prepared, true, input != "")
	if e != nil || argv[2] != "exec" || argv[3] != "-i" {
		t.Fatal(argv, e)
	}
	if !VerifySeccompOptions(SeccompOptions(p), p) {
		t.Fatal("exact profile rejected")
	}
	for _, bad := range [][]string{{"no-new-privileges=true"}, {"no-new-privileges=true", "seccomp=unconfined"}, {"no-new-privileges=true", "seccomp={}"}, {"no-new-privileges=true", "no-new-privileges=true"}} {
		if VerifySeccompOptions(bad, p) {
			t.Fatal("unsafe profile accepted", bad)
		}
	}
}

func TestInstallAuditScopeRequiresPreparedDinDInstance(t *testing.T) {
	c := Client{InnerContainer: "nelvi-dind-testhost"}
	inst := instances.Instance{ID: "testhost", Engine: "dind", Status: "prepared", SelectedRelease: "26.11.0.2611286"}
	scoped, e := c.ForInstallation(inst)
	if e != nil || scoped.installInstance != inst.ID || c.installInstance != "" {
		t.Fatal(scoped, e)
	}
	for _, bad := range []instances.Instance{{ID: "other", Engine: "dind", Status: "prepared", SelectedRelease: inst.SelectedRelease}, {ID: inst.ID, Engine: "docker", Status: "prepared", SelectedRelease: inst.SelectedRelease}, {ID: inst.ID, Engine: "dind", Status: "running", SelectedRelease: inst.SelectedRelease}, {ID: inst.ID, Engine: "dind", Status: "prepared", SelectedRelease: inst.SelectedRelease, ActiveRelease: &inst.SelectedRelease}} {
		if _, e = c.ForInstallation(bad); e == nil {
			t.Fatal("unsafe installation authority", bad)
		}
	}
	if _, e = (Client{}).ForInstance(context.Background(), t.TempDir(), inst); e == nil || e.Error() != "INSTANCE_NOT_RUNNING" {
		t.Fatal(e)
	}
}

func TestDockerFailureCodeDoesNotExposeRawOutput(t *testing.T) {
	if got := dockerFailureCode([]string{"run", "secret-argument"}, "secret-output\nNATIVE_PROFILE_INVENTORY_UNVERIFIED\n"); got != "RUN_NATIVE_PROFILE_INVENTORY_UNVERIFIED" {
		t.Fatal(got)
	}
	if got := dockerFailureCode([]string{"exec", "secret"}, "private URL and secret"); got != "EXEC_UNCLASSIFIED" {
		t.Fatal(got)
	}
	if got := dockerFailureCode([]string{"secret"}, "secret"); got != "OTHER_UNCLASSIFIED" {
		t.Fatal(got)
	}
}

func TestDockerFailureCodeProfileMountReason(t *testing.T) {
	if got := dockerFailureCode([]string{"run"}, "private path\nNATIVE_PRIVATE_MOUNT_PROPAGATION\n"); got != "RUN_NATIVE_PRIVATE_MOUNT_PROPAGATION" {
		t.Fatal(got)
	}
	if got := dockerFailureCode([]string{"run"}, "NATIVE_PRIVATE_MOUNT_PROPAGATION: private path"); got != "RUN_UNCLASSIFIED" {
		t.Fatal(got)
	}
}

func TestDockerFailureCodeProfileReaderStage(t *testing.T) {
	for _, code := range []string{
		"NATIVE_PROFILE_READER_AUTHORITY_INVALID", "NATIVE_PROFILE_READER_LOCK_FAILED",
		"NATIVE_PROFILE_READER_RECOVERY_FAILED", "NATIVE_PROFILE_READER_CREATE_FAILED", "NATIVE_PROFILE_READER_SOURCE_CHANGED", "NATIVE_PROFILE_READER_INSPECT_FAILED", "NATIVE_PROFILE_READER_IDENTITY_INVALID", "NATIVE_PROFILE_READER_ISOLATION_INVALID", "NATIVE_PROFILE_READER_VOLUME_INVALID",
		"NATIVE_PROFILE_READER_NAMESPACE_INVALID", "NATIVE_PROFILE_READER_PRIVATE_MOUNT_FAILED",
		"NATIVE_PROFILE_READER_INVENTORY_FAILED", "NATIVE_PROFILE_READER_CLEANUP_FAILED",
	} {
		if got := dockerFailureCode([]string{"exec"}, "private path\n"+code+"\nprivate detail"); got != "EXEC_"+code {
			t.Fatalf("stage not propagated: %s: %s", code, got)
		}
	}
	if got := dockerFailureCode([]string{"exec"}, "NATIVE_PROFILE_READER_PRIVATE_MOUNT_FAILED: private path"); got != "EXEC_UNCLASSIFIED" {
		t.Fatal(got)
	}
}
