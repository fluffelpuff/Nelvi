package ui

import (
	"fmt"
	"strings"

	"nelvi.host/internal/update"
)

// The seven visible rows are a presentation of verified update phases and
// explicit work-start events. They cannot control or advance the transaction.
type updateStepStatus uint8

const (
	stepWaiting updateStepStatus = iota
	stepRunning
	stepFinished
)

const (
	stepBuild = iota
	stepStop
	stepSwitch
	stepStart
	stepConclude
	updateStepCount
)

type updateProgressView struct {
	instance        string
	target          string
	current         int
	total           int
	steps           [updateStepCount]updateStepStatus
	byInstance      map[string][updateStepCount]updateStepStatus
	ids             []string
	recoveryTarget  string
	recoveryPhase   string
	recoveryPending string
}

const updatePhasePrefix = "NELVI_UPDATE_PHASE|"
const updateStepStartPrefix = "NELVI_UPDATE_STEP_START|"

func (m *model) beginUpdateProgress(ids []string, target string) {
	m.updateView = updateProgressView{target: target, total: len(ids), ids: append([]string(nil), ids...), byInstance: make(map[string][updateStepCount]updateStepStatus)}
	if len(ids) > 0 {
		m.updateView.instance = ids[0]
		m.updateView.current = 1
	}
	// Preflight/recovery is not yet a build or a maintenance announcement.
}

func (m *model) updateInstance(id string) bool {
	p := &m.updateView
	if id == "" {
		return false
	}
	for index, candidate := range p.ids {
		if candidate != id {
			continue
		}
		if p.instance != id {
			p.byInstance[p.instance] = p.steps
			p.steps = p.byInstance[id]
			p.instance, p.current = id, index+1
		}
		return true
	}
	return false
}

func progressRow(phase update.Phase) (int, bool) {
	switch phase {
	case update.BuiltVerified:
		return stepBuild, true
	case update.AppStopped:
		return stepStop, true
	case update.DinDOuterActivated, update.FilesActivated:
		return stepSwitch, true
	case update.ControllerActivated, update.CoreStarting, update.FrontendStarting, update.HandoverReady:
		return stepStart, true
	case update.CoreCompleted, update.Committed:
		return stepConclude, true
	default:
		return 0, false
	}
}

func (m *model) updateProgressEvent(message string) {
	p := &m.updateView
	if strings.HasPrefix(message, "NELVI_RECOVERY_BEGIN|") {
		parts := strings.Split(message, "|")
		if len(parts) != 5 || !m.updateInstance(parts[1]) {
			return
		}
		p.recoveryTarget, p.recoveryPhase, p.recoveryPending = parts[2], parts[3], parts[4]
		return
	}
	if strings.HasPrefix(message, "NELVI_RECOVERY_PHASE|") {
		parts := strings.Split(message, "|")
		if len(parts) == 3 && parts[1] == p.instance && p.recoveryTarget != "" {
			p.recoveryPhase, p.recoveryPending = parts[2], ""
		}
		return
	}
	if strings.HasPrefix(message, "NELVI_RECOVERY_DONE|") {
		parts := strings.Split(message, "|")
		if len(parts) == 3 && parts[1] == p.instance {
			p.recoveryTarget, p.recoveryPhase, p.recoveryPending = "", "", ""
			p.steps = [updateStepCount]updateStepStatus{}
		}
		return
	}
	start := strings.HasPrefix(message, updateStepStartPrefix)
	prefix := updatePhasePrefix
	if start {
		prefix = updateStepStartPrefix
	}
	if !strings.HasPrefix(message, prefix) {
		return
	}
	parts := strings.SplitN(strings.TrimPrefix(message, prefix), "|", 2)
	if len(parts) != 2 || p.recoveryTarget != "" {
		return
	}
	phase := update.Phase(parts[1])
	row, ok := progressRow(phase)
	if !ok || !m.updateInstance(parts[0]) {
		return
	}
	if start {
		if p.steps[row] != stepFinished {
			p.steps[row] = stepRunning
		}
		return
	}
	// Only verified evidence can complete a row. Intermediate phases mark
	// earlier rows complete, not their own row until its final proof exists.
	for i := 0; i < row; i++ {
		p.steps[i] = stepFinished
	}
	switch phase {
	case update.BuiltVerified, update.AppStopped, update.FilesActivated, update.HandoverReady, update.Committed:
		p.steps[row] = stepFinished
	default:
		if p.steps[row] != stepFinished {
			p.steps[row] = stepRunning
		}
	}
}

func (m *model) updateProgressLines(inside, capacity int) []screenLine {
	p := m.updateView
	if p.recoveryTarget != "" {
		lines := []screenLine{
			{text: label("Automatische Recovery", "Automatic recovery", m.english), kind: "active"},
			{text: label("Instanz: ", "Instance: ", m.english) + p.instance},
			{text: label("Offenes Release: ", "Pending release: ", m.english) + p.recoveryTarget},
			{text: label("Verifizierte Phase: ", "Verified phase: ", m.english) + p.recoveryPhase},
		}
		if p.recoveryPending != "" {
			lines = append(lines, screenLine{text: label("Ausstehender Schritt: ", "Pending step: ", m.english) + p.recoveryPending})
		}
		lines = append(lines, screenLine{text: label("Anschließendes Update: ", "Next update: ", m.english) + p.target})
		if len(lines) > capacity {
			return lines[:capacity]
		}
		return lines
	}
	name := []string{
		label("Release & Images vorbereiten", "Prepare release & images", m.english),
		label("Container stoppen", "Stop containers", m.english),
		label("Binaries tauschen", "Switch binaries", m.english),
		label("Container starten", "Start containers", m.english),
		label("Core-Nacharbeiten", "Core post-update work", m.english),
	}
	id := p.instance
	if p.total > 1 {
		id = fmt.Sprintf("%s (%d/%d)", id, p.current, p.total)
	}
	lines := []screenLine{{text: label("Instanz: ", "Instance: ", m.english) + id}}
	if capacity >= 12 {
		lines = append(lines, screenLine{text: label("Ziel: ", "Target: ", m.english) + p.target})
	}
	if capacity >= 14 {
		lines = append(lines, screenLine{text: ""})
	}
	finished := 0
	active := label("Vorprüfung / Warten", "Preflight / waiting", m.english)
	for i, title := range name {
		state, symbol, kind := label("Offen", "Pending", m.english), "·", "pending"
		switch p.steps[i] {
		case stepFinished:
			finished++
			state, symbol, kind = label("Fertig", "Done", m.english), "✓", "done"
		case stepRunning:
			state, symbol, kind = label("Läuft", "Running", m.english), "›", "active"
			active = title
		}
		// Leave a stable right-aligned status column, without requiring a wider terminal.
		width := inside - 11
		if width < 8 {
			width = 8
		}
		left := textFit(symbol+" "+title, width)
		lines = append(lines, screenLine{text: left + " " + state, kind: kind})
	}
	if capacity >= 13 {
		lines = append(lines, screenLine{text: ""})
	}
	lines = append(lines, screenLine{text: fmt.Sprintf(label("Fortschritt: %d von 5 Schritten", "Progress: %d of 5 steps", m.english), finished)})
	barSize := inside - 4
	if barSize > 32 {
		barSize = 32
	}
	if barSize < 4 {
		barSize = 4
	}
	filled := finished * barSize / len(name)
	lines = append(lines, screenLine{text: "[" + strings.Repeat("█", filled) + strings.Repeat("░", barSize-filled) + "]"})
	lines = append(lines, screenLine{text: label("Aktuell: ", "Current: ", m.english) + active})
	if len(lines) > capacity {
		return lines[:capacity]
	}
	return lines
}
