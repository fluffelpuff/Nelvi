package update

import (
	"context"
	"encoding/json"
	"nelvi.host/internal/instances"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testWrite(t *testing.T, p string, b []byte) {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(p, b, 0600); e != nil {
		t.Fatal(e)
	}
}
func testJSON(t *testing.T, p string, v any) {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	testWrite(t, p, b)
}
func testRelease(t *testing.T, home, version string) {
	t.Helper()
	source := t.TempDir()
	elf := make([]byte, 64)
	copy(elf, []byte("\x7fELF"))
	elf[4] = 2
	elf[5] = 1
	elf[18] = 62
	core := filepath.Join(source, "nelvi-core")
	testWrite(t, core, elf)
	front := filepath.Join(source, "frontend")
	testWrite(t, filepath.Join(front, "index.html"), []byte("<!DOCTYPE html>"))
	testWrite(t, filepath.Join(front, "main-abcdefgh.js"), []byte("main"))
	testJSON(t, filepath.Join(front, "nelvi-frontend-version.json"), map[string]any{"version": version})
	if _, e := StageRelease(context.Background(), home, version, core, front); e != nil {
		t.Fatal(e)
	}
}
func testCutoverFixture(t *testing.T) (instances.Registry, DurableJournal) {
	t.Helper()
	home := t.TempDir()
	writableOnCleanup(t, home)
	from := "26.11.0.26112011"
	to := "26.11.0.26112021"
	id := "sample"
	testRelease(t, home, from)
	testRelease(t, home, to)
	reg := instances.Registry{Home: home}
	base := filepath.Join(home, "instances", id)
	testJSON(t, filepath.Join(base, "config", "instance.json"), map[string]any{"schema": "nelvi.host-instance/v1", "id": id, "engine": "dind", "status": "running", "activeRelease": from, "selectedRelease": from})
	testJSON(t, filepath.Join(base, "deployment", "launch.json"), map[string]any{"schema": "nelvi.host-launch/v1", "instance": id, "engine": "dind", "phase": "running", "release": from})
	runtime := filepath.Join(base, "runtime")
	testWrite(t, filepath.Join(runtime, "active-release"), []byte(from+"\n"))
	worker := []byte("location of the source release")
	testWrite(t, filepath.Join(runtime, "nexa-location.conf"), worker)
	testJSON(t, filepath.Join(runtime, "host-plan.json"), map[string]any{"schema": "nelvi.host-runtime-plan/v1", "instance": id, "release": from, "workerConfigSha256": hashBytes(worker)})
	testWrite(t, filepath.Join(runtime, "runtime-host.env"), []byte("NELVI_ENGINE_RELEASE_DIR=\"/srv/nelvi/shared/releases/"+from+"\"\n"))
	if e := os.Symlink("/nelvi/releases/"+from+"/frontend", filepath.Join(runtime, "live-frontend")); e != nil {
		t.Fatal(e)
	}
	j := DurableJournal{Schema: journalSchema, InstanceID: id, OperationID: testOperation, EngineID: "daemon-123", Project: "nelvi-sample", SourceRelease: from, TargetRelease: to, Phase: AppStopped}
	return reg, j
}
func TestRealFileCutoverHasSourceProofAndCanResume(t *testing.T) {
	reg, j := testCutoverFixture(t)
	if e := CheckCutover(reg, j.InstanceID, j.SourceRelease, j.TargetRelease); e != nil {
		t.Fatal(e)
	}
	if e := ActivateCutover(reg, j); e != nil {
		t.Fatal(e)
	}
	if e := VerifyCutover(reg, j); e != nil {
		t.Fatal(e)
	}
	if e := ActivateCutover(reg, j); e != nil {
		t.Fatal("second activation of partial cutover failed", e)
	}
	base, _ := reg.Dir(j.InstanceID)
	b, e := os.ReadFile(filepath.Join(base, "runtime", "runtime-host.env"))
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(string(b), j.TargetRelease) || strings.Contains(string(b), j.SourceRelease) {
		t.Fatal("runtime host env not switched to target")
	}
	if e := VerifyCutover(reg, j); e != nil {
		t.Fatal(e)
	}
}
func TestRuntimeCutoverRejectsForeignSource(t *testing.T) {
	reg, j := testCutoverFixture(t)
	base, _ := reg.Dir(j.InstanceID)
	testWrite(t, filepath.Join(base, "runtime", "active-release"), []byte("27.11.0.26112021\n"))
	if e := CheckCutover(reg, j.InstanceID, j.SourceRelease, j.TargetRelease); e == nil {
		t.Fatal("foreign source accepted")
	}
}
func TestIrreversibleCoreStartIsDurable(t *testing.T) {
	store, j := createJournalFixture(t)
	j.ControllerImageID = "sha256:" + strings.Repeat("a", 64)
	j.ControllerSource = t.TempDir()
	if e := store.Create(j); e != nil {
		t.Fatal(e)
	}
	if _, e := store.RecordEvidence(j.OperationID, j.EngineID, BuiltVerified, []byte("built")); e != nil {
		t.Fatal(e)
	}
	for _, step := range []Phase{AppStopped, FilesActivated, ControllerActivated} {
		if _, e := store.RecordEvidence(j.OperationID, j.EngineID, step, []byte("verified test phase")); e != nil {
			t.Fatal(e)
		}
	}
	_, e := store.PrepareStep(j.OperationID, j.EngineID, CoreStarting)
	if e != nil {
		t.Fatal(e)
	}
	restored, e := store.Read()
	if e != nil || restored.PendingStep != CoreStarting || !restored.CoreActivationStarted {
		t.Fatalf("Core activation fence not persisted before start: %+v %v", restored, e)
	}
}
