package ui

import (
	"strings"
	"testing"

	"nelvi.host/internal/commands"
	"nelvi.host/internal/update"
)

func TestStaticUpdateProgressTracksVerifiedPhases(t *testing.T) {
	m := model{page: progressPage, scope: "batch", pending: commands.Request{Instances: []string{"one", "two"}}}
	m.beginUpdateProgress(m.pending.Instances, "26.11.0.26112213")
	start := func(id string, phase update.Phase) {
		m.updateProgressEvent(updateStepStartPrefix + id + "|" + string(phase))
	}
	done := func(id string, phase update.Phase) {
		m.updateProgressEvent(updatePhasePrefix + id + "|" + string(phase))
	}
	start("one", update.BuiltVerified)
	if m.updateView.steps[stepBuild] != stepRunning || m.updateView.steps[stepStop] != stepWaiting {
		t.Fatal("premature stop")
	}
	done("one", update.BuiltVerified)
	start("one", update.AppStopped)
	if m.updateView.steps[stepStop] != stepRunning || m.updateView.steps[stepSwitch] != stepWaiting {
		t.Fatal("premature cutover")
	}
	for _, phase := range []update.Phase{update.AppStopped, update.FilesActivated, update.HandoverReady, update.Committed} {
		done("one", phase)
	}
	for _, step := range m.updateView.steps {
		if step != stepFinished {
			t.Fatalf("unfinished step: %v", m.updateView.steps)
		}
	}
	done("two", update.BuiltVerified)
	start("two", update.AppStopped)
	if m.updateView.current != 2 || m.updateView.steps[stepStop] != stepRunning || m.updateView.steps[stepSwitch] != stepWaiting {
		t.Fatal("second instance lost independent progress")
	}
	lines := m.updateProgressLines(54, 14)
	if len(lines) != 12 || !strings.Contains(lines[0].text, "(2/2)") || !strings.Contains(lines[len(lines)-2].text, "█") {
		t.Fatal("fixed rows lost")
	}
}

func TestUpdateProgressIsNotGrowingLog(t *testing.T) {
	m := model{page: progressPage, scope: "batch"}
	m.beginUpdateProgress([]string{"example"}, "26.11.0.26112213")
	initial := len(m.updateProgressLines(52, 14))
	for i := 0; i < 100; i++ {
		m.updateProgressEvent(updateStepStartPrefix + "example|" + string(update.AppStopped))
	}
	if got := len(m.updateProgressLines(52, 14)); got != initial {
		t.Fatalf("rows grew from %d to %d", initial, got)
	}
	if strings.Contains(m.renderAt(80, 25), "schema") {
		t.Fatal("progress view exposed technical output")
	}
}

func TestRecoveryProgressDoesNotReportNewTargetAsActive(t *testing.T) {
	m := model{page: progressPage, scope: "batch", english: true}
	m.beginUpdateProgress([]string{"one", "two"}, "26.11.0.26112813")
	m.updateProgressEvent("NELVI_RECOVERY_BEGIN|two|26.11.0.2611287|app-services-stopped|files-activated")
	lines := m.updateProgressLines(70, 14)
	var text strings.Builder
	for _, l := range lines {
		text.WriteString(l.text)
		text.WriteString("\n")
	}
	if !strings.Contains(text.String(), "Automatic recovery") || !strings.Contains(text.String(), "26.11.0.2611287") || !strings.Contains(text.String(), "files-activated") || m.updateView.current != 2 {
		t.Fatal(text.String())
	}
	m.updateProgressEvent("NELVI_RECOVERY_PHASE|two|files-activated")
	if m.updateView.recoveryPhase != "files-activated" || m.updateView.recoveryPending != "" {
		t.Fatal(m.updateView)
	}
	m.updateProgressEvent("NELVI_RECOVERY_DONE|two|26.11.0.2611287")
	if m.updateView.recoveryTarget != "" || m.updateView.steps[stepBuild] != stepWaiting {
		t.Fatal(m.updateView)
	}
}

func TestBuildFailurePresentationNamesComponent(t *testing.T) {
	for code, name := range map[string]string{
		"NATIVE_RUNTIME_IMAGE_BUILD_FAILED":          "Native Runtime system image",
		"NATIVE_GATEWAY_IMAGE_BUILD_FAILED":          "Native Gateway system image",
		"CONTROLLER_IMAGE_BUILD_FAILED":              "Service Controller image",
		"MANAGED_SERVICE_RUNTIME_IMAGE_BUILD_FAILED": "shared service runtime image",
		"NATIVE_RUNTIME_BASE_IMAGE_BUILD_FAILED":     "Native Runtime base image",
		"NATIVE_V2_CONTEXT_INCOMPLETE":               "Native Runtime build context",
	} {
		got := presentBatchError("NATIVE_V2_RELEASE_PREPARATION_example: "+code+": GO_COMPILATION_FAILED", true)
		if !strings.Contains(got, name) {
			t.Fatalf("%s: %s", code, got)
		}
	}
}
