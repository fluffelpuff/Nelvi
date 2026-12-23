package update

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"nelvi.host/internal/deployment"
)

// Run the actual handover shell operations against a temporary stand-in for
// the existing Core data volume, without a Docker daemon.
type handoverVolume struct{ dir string }

func (v handoverVolume) Run(ctx context.Context, args ...string) (string, error) {
	if len(args) < 7 || strings.Join(args[:6], " ") != "exec --user 65532:65532 core-id sh -ec" {
		return "", fmt.Errorf("unexpected handover command")
	}
	script := strings.ReplaceAll(args[6], "/data", v.dir)
	out, err := exec.CommandContext(ctx, "sh", append([]string{"-ec", script}, args[7:]...)...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func TestCoreHandoverMarkerIsRepeatable(t *testing.T) {
	ctx := context.Background()
	v := handoverVolume{t.TempDir()}
	j := DurableJournal{OperationID: testOperation, TargetRelease: "26.12.0.2612072-dev"}
	path := filepath.Join(v.dir, "update-pending.json")
	if present, err := coreUpdateSignaled(ctx, v, "core-id", j); err != nil || present {
		t.Fatalf("unexpected marker: %v %v", present, err)
	}
	if err := signalCoreUpdate(ctx, v, "core-id", j); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.Stat(path); err != nil || got.Mode().Perm() != 0600 {
		t.Fatalf("unsafe marker permissions: %v %v", got, err)
	}
	if err := signalCoreUpdate(ctx, v, "core-id", j); err != nil {
		t.Fatal(err)
	}
	if present, err := coreUpdateSignaled(ctx, v, "core-id", j); err != nil || !present {
		t.Fatalf("marker unverified: %v %v", present, err)
	}
	other := j
	other.OperationID = "12345678-1234-4234-8234-123456789abc"
	if err := signalCoreUpdate(ctx, v, "core-id", other); err == nil {
		t.Fatal("conflicting marker overwritten")
	}
	if got, err := coreUpdateSignaled(ctx, v, "core-id", other); err != nil || got {
		t.Fatal("foreign marker accepted")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(before) != string(after) {
		t.Fatal("original marker changed")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(v.dir, "absent"), path); err != nil {
		t.Fatal(err)
	}
	if err := signalCoreUpdate(ctx, v, "core-id", j); err == nil {
		t.Fatal("symlink accepted")
	}
	if _, err := coreUpdateSignaled(ctx, v, "core-id", j); err == nil {
		t.Fatal("symlink read accepted")
	}
}

func TestCoreHandoverAcknowledgement(t *testing.T) {
	for _, tc := range []struct {
		phase string
		want  bool
	}{
		{"idle", false}, {"pending", true}, {"completed", true}, {"failed", true},
	} {
		if got := coreAcceptedUpdate(deployment.Status{Phase: tc.phase}); got != tc.want {
			t.Fatalf("%s: %v", tc.phase, got)
		}
	}
}

func TestCoreFinalizationRetryDropsRecordedFailure(t *testing.T) {
	ctx := context.Background()
	v := handoverVolume{t.TempDir()}
	j := DurableJournal{OperationID: testOperation, TargetRelease: "26.12.0.2612072-dev"}
	path := filepath.Join(v.dir, "update-pending.json")
	failed := fmt.Sprintf(`{"operationId":%q,"targetRelease":%q,"finalization":{"release":"x","error":"FINALIZING_APP_INTEGRITY_FAILED"}}`, j.OperationID, j.TargetRelease)
	if err := os.WriteFile(path, []byte(failed), 0600); err != nil {
		t.Fatal(err)
	}
	for attempt := 1; attempt <= 2; attempt++ {
		if err := retryCoreFinalization(ctx, v, "core-id", j); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(path)
		if err != nil || strings.Contains(string(raw), "finalization") || !strings.Contains(string(raw), fmt.Sprintf(`"attempt":%d`, attempt)) {
			t.Fatalf("unexpected marker: %s %v", raw, err)
		}
	}
	other := j
	other.OperationID = "12345678-1234-4234-8234-123456789abc"
	if err := retryCoreFinalization(ctx, v, "core-id", other); err == nil {
		t.Fatal("foreign update retried")
	}
}
