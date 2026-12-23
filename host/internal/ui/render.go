package ui

import (
	"fmt"
	"os"
	"strings"
	"unicode/utf8"
)

// The native host manager uses one Debian-installer-style screen for every
// page. This renderer only displays model state; command execution stays in
// the existing typed Go registry.
const (
	panelBlue     = "\x1b[48;2;4;15;137m\x1b[38;2;217;224;250m"
	panelGray     = "\x1b[48;2;205;208;216m\x1b[38;2;34;39;54m"
	panelTitle    = "\x1b[48;2;205;208;216m\x1b[38;2;125;31;79m"
	panelSelected = "\x1b[48;2;140;31;81m\x1b[38;2;255;255;255m"
	panelMuted    = "\x1b[48;2;205;208;216m\x1b[38;2;85;89;108m"
	panelShadow   = "\x1b[48;2;0;0;36m"
)

type screenLine struct {
	text  string
	focus bool
	kind  string
}

func ttyGeometry() (int, int) {
	cols, rows := terminalDimensions()
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 25
	}
	return cols, rows
}

func textFit(value string, size int) string {
	if size <= 0 {
		return ""
	}
	value = strings.ReplaceAll(strings.ReplaceAll(sanitize(value), "\r", ""), "\n", " ")
	runes := []rune(value)
	if len(runes) > size {
		if size == 1 {
			return "…"
		}
		value = string(runes[:size-1]) + "…"
	}
	return value + strings.Repeat(" ", size-utf8.RuneCountInString(value))
}

func softWrap(value string, size int) []string {
	if size <= 0 {
		return nil
	}
	out := []string{}
	for _, raw := range strings.Split(sanitize(value), "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if line == "" {
			out = append(out, "")
			continue
		}
		for utf8.RuneCountInString(line) > size {
			r := []rune(line)
			cut := size
			for k := size - 1; k > size/2; k-- {
				if r[k] == ' ' {
					cut = k
					break
				}
			}
			out = append(out, strings.TrimSpace(string(r[:cut])))
			line = strings.TrimLeft(string(r[cut:]), " ")
		}
		out = append(out, line)
	}
	return out
}

func (m *model) helpText() string {
	switch m.page {
	case languagePage:
		return label("Sprache auswählen:", "Choose your language:", m.cursor == 1)
	case batchConfigPage:
		return label("Einstellungen bearbeiten; anschließend anwenden.", "Edit settings, then apply.", m.english)
	case batchOriginPage:
		return label("Workspace-Adresse eingeben (leer = beibehalten).", "Enter workspace address (empty = keep).", m.english)
	case batchPortPage:
		return label("Host-Port eingeben (1–65535; leer = beibehalten/automatisch).", "Enter host port (1–65535; empty = keep/automatic).", m.english)
	case backupPathPage:
		return label("Neuen Ordner für die Sicherung angeben (außerhalb von NELVI_HOME):", "Enter a new directory for the backup (outside NELVI_HOME):", m.english)
	case restorePathPage:
		return label("Ordner der Sicherung angeben:", "Enter the backup directory:", m.english)
	case installConfigPage:
		return label("Einstellungen auswählen und bearbeiten; anschließend installieren.", "Edit settings, then select Install.", m.english)
	case installPortPage:
		return label("Host-Port eingeben (1–65535; leer = automatisch).", "Enter host port (1–65535; empty = automatic).", m.english)
	case installIDPage:
		return label("Eindeutigen Instanznamen eingeben:", "Enter a unique instance name:", m.english)
	case installOrganizationPage:
		return label("Namen der primären Organisation eingeben:", "Enter the primary organization name:", m.english)
	case installURLPage:
		return label("Workspace-Adresse eingeben (z. B. http://localhost:8080):", "Enter Workspace address (e.g. http://localhost:8080):", m.english)
	case installEditionPage:
		return label("Edition auswählen:", "Choose edition:", m.english)
	case installBuildModePage, batchBuildModePage:
		return label("Build-Modus auswählen (Release-Typ ist fest vorgegeben):", "Choose build mode (release type is fixed):", m.english)
	case installFeaturesPage:
		return label("Workspace ist immer enthalten. Zusätzliche Features auswählen:", "Workspace is always included. Select optional features:", m.english)
	case installAdminMethodPage:
		return label("Wie soll der erste Administrator erstellt werden?", "How should the first administrator be created?", m.english)
	case installAdminUserPage:
		return label("Benutzernamen des ersten Administrators eingeben:", "Enter the initial administrator username:", m.english)
	case installAdminDisplayPage:
		return label("Anzeigenamen des Administrators eingeben:", "Enter the administrator display name:", m.english)
	case installAdminPasswordPage:
		return label("Passwort eingeben (mindestens 10 Zeichen):", "Enter password (at least 10 characters):", m.english)
	case installAdminConfirmPage:
		return label("Passwort erneut eingeben:", "Enter the password again:", m.english)
	case homePage:
		return label("Wähle die gewünschte Aktion:", "Choose the next action:", m.english)
	case pickerPage:
		if m.scope == "batch" {
			return label("Instanzen mit der Leertaste auswählen:", "Select instances using Space:", m.english)
		}
		return label("Wähle eine Instanz:", "Choose an instance:", m.english)
	case actionsPage:
		return label("Wähle eine Aktion für diese Instanz:", "Choose an action for this instance:", m.english)
	case confirmPage:
		return label("Diese Aktion jetzt ausführen?", "Execute this action now?", m.english)
	case resultPage:
		return label("Ergebnis der letzten Aktion:", "Result of the last action:", m.english)
	case progressPage:
		return label("Vorgang läuft – bitte nicht schließen.", "Operation running – do not close.", m.english)
	}
	return ""
}

func (m *model) screenButtons() (string, string) {
	switch m.page {
	case languagePage:
		return label("Beenden", "Exit", m.cursor == 1), label("Weiter", "Continue", m.cursor == 1)
	case installConfigPage, batchConfigPage:
		return label("Zurück", "Back", m.english), label("Auswählen", "Select", m.english)
	case backupPathPage, restorePathPage, batchOriginPage, batchPortPage, batchEditionPage, installPortPage, installIDPage, installOrganizationPage, installURLPage, installBuildModePage, installEditionPage, batchBuildModePage, installFeaturesPage, installAdminMethodPage, installAdminUserPage, installAdminDisplayPage, installAdminPasswordPage, installAdminConfirmPage:
		return label("Zurück", "Back", m.english), label("Weiter", "Next", m.english)
	case homePage:
		return label("Beenden", "Exit", m.english), label("Öffnen", "Open", m.english)
	case confirmPage:
		return label("Abbrechen", "Cancel", m.english), label("Bestätigen", "Confirm", m.english)
	case resultPage:
		return "", label("Zum Hauptmenü", "Main menu", m.english)
	default:
		return label("Zurück", "Back", m.english), label("Auswählen", "Select", m.english)
	}
}

func (m *model) helpFooter() string {
	switch m.page {
	case languagePage:
		return label("↑↓: Sprache wählen · Enter: Weiter · Tab: Schaltfläche", "↑↓: choose language · Enter: continue · Tab: button", m.cursor == 1)
	case installConfigPage, batchConfigPage:
		return label("↑↓: Navigieren · Enter: Bearbeiten · Esc: Zurück", "↑↓: move · Enter: edit · Esc: back", m.english)
	case backupPathPage, restorePathPage, batchPortPage, batchOriginPage, installPortPage, installIDPage, installOrganizationPage, installURLPage, installAdminUserPage, installAdminDisplayPage:
		return label("Text eingeben · Enter: Weiter · Esc: Zurück", "Type text · Enter: next · Esc: back", m.english)
	case installAdminPasswordPage, installAdminConfirmPage:
		return label("Verdeckte Eingabe · Enter: Weiter · Esc: Zurück", "Hidden input · Enter: next · Esc: back", m.english)
	case installFeaturesPage:
		return label("Leertaste: Compose umschalten · Enter: Weiter", "Space: toggle Compose · Enter: next", m.english)
	case installAdminMethodPage, installBuildModePage, installEditionPage, batchBuildModePage:
		return label("↑↓: Option wählen · Enter: Weiter", "↑↓: select option · Enter: next", m.english)
	case confirmPage:
		return label("Tab: Schaltfläche · J: Bestätigen · Esc: Zurück", "Tab: button · Y: confirm · Esc: back", m.english)
	case resultPage:
		return label("↑↓: Blättern · D: Details · Enter: Hauptmenü", "↑↓: scroll · D: details · Enter: main menu", m.english)
	case progressPage:
		if m.scope == "instances" || m.scope == "restore" {
			return label("Daten werden kopiert · Terminal geöffnet lassen", "Copying data · Keep terminal open", m.english)
		}
		if m.scope == "install" {
			return label("Installation läuft · Terminal geöffnet lassen", "Installing · Keep terminal open", m.english)
		}
		return label("Update läuft · Terminal geöffnet lassen", "Update running · Keep terminal open", m.english)
	case pickerPage:
		if m.scope == "batch" {
			return label("↑↓: Navigieren · Leertaste: Markieren · Enter: Weiter · Esc: Zurück", "↑↓: move · Space: mark · Enter: next · Esc: back", m.english)
		}
	}
	return label("↑↓: Navigieren · Tab: Schaltfläche · Enter: Öffnen · Esc: Zurück", "↑↓: move · Tab: button · Enter: open · Esc: back", m.english)
}

func (m *model) bodyLines(inside, capacity int) []screenLine {
	if m.page == progressPage && m.scope == "batch" {
		return m.updateProgressLines(inside, capacity)
	}
	lines := []screenLine{{text: m.helpText()}, {text: ""}}
	if m.installTextPage() {
		value := m.installInput
		if m.page == installAdminPasswordPage || m.page == installAdminConfirmPage {
			value = strings.Repeat("•", utf8.RuneCountInString(value))
		}
		lines = append(lines, screenLine{text: "> " + value, focus: true}, screenLine{text: ""})
	}
	if m.page == actionsPage && m.selected != "" {
		lines = append(lines, screenLine{text: m.selected}, screenLine{text: ""})
	}
	if m.page == pickerPage && m.scope == "batch" {
		count := 0
		for _, selected := range m.selectedMany {
			if selected {
				count++
			}
		}
		lines = append(lines, screenLine{text: fmt.Sprintf(label("Markiert: %d", "Selected: %d", m.english), count)})
	}
	if m.page == homePage || m.page == pickerPage || m.page == actionsPage || m.page == languagePage || m.page == installConfigPage || m.page == installBuildModePage || m.page == installEditionPage || m.page == batchBuildModePage || m.page == batchEditionPage || m.page == batchConfigPage || m.page == installFeaturesPage || m.page == installAdminMethodPage || m.installTextPage() {
		labels := m.labels()
		limit := capacity - len(lines)
		if m.result != "" {
			limit -= 2
		}
		if limit < 1 {
			limit = 1
		}
		start := 0
		if len(labels) > limit && m.cursor >= limit {
			start = m.cursor - limit + 1
		}
		if start > len(labels)-limit {
			start = len(labels) - limit
		}
		if start < 0 {
			start = 0
		}
		end := start + limit
		if end > len(labels) {
			end = len(labels)
		}
		for i := start; i < end; i++ {
			prefix := "  "
			if m.cursor == i {
				prefix = "› "
			}
			lines = append(lines, screenLine{text: prefix + labels[i], focus: m.cursor == i && m.focusButton == 0})
		}
		if len(labels) == 0 && !m.installTextPage() {
			lines = append(lines, screenLine{text: label("Keine Einträge", "No entries", m.english)})
		}
		if m.result != "" {
			lines = append(lines, screenLine{text: ""})
			lines = append(lines, screenLine{text: "! " + textFit(m.result, inside-2)})
		}
	} else {
		var content string
		switch m.page {
		case confirmPage:
			content = m.confirmSummary
		case resultPage:
			content = m.result
			if m.details {
				content = m.debug
			}
		case progressPage:
			content = strings.Join(m.progress, "\n")
		}
		wrapped := softWrap(content, inside)
		available := capacity - len(lines)
		if available < 1 {
			available = 1
		}
		start := 0
		if m.page == progressPage && len(wrapped) > available {
			start = len(wrapped) - available
		} else if m.page == resultPage {
			start = m.resultScroll
			if start > len(wrapped)-available {
				start = len(wrapped) - available
			}
			if start < 0 {
				start = 0
			}
		}
		end := start + available
		if end > len(wrapped) {
			end = len(wrapped)
		}
		for _, s := range wrapped[start:end] {
			lines = append(lines, screenLine{text: s})
		}
	}
	if len(lines) > capacity {
		lines = lines[:capacity]
	}
	return lines
}

// Output is absolute-positioned ANSI. No custom terminal libraries, shell
// invocations or extra runtime dependencies are introduced.
func (m *model) render() string {
	cols, rows := ttyGeometry()
	return m.renderAt(cols, rows)
}

func (m *model) renderAt(cols, rows int) string {
	colors := os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
	style := func(v string) string {
		if !colors {
			return ""
		}
		return v
	}
	move := func(y, x int) string { return fmt.Sprintf("\x1b[%d;%dH", y, x) }
	var b strings.Builder
	b.WriteString("\x1b[0m\x1b[H")
	b.WriteString(style(panelBlue))
	b.WriteString("\x1b[2J")
	banner := "NELVI · HOST MANAGER"
	b.WriteString(move(2, (cols-utf8.RuneCountInString(banner))/2+1))
	b.WriteString(style(panelBlue) + banner)
	width := cols * 2 / 3
	if width < 50 {
		width = 50
	}
	if width > 70 {
		width = 70
	}
	if m.page == progressPage && m.scope == "batch" && width > 62 {
		width = 62
	}
	if width > cols-2 {
		width = cols - 2
	}
	inside := width - 4
	// Top/title, help/body, and a button bar use the same geometry.
	capacity := rows - 9
	if capacity < 1 {
		capacity = 1
	}
	content := m.bodyLines(inside, capacity)
	height := len(content) + 4 // top, interior content, button bar, bottom
	if height < 10 {
		height = 10
	}
	if height > rows-3 {
		height = rows - 3
	}
	if height < 5 {
		height = 5
	}
	x := (cols-width)/2 + 1
	y := (rows-height)/2 + 1
	borderTop := "┌" + strings.Repeat("─", width-2) + "┐"
	borderBottom := "└" + strings.Repeat("─", width-2) + "┘"
	title := " " + m.title() + " "
	titleRunes := []rune(title)
	if len(titleRunes) > width-6 {
		title = string(titleRunes[:width-7]) + "… "
	}
	borderTop = "┌─" + title + strings.Repeat("─", width-3-utf8.RuneCountInString(title)) + "┐"
	// Small black offset shadow, exactly like the centered installer dialogs.
	if colors {
		for i := 1; i <= height; i++ {
			if y+i <= rows-1 {
				b.WriteString(move(y+i, x+2) + panelShadow + strings.Repeat(" ", width))
			}
		}
	}
	b.WriteString(move(y, x) + style(panelTitle) + borderTop)
	maxContent := height - 4
	for i := 0; i < maxContent; i++ {
		line := screenLine{}
		if i < len(content) {
			line = content[i]
		}
		b.WriteString(move(y+i+1, x))
		b.WriteString(style(panelGray) + "│ ")
		if line.focus {
			b.WriteString(style(panelSelected) + textFit(line.text, inside))
		} else if line.kind == "done" {
			b.WriteString(style("\x1b[48;2;205;208;216m\x1b[38;2;0;115;34m") + textFit(line.text, inside))
		} else if line.kind == "active" {
			b.WriteString(style(panelTitle) + textFit(line.text, inside))
		} else if line.kind == "pending" {
			b.WriteString(style(panelMuted) + textFit(line.text, inside))
		} else {
			b.WriteString(style(panelGray) + textFit(line.text, inside))
		}
		b.WriteString(style(panelGray) + " │")
	}
	// Finished operations have one centered button returning to the main menu.
	b.WriteString(move(y+height-3, x) + style(panelGray) + "│ ")
	back, primary := m.screenButtons()
	if m.page == progressPage {
		b.WriteString(textFit("", inside))
	} else if m.page == resultPage {
		button := "< " + primary + " >"
		left := (inside - utf8.RuneCountInString(button)) / 2
		if left < 0 {
			left = 0
		}
		b.WriteString(strings.Repeat(" ", left))
		b.WriteString(style(panelSelected) + button)
		b.WriteString(style(panelGray) + strings.Repeat(" ", inside-left-utf8.RuneCountInString(button)))
	} else {
		left := "< " + back + " >"
		right := "< " + primary + " >"
		space := inside - utf8.RuneCountInString(left) - utf8.RuneCountInString(right)
		if space < 1 {
			space = 1
		}
		if m.focusButton == 1 {
			b.WriteString(style(panelSelected) + left)
		} else {
			b.WriteString(style(panelMuted) + left)
		}
		b.WriteString(style(panelGray) + strings.Repeat(" ", space))
		if m.focusButton == 2 {
			b.WriteString(style(panelSelected) + right)
		} else {
			b.WriteString(style(panelMuted) + right)
		}
	}
	b.WriteString(style(panelGray) + " │")
	b.WriteString(move(y+height-2, x) + style(panelGray) + "│" + strings.Repeat(" ", width-2) + "│")
	b.WriteString(move(y+height-1, x) + style(panelGray) + borderBottom)
	footer := m.helpFooter()
	footer = textFit(footer, cols-2)
	b.WriteString(move(rows-1, 2) + style(panelBlue) + footer)
	b.WriteString("\x1b[0m")
	return b.String()
}
