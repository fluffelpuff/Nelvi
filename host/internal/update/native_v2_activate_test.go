package update

import (
	"nelvi.host/internal/engine"
	"testing"
)

func TestNativeV2CgroupStartupDiagnosticRequiresExactCurrentFailure(t *testing.T) {
	var row engine.Container
	row.State.Status = "restarting"
	row.State.ExitCode = 1
	if !nativeV2CgroupRepairable(row, "P2_STORAGE_PASS\n"+nativeV2CgroupFailure+"\n") {
		t.Fatal("known failure rejected")
	}
	for _, log := range []string{"", nativeV2CgroupFailure + "\nP2_STORAGE_PASS", nativeV2CgroupFailure + "\nP5_MANAGER_BLOCKED: foreign error"} {
		if nativeV2CgroupRepairable(row, log) {
			t.Fatal("unrelated failure accepted")
		}
	}
	row.State.OOMKilled = true
	if nativeV2CgroupRepairable(row, nativeV2CgroupFailure) {
		t.Fatal("OOM accepted")
	}
}

func TestNativeV2PropagationStartupDiagnosticRequiresExactCurrentFailure(t *testing.T) {
	var row engine.Container
	row.State.Status = "restarting"
	row.State.ExitCode = 1
	if !nativeV2PropagationRepairable(row, "P2_STORAGE_PASS\n"+nativeV2PropagationFailure+"\n") {
		t.Fatal("reported failure not recognized")
	}
	for _, log := range []string{"", nativeV2CgroupFailure, nativeV2PropagationFailure + "\nP2_STORAGE_PASS", nativeV2PropagationFailure + "\nP5_MANAGER_BLOCKED: foreign error", nativeV2PropagationFailure + "\nunexpected later error", "P5_MANAGER_BLOCKED: P4_WORKSPACE_PARENT_PROPAGATION"} {
		if nativeV2PropagationRepairable(row, log) {
			t.Fatal("unrelated failure accepted")
		}
	}
	row.State.OOMKilled = true
	if nativeV2PropagationRepairable(row, nativeV2PropagationFailure) {
		t.Fatal("OOM accepted")
	}
	row.State.OOMKilled = false
	row.State.ExitCode = 2
	if nativeV2PropagationRepairable(row, nativeV2PropagationFailure) {
		t.Fatal("wrong exit accepted")
	}
	row.State.ExitCode = 1
	row.State.Status = "running"
	if nativeV2PropagationRepairable(row, nativeV2PropagationFailure) {
		t.Fatal("running writer accepted")
	}
}
