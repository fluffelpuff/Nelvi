package servicecontroller

import (
	"context"
	"strings"
	"testing"
	"time"

	"nelvi/internal/runtimeprovider"
)

func TestNativeStartupWaitsForVerifiedApplicationAndRFB(t *testing.T) {
	c, f := installedTestController(t)
	ctx := context.Background()
	s := installedTestSession()
	out, err := c.NativeFixtureCreate(ctx, s)
	if err != nil || out.State != runtimeprovider.SessionStarting {
		t.Fatalf("create: %+v %v", out, err)
	}
	req := runtimeprovider.ActionRequest{Action: runtimeprovider.NativeStartupStatusAction, NativeSession: &s}
	for _, phase := range []string{"graphics", "egress", "application"} {
		f.startupPhase = phase
		for i := 0; i < 20; i++ {
			out, err = c.NativeFixtureAction(ctx, s.ID, req)
			if err != nil || out.State != runtimeprovider.SessionStarting || out.Attachment["startupPhase"] != phase {
				t.Fatalf("phase %s: %+v %v", phase, out, err)
			}
		}
	}
	wrong := s
	wrong.UserID = "foreign"
	if _, err = c.NativeFixtureAction(ctx, s.ID, runtimeprovider.ActionRequest{Action: runtimeprovider.NativeStartupStatusAction, NativeSession: &wrong}); err == nil {
		t.Fatal("foreign binding accepted")
	}
	for _, phase := range []string{"observation-rfb-read", "observation-process", "invalid"} {
		f.startupPhase = phase
		out, err = c.NativeFixtureAction(ctx, s.ID, req)
		if err == nil || out.State == runtimeprovider.SessionFailed || f.n == nil {
			t.Fatalf("observation failure destroyed session: %+v %v", out, err)
		}
	}
	f.startupPhase = "ready"
	out, err = c.NativeFixtureAction(ctx, s.ID, req)
	if err != nil || out.State != runtimeprovider.SessionRunning {
		t.Fatalf("ready: %+v %v", out, err)
	}
	f.n.State.Running = false
	f.n.State.Status = "created"
	out, err = c.NativeFixtureAction(ctx, s.ID, req)
	if err != nil || out.State != runtimeprovider.SessionStarting || out.Attachment["startupPhase"] != "preparing" {
		t.Fatalf("ambiguous start wrongly treated as exit: %+v %v", out, err)
	}
	f.n.State.Status = "exited"
	out, err = c.NativeFixtureAction(ctx, s.ID, req)
	if err != nil || out.State != runtimeprovider.SessionFailed || out.Error != "NATIVE_START_PROCESS_EXITED" {
		t.Fatalf("exited: %+v %v", out, err)
	}
	f.n.State.ExitCode = 42
	out, err = c.NativeFixtureAction(ctx, s.ID, req)
	if err != nil || out.State != runtimeprovider.SessionFailed || out.Error != "NATIVE_DISPLAY_INITIALIZATION_FAILED" {
		t.Fatalf("display failure: %+v %v", out, err)
	}
}

func TestNativeOperationLockWaitsForContentionWithoutBypass(t *testing.T) {
	c, _ := installedTestController(t)
	c.mu.Lock()
	go func() { time.Sleep(50 * time.Millisecond); c.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := c.lockNativeOperation(ctx); err != nil {
		t.Fatal(err)
	}
	defer c.mu.Unlock()
	expired, stop := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer stop()
	if err := c.lockNativeOperation(expired); err == nil {
		t.Fatal("lock bypassed")
	}
}

func TestNativeBridgeDiagnostics(t *testing.T) {
	d := &nativeBridgeDiagnostics{}
	_, _ = d.Write([]byte("secret path\nRFB_SOCKET_CONNECT_FAILED\n" + strings.Repeat("x", 1024)))
	if d.code() != "RFB_SOCKET_CONNECT_FAILED" || d.sample.Len() != 256 || d.total <= 256 {
		t.Fatal("diagnostic not bounded or allowlisted")
	}
}

func TestNativeEgressAndRuntimeExitDiagnostics(t *testing.T) {
	for _, code := range []string{"EGRESS_SLOT_BUSY", "EGRESS_SOCKET_CONNECT_FAILED", "EGRESS_INPUT_FAILED", "EGRESS_OUTPUT_FAILED"} {
		d := &nativeBridgeDiagnostics{}
		_, _ = d.Write([]byte("private path\n" + code + "\n"))
		if d.code() != code {
			t.Fatal(d.code())
		}
	}
	d := &nativeBridgeDiagnostics{}
	_, _ = d.Write([]byte("runtime: failed to create new OS thread (errno=11)\nfatal error: newosproc\n"))
	if d.code() != "GO_THREAD_CREATION_FAILED" {
		t.Fatal(d.code())
	}
	tail := &nativeRuntimeLogTail{}
	_, _ = tail.Write([]byte(strings.Repeat("x", 20<<10)))
	_, _ = tail.Write([]byte("\nNELVI_NATIVE_CHILD_EXIT component=wayvnc status=11\nprivate data\n"))
	if len(tail.data) > 16<<10 || nativeChildExitDiagnostic(tail.data, 11) != "wayvnc" || nativeChildExitDiagnostic(tail.data, 2) != "unknown" {
		t.Fatal("incorrect exit diagnosis")
	}
	if nativeChildExitDiagnostic([]byte("NELVI_NATIVE_CHILD_EXIT component=private-data status=11"), 11) != "unknown" {
		t.Fatal("unexpected diagnostic accepted")
	}
}
