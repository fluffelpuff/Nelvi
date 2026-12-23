package ui

import (
	"bufio"
	"context"
	"fmt"
	"nelvi.host/internal/backup"
	"nelvi.host/internal/commands"
	"nelvi.host/internal/deployment"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/install"
	"nelvi.host/internal/instances"
	"nelvi.host/internal/services"
	"nelvi.host/internal/update"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

func sanitize(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 32 && r != 127 && r != '\x1b' && (r < 0x80 || utf8.ValidRune(r)) {
			b.WriteRune(r)
		}
		if r == '\n' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
func textLines(s string, max int) string {
	ls := strings.Split(sanitize(s), "\n")
	if len(ls) > max {
		ls = append(ls[:max], "…")
	}
	return strings.Join(ls, "\n")
}

func crop(s string, size int) string {
	rr := []rune(sanitize(s))
	if len(rr) > size {
		return string(rr[:size-1]) + "…"
	}
	return string(rr)
}

// The Go command registry owns every permission and Docker check.
type menuAction struct{ labelDE, labelEN, command, action string }

var instanceActions = []menuAction{
	{"Instanz anzeigen", "Inspect instance", "instances", "inspect"},
	{"Instanzstatus", "Instance status", "instances", "status"},
	{"Systemkonfiguration und Basic-Eignung prüfen", "Inspect configuration and Basic eligibility", "upgrades", "configuration"},
	{"Vollständige Sicherung erstellen", "Create full backup", "instances", "backup"},
}
var runtimeActions = []menuAction{
	{"Docker-Ownership prüfen", "Audit Docker ownership", "runtime", "audit"},
	{"Dienstestopp planen", "Plan service stop", "runtime", "plan-stop"},
	{"Dienstestart planen", "Plan service start", "runtime", "plan-start"},
	{"Dienste stoppen", "Stop services", "runtime", "stop"},
	{"Dienste starten", "Start services", "runtime", "start"},
}
var updateActions = []menuAction{
	{"Update planen", "Plan update", "upgrades", "plan"},
	{"Update durchführen", "Apply update", "upgrades", "apply"},
	{"Unterbrochenes Update fortsetzen", "Resume interrupted update", "upgrades", "resume"},
	{"Recovery-Status", "Recovery status", "upgrades", "assess"},
	{"Recovery-Diagnose", "Recovery diagnosis", "upgrades", "recovery-diagnose"},
	{"Core-Wartungsstatus", "Core maintenance status", "upgrades", "update-status"},
	{"Frontend-Diagnose", "Frontend diagnosis", "upgrades", "frontend-diagnose"},
}

func actions(scope string) []menuAction {
	switch scope {
	case "instances":
		return instanceActions
	case "runtime":
		return runtimeActions
	case "upgrades":
		return updateActions
	}
	return nil
}
func label(de, en string, english bool) string {
	if english {
		return en
	}
	return de
}

type page uint8

const (
	homePage page = iota
	pickerPage
	actionsPage
	resultPage
	confirmPage
	progressPage
	languagePage
	installIDPage
	installOrganizationPage
	installURLPage
	installFeaturesPage
	installAdminMethodPage
	installAdminUserPage
	installAdminDisplayPage
	installAdminPasswordPage
	installAdminConfirmPage
	installBuildModePage
	installEditionPage
	batchBuildModePage
	batchEditionPage
	installConfigPage
	installPortPage
	batchConfigPage
	batchPortPage
	batchOriginPage
	backupPathPage
	restorePathPage
)

type model struct {
	page                    page
	scope                   string
	selected                string
	cursor                  int
	instances               []instances.Instance
	selectedMany            map[string]bool
	result                  string
	resultSucceeded         bool
	debug                   string
	from                    page
	details                 bool
	pending                 commands.Request
	confirmSummary          string
	english                 bool
	focusButton             int
	resultScroll            int
	progress                []string
	updateView              updateProgressView
	installSeed             commands.Request
	installID               string
	installOrganization     string
	installURL              string
	installCompose          bool
	installNativeDisabled   bool
	installTerminalDisabled bool
	installBuildMode        string
	installEdition          string
	installWorkspacePort    int
	installConsumerPort     int
	installComposePort      int
	installPortKind         string
	installConfigCursor     int
	batchConfigCursor       int
	installAdminDuring      bool
	installAdminUser        string
	installAdminDisplay     string
	installAdminPassword    string
	installInput            string
	directInstall           bool
	directUpdate            bool
	drawFrame               func(*model)
}

func buildModes() []string {
	if commands.ReleaseType == "Stable" {
		return []string{"MAIN"}
	}
	return []string{"MAIN", "DEV"}
}

// The batch confirmation displays the applied registry configuration. It is
// deliberately not a live authorization and does not interfere with recovery.
func (m *model) batchConfigurationSummary() string {
	var lines []string
	for _, id := range m.pending.Instances {
		line := id
		for _, inst := range m.instances {
			if inst.ID != id {
				continue
			}
			if c := inst.Configuration; c != nil {
				line += fmt.Sprintf(" · %s · Workspace %d · Native Runtime %s · Terminal Runtime %s", c.Edition, c.WorkspacePort, map[bool]string{true: "off", false: "on"}[c.NativeRuntimeDisabled], map[bool]string{true: "off", false: "on"}[c.TerminalRuntimeDisabled])
				if c.ConsumerPort != 0 {
					line += fmt.Sprintf(" · Consumer %d", c.ConsumerPort)
				}
				if c.ComposeEnabled {
					line += fmt.Sprintf(" · Compose %d", c.ComposePort)
				}
			}
			if inst.BuildMode != "" {
				line += " · " + inst.BuildMode
			}
			break
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func (m *model) labels() []string {
	switch m.page {
	case languagePage:
		return []string{"Deutsch", "English"}
	case homePage:
		return []string{label("Neue Instanz installieren", "Install new instance", m.english), label("Update", "Update", m.english), label("Instanzen", "Instances", m.english), label("Runtime", "Runtime", m.english), label("Sicherung wiederherstellen", "Restore backup", m.english)}
	case installConfigPage:
		entries := m.installConfigEntries()
		ret := make([]string, len(entries))
		for i, e := range entries {
			ret[i] = e.label
		}
		return ret
	case installEditionPage:
		return []string{"Basic", "Enterprise"}
	case installBuildModePage:
		return buildModes()
	case batchConfigPage:
		entries := m.batchConfigEntries()
		ret := make([]string, len(entries))
		for i, e := range entries {
			ret[i] = e.label
		}
		return ret
	case batchEditionPage:
		return []string{label("Installierte Edition beibehalten", "Keep installed edition", m.english), "Basic", "Enterprise"}
	case batchBuildModePage:
		return append([]string{label("Installierten Build-Modus beibehalten", "Keep installed build mode", m.english)}, buildModes()...)
	case installFeaturesPage:
		checked := "[ ]"
		if m.installCompose {
			checked = "[x]"
		}
		return []string{checked + " Nelvi Compose"}
	case installAdminMethodPage:
		return []string{label("Während der Installation", "During installation", m.english), label("Später im Browser", "Later in browser", m.english)}
	case pickerPage:
		ret := make([]string, 0, len(m.instances))
		for _, i := range m.instances {
			v := "-"
			if i.ActiveRelease != nil {
				v = *i.ActiveRelease
				if i.BuildMode != "" {
					v += " · " + i.BuildMode
				}
			}
			if m.scope == "batch" {
				check := "[ ]"
				if m.selectedMany[i.ID] {
					check = "[x]"
				}
				ret = append(ret, fmt.Sprintf("%s %s · %s", check, i.ID, v))
			} else {
				ret = append(ret, fmt.Sprintf("%s · %s · %s", i.ID, i.Status, v))
			}
		}
		return ret
	case actionsPage:
		ret := []string{}
		for _, a := range actions(m.scope) {
			ret = append(ret, label(a.labelDE, a.labelEN, m.english))
		}
		return ret
	}
	return nil
}

// Each invocation is constructed from a typed, fixed action; no arbitrary
// Docker arguments or mutable operations are reachable through the preview UI.
func (m *model) selectedRequest() (commands.Request, bool) {
	if m.page != actionsPage {
		return commands.Request{}, false
	}
	a := actions(m.scope)
	if m.cursor < 0 || m.cursor >= len(a) || m.selected == "" {
		return commands.Request{}, false
	}
	return commands.Request{Name: a[m.cursor].command, Action: a[m.cursor].action, Instance: m.selected, Home: m.installSeed.Home, Context: m.installSeed.Context, Lang: label("de", "en", m.english)}, true
}
func (m *model) back() {
	switch m.page {
	case languagePage:
		m.page = homePage
	case installConfigPage:
		m.page = homePage
		m.scope = ""
		m.installAdminPassword = ""
		m.installSeed.AdminPassword = ""
		m.installInput = ""
		m.installAdminDuring = false
	case installIDPage, installOrganizationPage, installURLPage, installPortPage, installBuildModePage, installEditionPage, installFeaturesPage, installAdminMethodPage:
		m.returnToInstallConfig()
		return
	case batchEditionPage, batchBuildModePage, batchPortPage, batchOriginPage:
		m.returnToBatchConfig()
		return
	case batchConfigPage:
		m.page = pickerPage
		m.pending = commands.Request{}
	case installAdminUserPage, installAdminDisplayPage, installAdminPasswordPage, installAdminConfirmPage:
		m.installAdminDuring = false
		m.installAdminPassword = ""
		m.returnToInstallConfig()
		return
	case homePage:
		m.result = ""
	case backupPathPage:
		m.page = actionsPage
		m.pending = commands.Request{}
		m.installInput = ""
	case restorePathPage:
		m.page = homePage
		m.scope = ""
		m.installInput = ""
	case pickerPage:
		m.page = homePage
		m.scope = ""
		m.selected = ""
		m.selectedMany = nil
	case actionsPage:
		m.page = pickerPage
		m.selected = ""
	case resultPage:
		m.page = homePage
		m.scope = ""
		m.selected = ""
		m.selectedMany = nil
		m.result = ""
		m.debug = ""
		m.details = false
		m.resultSucceeded = false
	case confirmPage:
		if m.scope == "install" {
			m.pending = commands.Request{}
			m.confirmSummary = ""
			m.returnToInstallConfig()
			return
		} else if m.scope == "batch" {
			m.confirmSummary = ""
			m.returnToBatchConfig()
			return
		} else if m.scope == "restore" {
			m.page = restorePathPage
		} else {
			m.page = actionsPage
		}
		m.pending = commands.Request{}
		m.confirmSummary = ""
	}
	m.cursor = 0
	m.focusButton = 0
	m.resultScroll = 0
}
func (m *model) title() string {
	switch m.page {
	case resultPage:
		if !m.resultSucceeded {
			return label("Nelvi · Vorgang fehlgeschlagen", "Nelvi · Operation failed", m.english)
		}
		switch m.scope {
		case "batch", "upgrades":
			return label("Nelvi · Update abgeschlossen", "Nelvi · Update completed", m.english)
		case "install":
			return label("Nelvi · Installation abgeschlossen", "Nelvi · Installation completed", m.english)
		default:
			return label("Nelvi · Vorgang abgeschlossen", "Nelvi · Operation completed", m.english)
		}
	case languagePage:
		return label("Nelvi · Sprache", "Nelvi · Language", m.cursor == 1)
	case installConfigPage:
		return label("Nelvi · Systemkonfiguration", "Nelvi · System configuration", m.english) + " · " + commands.ReleaseType
	case installPortPage:
		return label("Installation · Host-Port", "Installation · Host port", m.english)
	case installIDPage:
		return label("Installation · Instanzname", "Installation · Instance name", m.english)
	case installOrganizationPage:
		return label("Installation · Primäre Organisation", "Installation · Primary organization", m.english)
	case installURLPage:
		return label("Installation · Öffentliche URL", "Installation · Public URL", m.english)
	case installEditionPage:
		return label("Installation · Edition", "Installation · Edition", m.english)
	case installBuildModePage:
		return label("Installation · Build-Modus", "Installation · Build mode", m.english)
	case batchConfigPage:
		return label("Update · Systemkonfiguration", "Update · System configuration", m.english)
	case batchPortPage:
		return label("Update · Host-Port", "Update · Host port", m.english)
	case batchOriginPage:
		return label("Update · Workspace-Adresse", "Update · Workspace address", m.english)
	case batchEditionPage:
		return label("Update · Edition", "Update · Edition", m.english)
	case batchBuildModePage:
		return label("Update · Build-Modus", "Update · Build mode", m.english)
	case backupPathPage:
		return label("Sicherung · Zielordner", "Backup · Target directory", m.english)
	case restorePathPage:
		return label("Wiederherstellung · Sicherungsordner", "Restore · Backup directory", m.english)
	case installFeaturesPage:
		return label("Installation · Optionale Features", "Installation · Optional features", m.english)
	case installAdminMethodPage:
		return label("Installation · Administrator einrichten", "Installation · Set up administrator", m.english)
	case installAdminUserPage:
		return label("Installation · Benutzername", "Installation · Username", m.english)
	case installAdminDisplayPage:
		return label("Installation · Anzeigename", "Installation · Display name", m.english)
	case installAdminPasswordPage:
		return label("Installation · Passwort", "Installation · Password", m.english)
	case installAdminConfirmPage:
		return label("Installation · Passwort bestätigen", "Installation · Confirm password", m.english)
	}
	if m.page == progressPage {
		if m.scope == "restore" {
			return label("Nelvi · Wiederherstellung läuft", "Nelvi · Restoring", m.english)
		}
		if m.scope == "instances" {
			return label("Nelvi · Sicherung läuft", "Nelvi · Backing up", m.english)
		}
		if m.scope == "install" {
			return label("Nelvi · Installation läuft", "Nelvi · Installing", m.english)
		}
		return label("Nelvi · Update läuft", "Nelvi · Updating", m.english)
	}
	if m.page == homePage {
		return "Nelvi · Host Manager"
	}
	switch m.scope {
	case "install":
		return label("Neue Instanz installieren", "Install new instance", m.english)
	case "batch":
		return label("Update · Instanzen wählen", "Update · select instances", m.english)
	case "instances":
		return label("Instanzen", "Instances", m.english)
	case "restore":
		return label("Sicherung wiederherstellen", "Restore backup", m.english)
	case "runtime":
		return label("Runtime", "Runtime", m.english)
	case "upgrades":
		return label("Updates / Recovery", "Update / recovery", m.english)
	case "releases":
		return label("Geprüfte Releases", "Verified releases", m.english)
	}
	return "Nelvi"
}
func (m *model) showResult(ctx context.Context, req commands.Request, from page) {
	copying := req.Name == "instances" && (req.Action == "backup" || req.Action == "restore")
	if (req.Name == "upgrades" && req.Action == "batch") || req.Name == "install" || copying {
		m.page = progressPage
		if copying {
			m.progress = []string{label("Vorgang wird vorbereitet", "Preparing", m.english)}
		} else if req.Name == "install" {
			m.progress = []string{label("Nelvi-Instanz wird eingerichtet", "Creating Nelvi instance", m.english)}
		} else {
			m.progress = []string{label("Update gestartet", "Update started", m.english)}
			m.beginUpdateProgress(req.Instances, req.Target)
		}
		m.redraw()
		req.Progress = func(step string) {
			if req.Name == "upgrades" && req.Action == "batch" {
				m.updateProgressEvent(step)
			} else {
				m.progress = append(m.progress, sanitize(step))
				if len(m.progress) > 100 {
					m.progress = m.progress[len(m.progress)-100:]
				}
			}
			m.redraw()
		}
	}
	res, err := (commands.Registry{}).Execute(ctx, req)
	if req.Name == "install" {
		m.installAdminPassword = ""
		m.installSeed.AdminPassword = ""
		m.installInput = ""
		m.pending.AdminPassword = ""
		req.AdminPassword = ""
	}
	m.debug = presentTechnical(res, req, m.english)
	m.resultSucceeded = err == nil && res.Status == "completed"
	if err != nil {
		if req.Name == "upgrades" && req.Action == "batch" {
			m.result = presentBatchError(err.Error(), m.english)
		} else {
			m.result = res.Code + ": " + err.Error()
		}
	} else {
		if req.Name == "install" {
			m.result = present(res.Data, req, m.english)
		} else if req.Name == "upgrades" && req.Action == "batch" {
			m.result = present(res.Data, req, m.english)
		} else {
			m.result = present(res.Data, req, m.english)
		}
	}
	m.page = resultPage
	m.from = from
	m.cursor = 0
	m.details = false
	m.resultScroll = 0
	m.focusButton = 0
}

// Detailed TUI output remains readable. Machine-readable JSON belongs to the
// explicit CLI --json mode, not to an interactive terminal dialog.
func presentTechnical(res commands.Result, req commands.Request, english bool) string {
	var b strings.Builder
	status := res.Status
	if status == "completed" {
		status = label("Abgeschlossen", "Completed", english)
	} else if status == "blocked" {
		status = label("Blockiert", "Blocked", english)
	}
	fmt.Fprintf(&b, "%s: %s\n%s: %s", label("Status", "Status", english), status,
		label("Ergebniscode", "Result code", english), res.Code)
	switch v := res.Data.(type) {
	case update.UpdateResult:
		writeUpdateDetails(&b, v, english)
	case []update.UpdateResult:
		for _, item := range v {
			writeUpdateDetails(&b, item, english)
		}
	case map[string]string:
		if message := v["message"]; message != "" {
			fmt.Fprintf(&b, "\n%s: %s", label("Grund", "Reason", english), message)
		}
	default:
		if description := present(res.Data, req, english); description != "" {
			fmt.Fprintf(&b, "\n\n%s", description)
		}
	}
	return b.String()
}

func writeUpdateDetails(b *strings.Builder, item update.UpdateResult, english bool) {
	phase := string(item.Phase)
	if phase == "committed" {
		phase = label("Abgeschlossen", "Completed", english)
	}
	fmt.Fprintf(b, "\n\n%s: %s\n%s: %s\n%s: %s\n%s: %s\n%s: %s",
		label("Instanz", "Instance", english), item.Instance,
		label("Von", "From", english), item.From,
		label("Nach", "To", english), item.To,
		label("Phase", "Phase", english), phase,
		label("Vorgangs-ID", "Operation ID", english), item.OperationID)
	if item.RetentionWarning != "" {
		fmt.Fprintf(b, "\n%s: %s", label("Bereinigung nicht vollständig", "Release cleanup incomplete", english), item.RetentionWarning)
	}
}

// The interactive result dialog is not a JSON console. The complete original
// CLI result remains available with D (Details) for technical diagnosis.
func presentBatchError(message string, english bool) string {
	var reason string
	switch {
	case strings.Contains(message, "VARIANT_RUNTIME_MIGRATION_REQUIRED"):
		reason = label("Die installierte Runtime unterstützt noch keine getrennten Build-Artefakte. Das Update wurde vor der Wartung gestoppt.", "The installed runtime does not yet support separate build artifacts. Update stopped before deployment.", english)
	case strings.Contains(message, "RELEASE_BUILD_MODE_CONFLICT"):
		reason = label("Der vorhandene unveränderliche Release-Speicher unterstützt noch keine parallelen Build-Varianten derselben Version.", "The immutable release store does not yet support multiple build variants of the same version.", english)
	case strings.Contains(message, "INVALID_RELEASE_BUILD_SELECTION"):
		reason = label("Dieser Release-Typ erlaubt den gewählten Build-Modus nicht.", "The selected build mode is not permitted by this release type.", english)
	case strings.Contains(message, "UPDATE_RECOVERY_ORIGINAL_") || strings.Contains(message, "UPDATE_RECOVERY_STORED_ARTIFACTS_CHANGED") || strings.Contains(message, "UPDATE_RECOVERY_CANDIDATE_INPUTS_UNAVAILABLE"):
		reason = label("Die ursprünglichen Update-Artefakte konnten nicht exakt verifiziert werden. Journal und Nutzerdaten bleiben geschützt; das neue Update wurde nicht gestartet.", "The original update artifacts could not be verified exactly. The journal and user data remain protected; the new update was not started.", english)
	case strings.Contains(message, "UPDATE_RECOVERY_"):
		reason = label("Ein vorheriges Update konnte nicht sicher fortgesetzt werden. Die ursprüngliche Transaktion bleibt gesperrt.", "A previous update could not be safely resumed. The original transaction remains locked.", english)
	case strings.Contains(message, "DIND_ENGINE_") || strings.Contains(message, "DIND_DAEMON_"):
		reason = label("Der Docker-in-Docker-Dienst der Instanz ist nicht erreichbar oder nicht eindeutig zugeordnet.", "The instance's Docker-in-Docker daemon is unavailable or cannot be verified.", english)
	case strings.Contains(message, "WARTUNGSSTATUS_") || strings.Contains(message, "WARTUNG_KONNTE_NICHT_GESTARTET_WERDEN_"):
		reason = label("Die Wartung der Instanz konnte nicht geprüft oder gestartet werden.", "The instance's maintenance state could not be checked or started.", english)
	case strings.Contains(message, "NATIVE_RUNTIME_IMAGE_BUILD_FAILED"):
		reason = label("Das Native-Runtime-Systemimage konnte nicht gebaut werden.", "The Native Runtime system image could not be built.", english)
	case strings.Contains(message, "NATIVE_GATEWAY_IMAGE_BUILD_FAILED"):
		reason = label("Das Native-Gateway-Systemimage konnte nicht gebaut werden.", "The Native Gateway system image could not be built.", english)
	case strings.Contains(message, "CONTROLLER_IMAGE_BUILD_FAILED"):
		reason = label("Das Service-Controller-Image konnte nicht gebaut werden.", "The Service Controller image could not be built.", english)
	case strings.Contains(message, "MANAGED_SERVICE_RUNTIME_IMAGE_BUILD_FAILED"):
		reason = label("Das gemeinsame Dienst-Runtime-Image konnte nicht gebaut werden.", "The shared service runtime image could not be built.", english)
	case strings.Contains(message, "NATIVE_RUNTIME_BASE_IMAGE_BUILD_FAILED"):
		reason = label("Das Native-Runtime-Basisimage konnte nicht gebaut werden.", "The Native Runtime base image could not be built.", english)
	case strings.Contains(message, "NATIVE_V2_CONTEXT_INCOMPLETE") || strings.Contains(message, "NATIVE_V2_CONTEXT_INVALID") || strings.Contains(message, "NATIVE_V2_EMBEDDED_SOURCE_MISMATCH"):
		reason = label("Der Native-Runtime-Build-Kontext ist unvollständig oder stimmt nicht mit dem Release überein.", "The Native Runtime build context is incomplete or does not match the release.", english)
	case strings.Contains(message, "RELEASE_BUILD_FEHLGESCHLAGEN"):
		reason = label("Core und Frontend konnten nicht gebaut werden.", "Core and frontend could not be built.", english)
	case strings.Contains(message, "DIND_RELEASE_TRANSFER_"):
		reason = label("Das fertige Release konnte nicht in die DinD-Instanz kopiert werden.", "The built release could not be copied into the DinD instance.", english)
	case strings.Contains(message, "UPDATE_FEHLGESCHLAGEN_"):
		reason = label("Der Versionswechsel konnte nicht abgeschlossen werden. Prüfe den Recovery-Status.", "The version switch could not finish. Check recovery status.", english)
	default:
		reason = label("Der Updatevorgang wurde nicht abgeschlossen.", "The update did not complete.", english)
	}
	return label("Update nicht abgeschlossen", "Update not completed", english) + "\n\n" + reason + "\n\n" + label("D: Technische Details anzeigen", "D: Show technical details", english)
}

func (m *model) installConfirmation() {
	if m.installBuildMode == "" {
		m.installBuildMode = "MAIN"
	}
	if m.installEdition == "" {
		m.installEdition = "basic"
	}
	options := m.installOptions()
	if err := install.ValidateDinDOptions(options); err != nil {
		m.returnToInstallConfig()
		m.result = err.Error()
		return
	}
	// Keep non-editable CLI inputs (home, Docker context, source, release,
	// etc.) while applying the current choices in the existing wizard.
	m.pending = m.installSeed
	m.pending.Name, m.pending.Action, m.pending.Confirm = "install", "", false
	m.pending.NativeMode = map[bool]string{true: "off", false: "on"}[options.NativeRuntimeDisabled]
	m.pending.TerminalMode = map[bool]string{true: "off", false: "on"}[options.TerminalRuntimeDisabled]
	m.pending.Instance, m.pending.Organization, m.pending.Origin = options.Instance, options.Organization, options.Origin
	m.pending.Compose, m.pending.BuildMode, m.pending.Edition = options.Compose, options.BuildMode, options.Edition
	m.pending.WorkspacePort, m.pending.ConsumerPort, m.pending.ComposePort = options.WorkspacePort, options.ConsumerPort, options.ComposePort
	m.pending.Lang = label("de", "en", m.english)
	m.pending.AdminDuringInstall = false
	m.pending.AdminUsername, m.pending.AdminDisplayName, m.pending.AdminPassword = "", "", ""
	compose := label("Nein", "No", m.english)
	if m.installCompose {
		compose = label("Ja", "Yes", m.english)
	}
	admin := label("Später im Browser", "Later in browser", m.english)
	if m.installAdminDuring {
		admin = label("Während der Installation", "During installation", m.english)
		m.pending.AdminDuringInstall = true
		m.pending.AdminUsername = m.installAdminUser
		m.pending.AdminDisplayName = m.installAdminDisplay
		m.pending.AdminPassword = m.installAdminPassword
	}
	m.confirmSummary = fmt.Sprintf("%s: %s\n%s: %s\n%s: %s\nWorkspace: %s\nNelvi Compose: %s\n%s: %s", label("Instanz", "Instance", m.english), m.installID, label("Primäre Organisation", "Primary organization", m.english), m.installOrganization, label("Öffentliche URL", "Public URL", m.english), m.installURL, label("immer enthalten", "always included", m.english), compose, label("Administrator", "Administrator", m.english), admin)
	m.confirmSummary += "\nRelease: " + commands.ReleaseType + " · " + m.installRelease() + "\nBuild: " + m.installBuildMode + "\nEdition: " + m.installEdition
	m.confirmSummary += "\n" + label("Workspace-/Admin-Port", "Workspace/admin port", m.english) + ": " + m.workspacePortLabel()
	if m.installEdition == "enterprise" {
		m.confirmSummary += "\nConsumer-Port: " + m.portLabel(m.installConsumerPort)
	}
	m.confirmSummary += "\nNative Runtime: " + map[bool]string{true: "off", false: "on"}[m.installNativeDisabled] + "\nTerminal Runtime: " + map[bool]string{true: "off", false: "on"}[m.installTerminalDisabled]
	if m.installCompose {
		m.confirmSummary += "\nCompose-Port: " + m.portLabel(m.installComposePort)
	}
	if strings.HasPrefix(m.installURL, "http://") {
		m.confirmSummary += "\n" + label("WARNUNG: HTTP überträgt Anmeldedaten unverschlüsselt. Bei einer Nicht-Loopback-Adresse wird der Workspace-/Admin-Port an allen IPv4-Schnittstellen veröffentlicht.", "WARNING: HTTP transmits credentials without encryption. A non-loopback address publishes the Workspace/admin port on all IPv4 interfaces.", m.english)
	}
	m.page = confirmPage
	m.cursor = 0
	m.result = ""
	m.installInput = ""
}

func (m *model) confirmAction(ctx context.Context) {
	if m.page != confirmPage {
		return
	}
	req := m.pending
	req.Confirm = true
	m.pending = commands.Request{}
	m.confirmSummary = ""
	if m.scope == "batch" {
		m.showResult(ctx, req, pickerPage)
	} else if m.scope == "install" || m.scope == "restore" {
		m.showResult(ctx, req, homePage)
	} else {
		m.showResult(ctx, req, actionsPage)
	}
}
func (m *model) activate(ctx context.Context, reg instances.Registry) bool {
	switch m.page {
	case languagePage:
		m.english = m.cursor == 1
		m.cursor = 0
		if m.directInstall {
			m.openInstallConfiguration()
		} else if m.directUpdate {
			m.scope = "batch"
			m.page = pickerPage
		} else {
			m.page = homePage
		}
		return false
	case installConfigPage:
		m.activateInstallConfig()
		if m.page == confirmPage {
			m.announceUnfinishedReplacement(reg)
		}
		return false
	case installPortPage:
		m.applyInstallPort()
		return false
	case installIDPage:
		value := strings.TrimSpace(m.installInput)
		if e := hostpath.ValidateID(value); e != nil {
			m.result = label("Instanzname: nur Kleinbuchstaben, Ziffern und Bindestriche; mit Buchstabe beginnen.", "Invalid instance ID: use lowercase letters, digits and hyphens, starting with a letter.", m.english)
			return false
		}
		if existing, e := reg.Read(value); e == nil && (existing.Status != "prepared" || existing.ActiveRelease != nil) {
			m.result = label("Dieser Instanzname ist bereits vergeben.", "Instance name already exists.", m.english)
			return false
		}
		m.installID = value
		m.returnToInstallConfig()
		return false
	case installOrganizationPage:
		value := strings.TrimSpace(m.installInput)
		if value == "" || len([]rune(value)) > 120 || strings.ContainsAny(value, "'\n\r") {
			m.result = label("Organisationsname fehlt oder enthält ungültige Zeichen.", "Invalid primary organization name.", m.english)
			return false
		}
		m.installOrganization = value
		m.returnToInstallConfig()
		return false
	case installURLPage:
		value := strings.TrimSpace(m.installInput)
		if e := instances.ValidateWorkspaceOrigin(value, m.installEdition); e != nil {
			m.result = label("Ungültige URL. HTTP benötigt einen expliziten Port.", "Invalid Workspace URL. HTTP requires an explicit port.", m.english)
			return false
		}
		m.installURL = strings.TrimRight(value, "/")
		if u, err := url.Parse(m.installURL); err == nil && u.Scheme == "http" {
			m.installWorkspacePort = 0
		}
		m.returnToInstallConfig()
		return false
	case installBuildModePage:
		modes := buildModes()
		if m.cursor < 0 || m.cursor >= len(modes) {
			return false
		}
		m.installBuildMode = modes[m.cursor]
		m.returnToInstallConfig()
		return false
	case installEditionPage:
		if m.cursor < 0 || m.cursor > 1 {
			return false
		}
		m.installEdition = []string{"basic", "enterprise"}[m.cursor]
		if m.installEdition == "basic" {
			m.installConsumerPort = 0
		}
		m.returnToInstallConfig()
		return false
	case batchConfigPage:
		m.activateBatchConfig()
		return false
	case batchPortPage, batchOriginPage:
		m.applyBatchText()
		return false
	case batchBuildModePage:
		modes := buildModes()
		if m.cursor < 0 || m.cursor > len(modes) {
			return false
		}
		m.pending.BuildMode = ""
		if m.cursor > 0 {
			m.pending.BuildMode = modes[m.cursor-1]
		}
		m.returnToBatchConfig()
		return false
	case batchEditionPage:
		if m.cursor < 0 || m.cursor > 2 {
			return false
		}
		m.pending.Edition = []string{"", "basic", "enterprise"}[m.cursor]
		edition := m.pending.Edition
		if c := m.batchSingleConfiguration(); edition == "" && c != nil {
			edition = c.Edition
		}
		if edition == "basic" {
			m.pending.ConsumerPort = 0
		}
		m.returnToBatchConfig()
		return false
	case installFeaturesPage:
		m.returnToInstallConfig()
		return false
	case installAdminMethodPage:
		m.installAdminDuring = false
		m.installAdminPassword = ""
		if m.cursor == 0 {
			m.installInput = m.installAdminUser
			if m.installInput == "" {
				m.installInput = "admin"
			}
			m.page = installAdminUserPage
		} else {
			m.returnToInstallConfig()
		}
		return false
	case installAdminUserPage:
		username := strings.TrimSpace(m.installInput)
		if username == "" || len([]rune(username)) > 120 || strings.ContainsAny(username, "\x00\r\n") {
			m.result = label("Ungültiger Benutzername.", "Invalid username.", m.english)
			return false
		}
		m.installAdminUser = username
		m.installInput = m.installAdminDisplay
		if m.installInput == "" {
			m.installInput = "Administrator"
		}
		m.page = installAdminDisplayPage
		m.result = ""
		return false
	case installAdminDisplayPage:
		display := strings.TrimSpace(m.installInput)
		if display == "" || len([]rune(display)) > 120 || strings.ContainsAny(display, "\x00\r\n") {
			m.result = label("Ungültiger Anzeigename.", "Invalid display name.", m.english)
			return false
		}
		m.installAdminDisplay = display
		m.installInput = ""
		m.page = installAdminPasswordPage
		m.result = ""
		return false
	case installAdminPasswordPage:
		if len(m.installInput) < 10 {
			m.result = label("Passwort: mindestens 10 Zeichen.", "Password: minimum 10 characters.", m.english)
			return false
		}
		m.installAdminPassword = m.installInput
		m.installInput = ""
		m.page = installAdminConfirmPage
		m.result = ""
		return false
	case installAdminConfirmPage:
		if m.installInput != m.installAdminPassword {
			m.installInput = ""
			m.result = label("Passwörter stimmen nicht überein.", "Passwords do not match.", m.english)
			return false
		}
		m.installAdminDuring = true
		m.returnToInstallConfig()
		return false
	case backupPathPage:
		m.confirmBackup()
		return false
	case restorePathPage:
		m.confirmRestore(reg)
		return false
	case homePage:
		if m.cursor == 0 {
			m.openInstallConfiguration()
			return false
		}
		if m.cursor == 4 {
			m.openRestorePage()
			return false
		}
		m.scope = map[int]string{1: "batch", 2: "instances", 3: "runtime"}[m.cursor]
		rows, err := reg.List()
		if err != nil {
			m.result = err.Error()
			return false
		}
		if len(rows) == 0 {
			m.result = label("Keine registrierte Instanz", "No registered instance", m.english)
			return false
		}
		m.instances = rows
		m.selectedMany = make(map[string]bool)
		m.cursor = 0
		m.page = pickerPage
		m.result = ""
	case pickerPage:
		if m.scope == "batch" {
			chosen := []string{}
			for _, inst := range m.instances {
				if m.selectedMany[inst.ID] {
					chosen = append(chosen, inst.ID)
				}
			}
			if len(chosen) == 0 {
				m.result = label("Mindestens eine Instanz mit Leertaste auswählen.", "Select at least one instance with Space.", m.english)
				return false
			}
			bin, e := os.Executable()
			if e != nil {
				m.result = e.Error()
				return false
			}
			version, e := os.ReadFile(filepath.Join(filepath.Dir(filepath.Dir(bin)), "VERSION"))
			if e != nil {
				m.result = e.Error()
				return false
			}
			m.pending = commands.Request{Name: "upgrades", Action: "batch", Instances: chosen, Target: strings.TrimSpace(string(version)), Home: m.installSeed.Home, Context: m.installSeed.Context, Lang: label("de", "en", m.english)}
			m.batchConfigCursor = 0
			m.returnToBatchConfig()
			return false
		}
		if m.cursor >= 0 && m.cursor < len(m.instances) {
			m.selected = m.instances[m.cursor].ID
			m.cursor = 0
			m.page = actionsPage
			m.result = ""
		}
	case actionsPage:
		req, ok := m.selectedRequest()
		if !ok {
			m.result = "Invalid selection"
			return false
		}
		if req.Name == "instances" && req.Action == "backup" {
			m.openBackupPage(req)
			return false
		}
		if req.Name == "upgrades" && (req.Action == "plan" || req.Action == "apply" || req.Action == "resume") {
			if req.Action == "resume" {
				assessment, e := update.Assess(reg, req.Instance)
				if e != nil || !assessment.Locked || assessment.Action != "resume" {
					m.result = label("Keine wiederaufnehmbare Go-Transaktion", "No resumable Go transaction", m.english)
					return false
				}
				inst, e := reg.Read(req.Instance)
				if e != nil {
					m.result = e.Error()
					return false
				}
				inner, e := (engine.Client{Context: req.Context}).ForInstance(ctx, reg.Home, inst)
				if e != nil {
					m.result = e.Error()
					return false
				}
				daemon, e := inner.Daemon(ctx)
				if e != nil {
					m.result = label("Docker nicht erreichbar", "Docker unavailable", m.english)
					return false
				}
				req.ExpectedDaemon = daemon
				m.pending = req
				m.confirmSummary = fmt.Sprintf("%s\n%s → %s\n%s: %s\nDocker: %s\n%s",
					label("Recovery der ursprünglichen Transaktion", "Resume original transaction", m.english), assessment.From, assessment.To,
					label("Phase", "Phase", m.english), assessment.Phase, daemon, label("J Bestätigen", "Y confirm", m.english))
				m.page = confirmPage
				return false
			}
			inst, e := reg.Read(req.Instance)
			if e != nil || inst.ActiveRelease == nil {
				m.result = label("Keine aktive Version", "No active release", m.english)
				return false
			}
			releases, e := update.ListReleases(reg.Home)
			if e != nil {
				m.result = e.Error()
				return false
			}
			for _, release := range releases {
				newer, e := update.IsNewerRelease(release.Version, *inst.ActiveRelease)
				installedMode, _ := update.ResolveBuildMode(inst.BuildMode)
				candidateMode, _ := update.ResolveBuildMode(release.BuildMode)
				if release.Verified && e == nil && newer && installedMode == candidateMode && (req.Target == "" || release.Version > req.Target) {
					req.Target = release.Version
				}
			}
			if req.Target == "" {
				m.result = label("Kein neueres, geprüftes Release vorhanden", "No newer verified release available", m.english)
				return false
			}
			inner, e := (engine.Client{Context: req.Context}).ForInstance(ctx, reg.Home, inst)
			if e != nil {
				m.result = e.Error()
				return false
			}
			req.BuildMode = inst.BuildMode
			ref, e := update.ReleaseArtifact(req.Target, req.BuildMode)
			if e != nil {
				m.result = e.Error()
				return false
			}
			plan, e := update.PlanUpgrade(ctx, reg, inner, req.Instance, ref)
			if e != nil {
				m.result = e.Error()
				return false
			}
			if req.Action == "plan" {
				m.result = fmt.Sprintf("%s → %s\n%s: %v\n%s: %s", plan.From, plan.To,
					label("Bereit", "Ready", m.english), plan.Ready, label("Blocker", "Blockers", m.english), strings.Join(plan.Blockers, ", "))
				return false
			}
			if !plan.Ready {
				m.result = strings.Join(plan.Blockers, ", ")
				return false
			}
			daemon, e := inner.Daemon(ctx)
			if e != nil {
				m.result = e.Error()
				return false
			}
			req.ExpectedDaemon = daemon
			m.pending = req
			m.confirmSummary = fmt.Sprintf("%s\n%s → %s\nDocker: %s\n%s\n%s", label("Offline-Update", "Offline update", m.english), plan.From, plan.To, daemon,
				label("Dienstestopp und Releasewechsel; Core-Nacharbeiten", "Service stop and release switch; Core finalization", m.english),
				label("J Bestätigen", "Y confirm", m.english))
			m.page = confirmPage
			return false
		}
		if req.Name == "runtime" && (req.Action == "start" || req.Action == "stop") {
			planAction := "plan-" + req.Action
			planned, err := (commands.Registry{}).Execute(ctx, commands.Request{Name: "runtime", Action: planAction, Instance: req.Instance, Home: req.Home, Context: req.Context})
			if err != nil {
				m.result = planned.Code + ": " + err.Error()
				return false
			}
			plan, valid := planned.Data.(services.Planned)
			if !valid || len(plan.Blocked) > 0 || plan.DaemonID == "" {
				m.result = label("Docker-Vorprüfung blockiert", "Docker preflight blocked", m.english)
				return false
			}
			req.ExpectedDaemon = plan.DaemonID
			m.pending = req
			m.confirmSummary = fmt.Sprintf("%s: %s\nDocker: %s\nProject: %s\nServices: %d\n%s", label("Aktion", "Action", m.english), req.Action, plan.DaemonID, plan.Project, len(plan.Services), label("Zum Bestätigen J drücken.", "Press Y to confirm.", m.english))
			m.page = confirmPage
			m.cursor = 0
			return false
		}
		// Read-only commands use the same typed registry as CLI operations.
		m.showResult(ctx, req, actionsPage)
	}
	return false
}
func inputReady(reader *bufio.Reader) bool { return reader.Buffered() > 0 || ttyBytesAvailable() }

const upKey rune = 0x10001
const downKey rune = 0x10002

func readKey(reader *bufio.Reader) (rune, error) {
	c, _, err := reader.ReadRune()
	if err != nil {
		return 0, err
	}
	if c == 27 && inputReady(reader) {
		next, _ := reader.Peek(1)
		if len(next) == 1 && next[0] == '[' {
			_, _, _ = reader.ReadRune()
			key, _, e := reader.ReadRune()
			if e != nil {
				return 27, nil
			}
			switch key {
			case 'A':
				return upKey, nil
			case 'B':
				return downKey, nil
			case 'D':
				return 8, nil
			case 'C':
				return '\t', nil
			}
		}
	}
	return c, nil
}
func Run(ctx context.Context, req commands.Request) error { return run(ctx, req, false) }

// RunUpdate opens the same multi-instance picker directly from ./nelvi.sh update.
func RunUpdate(ctx context.Context, lang string) error {
	return run(ctx, commands.Request{Lang: lang}, true)
}
func RunInstall(ctx context.Context, req commands.Request) error { return runWithInstall(ctx, req) }
func runWithInstall(ctx context.Context, req commands.Request) error {
	return runMode(ctx, req, false, true)
}

func run(ctx context.Context, req commands.Request, directUpdate bool) error {
	return runMode(ctx, req, directUpdate, false)
}
func runMode(ctx context.Context, req commands.Request, directUpdate, directInstall bool) error {
	home, err := hostpath.Home(req.Home)
	if err != nil {
		return err
	}
	reg := instances.Registry{Home: home}
	restore, err := rawInput()
	if err != nil {
		return err
	}
	defer restore()
	fmt.Print("\x1b[?1049h\x1b[?25l")
	defer fmt.Print("\x1b[0m\x1b[?25h\x1b[?1049l")
	m := model{english: req.Lang == "en", page: languagePage, directInstall: directInstall, directUpdate: directUpdate, installSeed: req}
	if m.english {
		m.cursor = 1
	}
	if directUpdate {
		rows, e := reg.List()
		if e != nil {
			return e
		}
		if len(rows) == 0 {
			return fmt.Errorf("keine registrierten Instanzen vorhanden")
		}
		m.instances = rows
		m.selectedMany = make(map[string]bool)
		m.scope = "batch"
	}
	painter := newTerminalPainter()
	defer painter.close()
	m.drawFrame = painter.draw
	reader := bufio.NewReader(os.Stdin)
	for {
		m.redraw()
		labels := m.labels()
		key, e := readKey(reader)
		if e != nil {
			return e
		}
		if m.installTextPage() {
			switch key {
			case 27:
				m.back()
			case 8, 127:
				chars := []rune(m.installInput)
				if len(chars) > 0 {
					m.installInput = string(chars[:len(chars)-1])
				}
			case '\r', '\n':
				m.activate(ctx, reg)
			case upKey, downKey:
			default:
				if key >= 32 && key <= 0x10ffff && len([]rune(m.installInput)) < 300 {
					m.installInput += string(key)
				}
			}
			continue
		}
		switch key {
		case ' ':
			if m.page == installFeaturesPage {
				m.installCompose = !m.installCompose
				if !m.installCompose {
					m.installComposePort = 0
				}
				m.result = ""
			}
			if m.scope == "batch" && m.page == pickerPage && m.cursor >= 0 && m.cursor < len(m.instances) {
				id := m.instances[m.cursor].ID
				m.selectedMany[id] = !m.selectedMany[id]
				m.result = ""
			}
		case 3:
			return nil
		case 'q', 'Q':
			if m.page == resultPage {
				m.back()
				continue
			}
			return nil
		case 'h', 'H':
			m.result = label("Instanzoperationen und Updates erfordern Docker-Vorprüfung und Bestätigung.", "Service changes and updates require a Docker preflight and confirmation.", m.english)
		case 'y', 'Y', 'J':
			m.confirmAction(ctx)
		case 27, 8:
			if m.page == languagePage {
				return nil
			}
			m.back()
		case '\t':
			if m.page == resultPage {
				m.focusButton = 2
			} else if m.page != progressPage {
				m.focusButton = (m.focusButton + 1) % 3
				if m.page == confirmPage && m.focusButton == 0 {
					m.focusButton = 1
				}
			}
		case 'k', upKey:
			m.focusButton = 0
			if m.page == resultPage && m.resultScroll > 0 {
				m.resultScroll--
			} else if len(labels) > 0 {
				m.cursor = (m.cursor + len(labels) - 1) % len(labels)
			}
		case 'j', downKey:
			m.focusButton = 0
			if m.page == resultPage {
				m.resultScroll++
			} else if len(labels) > 0 {
				m.cursor = (m.cursor + 1) % len(labels)
			}
		case 'd', 'D':
			if m.page == resultPage {
				m.details = !m.details
				m.resultScroll = 0
			}
		case '\r', '\n':
			if m.page == resultPage {
				m.back()
				continue
			}
			switch m.focusButton {
			case 1:
				if m.page == languagePage {
					return nil
				}
				if m.page == homePage {
					return nil
				}
				m.back()
			case 2:
				if m.page == confirmPage {
					m.confirmAction(ctx)
				} else if m.activate(ctx, reg) {
					return nil
				}
			default:
				if m.page == confirmPage {
					m.confirmAction(ctx)
				} else if m.activate(ctx, reg) {
					return nil
				}
			}
			m.focusButton = 0
		}
	}
}

// The normal screen shows operator facts, not serialized JSON; D opens
// bounded machine-readable detail. It never interprets response strings as
// terminal escape sequences (sanitize/textLines handle untrusted input).
func present(data any, req commands.Request, english bool) string {
	yes := label("Ja", "Yes", english)
	no := label("Nein", "No", english)
	answer := func(v bool) string {
		if v {
			return yes
		}
		return no
	}
	switch v := data.(type) {
	case backup.InstanceManifest:
		return presentInstanceBackup(v, req, english)
	case instances.Instance:
		current := "-"
		if v.ActiveRelease != nil {
			current = *v.ActiveRelease
		}
		return fmt.Sprintf("ID: %s\nEngine: %s\nRegistry: %s\nRelease: %s", v.ID, v.Engine, v.Status, current)
	case []instances.Instance:
		return fmt.Sprintf(label("Registrierte Instanzen: %d", "Registered instances: %d", english), len(v))
	case map[string]any:
		if inst, ok := v["instance"].(instances.Instance); ok {
			current := "-"
			if inst.ActiveRelease != nil {
				current = *inst.ActiveRelease
			}
			locked, _ := v["recoveryLock"].(bool)
			engineName := inst.Engine
			if engineName == "dind" {
				engineName = "Docker-in-Docker"
			}
			state := inst.Status
			if state == "running" {
				state = label("Läuft", "Running", english)
			}
			return fmt.Sprintf("%s: %s\nEngine: %s\n%s: %s\n%s: %s\n%s: %s", label("Instanz", "Instance", english), inst.ID, engineName, label("Status", "Status", english), state, label("Version", "Version", english), current, label("Recovery-Sperre", "Recovery lock", english), answer(locked))
		}
	case []map[string]any:
		if req.Name == "instances" && req.Action == "status" {
			var b strings.Builder
			for _, inst := range v {
				fmt.Fprintf(&b, "%s: %v\nEngine: %v\n%s: %v\n%s: %v\n%s: %s\n\n",
					label("Instanz", "Instance", english), inst["id"], inst["engine"],
					label("Status", "Status", english), inst["registryState"],
					label("Version", "Version", english), valueOrDash(inst["activeRelease"]),
					label("Recovery-Sperre", "Recovery lock", english), answer(inst["recoveryLock"] == true))
			}
			return strings.TrimSpace(b.String())
		}
	case install.DinDResult:
		admin := label("Später im Browser", "Later in browser", english)
		switch v.AdminSetup {
		case "created":
			admin = label("Erstellt – Anmeldung im Workspace möglich", "Created – you can sign in to Workspace", english)
		case "browser-fallback":
			admin = label("Nicht erstellt – Ersteinrichtung im Browser erforderlich", "Not created – browser setup required", english)
		}
		message := fmt.Sprintf("%s\n\n%s: %s\n%s: %s\n%s: %s\n%s: %s\n%s: %s", label("Installation abgeschlossen", "Installation completed", english),
			label("Instanz", "Instance", english), v.Instance,
			label("Primäre Organisation", "Primary organization", english), v.Organization,
			label("Workspace", "Workspace", english), v.Origin,
			label("Version", "Version", english), v.Release,
			label("Administrator", "Administrator", english), admin)
		message += "\nBuild: " + v.BuildMode + "\nEdition: " + v.Edition + "\nNative Runtime: " + answer(!v.NativeRuntimeDisabled) + "\nTerminal Runtime: " + answer(!v.TerminalRuntimeDisabled)
		if v.ConsumerPort != 0 {
			message += fmt.Sprintf("\n%s: 127.0.0.1:%d\n%s", label("Consumer-HTTPS-Upstream", "Consumer HTTPS upstream", english), v.ConsumerPort, label("Verifizierte Domain und TLS-Reverse-Proxy erforderlich.", "Verified domain and TLS reverse proxy required.", english))
		}
		if v.AdminSetup != "created" {
			message += "\n" + label("Einrichtungsschlüssel in:", "Setup token in:", english) + "\n" + v.SetupTokenFile
		}
		if v.AdminError != "" {
			message += "\n" + label("Grund:", "Reason:", english) + " " + v.AdminError
		}
		if v.CleanupWarning != "" {
			message += "\n" + label("Bereinigung ausstehend:", "Cleanup pending:", english) + " " + v.CleanupWarning
		}
		return message
	case []update.Release:
		var b strings.Builder
		fmt.Fprintf(&b, label("Releases: %d\n", "Releases: %d\n", english), len(v))
		for _, r := range v {
			status := label("geprüft", "verified", english)
			if !r.Verified {
				status = label("UNGÜLTIG", "INVALID", english)
			}
			fmt.Fprintf(&b, "%s · %s · %s · %s\n", r.Version, r.ReleaseType, r.BuildMode, status)
		}
		return b.String()
	case update.ConfigurationObservation:
		c := v.Configuration
		return fmt.Sprintf("%s: %s\nRelease: %s\nBuild: %s\nEdition: %s\n%s: %s\n%s: %d\n%s: %d\n%s: %s (%d)\nNative Runtime: %s\nTerminal Runtime: %s\n%s: %d\n%s: %s\n%s",
			label("Instanz", "Instance", english), v.Instance, v.ActiveRelease, v.BuildMode, c.Edition,
			label("Workspace-Adresse", "Workspace address", english), c.PublicOrigin,
			label("Workspace-/Admin-Port", "Workspace/admin port", english), c.WorkspacePort,
			label("Consumer-Port (0 = aus)", "Consumer port (0 = off)", english), c.ConsumerPort,
			"Compose", answer(c.ComposeEnabled), c.ComposePort, answer(!c.NativeRuntimeDisabled), answer(!c.TerminalRuntimeDisabled),
			label("Organisationen", "Organizations", english), v.EditionState.OrganizationCount,
			label("Basic-Datenvoraussetzung erfüllt", "Basic data prerequisite satisfied", english), answer(v.EditionState.BasicAllowed),
			label("Momentaufnahme; keine Konfigurationsänderung.", "Point-in-time observation; no configuration change.", english))
	case update.UpdateResult:
		return fmt.Sprintf("%s\n%s → %s\n%s: %s\n%s: %s", v.Instance, v.From, v.To, label("Phase", "Phase", english), v.Phase, label("Transaktion", "Transaction", english), v.OperationID)
	case []update.UpdateResult:
		var b strings.Builder
		fmt.Fprintln(&b, label("Update abgeschlossen", "Update completed", english))
		for _, item := range v {
			if item.AlreadyCurrent {
				fmt.Fprintf(&b, "\n%s\n%s: %s\n", item.Instance, label("Bereits aktuell", "Already current", english), item.To)
				continue
			}
			fmt.Fprintf(&b, "\n%s\n%s → %s\n", item.Instance, item.From, item.To)
		}
		return strings.TrimSpace(b.String())
	case update.Assessment:
		return fmt.Sprintf("%s\n%s: %s\n%s: %s\n%s: %s", v.Instance, label("Recovery-Sperre", "Recovery lock", english), answer(v.Locked), label("Phase", "Phase", english), v.Phase, label("Aktion", "Action", english), v.Action)
	case update.Diagnosis:
		return fmt.Sprintf("%s\nCore/Frontend Release: %s\nNginx: %s\n%s: %s", v.Instance, v.Release, v.NginxServedVersion, label("Bereit", "Ready", english), answer(v.Ready))
	case update.RecoveryReport:
		message := fmt.Sprintf("%s\n%s: %s\n%s: %s\n%s: %d", v.Instance, label("Recovery-Sperre", "Recovery lock", english), answer(v.Locked), label("Aktion", "Action", english), v.Action, label("Blockaden", "Blockers", english), len(v.Blockers))
		if p := v.ConfigurationCutover; p != nil {
			message += fmt.Sprintf("\nEdition: %s → %s\nWorkspace: %s → %s\nWorkspace-Port: %d → %d\nConsumer-Port: %d → %d\nCompose-Port: %d → %d", p.Source.Edition, p.Target.Edition, p.Source.PublicOrigin, p.Target.PublicOrigin, p.Source.WorkspacePort, p.Target.WorkspacePort, p.Source.ConsumerPort, p.Target.ConsumerPort, p.Source.ComposePort, p.Target.ComposePort)
			message += "\nCompose: " + answer(p.Source.ComposeEnabled) + " → " + answer(p.Target.ComposeEnabled)
			message += "\nNative Runtime: " + answer(!p.Source.NativeRuntimeDisabled) + " → " + answer(!p.Target.NativeRuntimeDisabled)
			message += "\nTerminal Runtime: " + answer(!p.Source.TerminalRuntimeDisabled) + " → " + answer(!p.Target.TerminalRuntimeDisabled)
			if v.ConfigurationCommitted != nil {
				message += "\n" + label("Konfiguration übernommen", "Configuration committed", english) + ": " + answer(*v.ConfigurationCommitted)
			}
		}
		return message
	case deployment.Status:
		return fmt.Sprintf("%s\nCore: %s\nUpdate: %s\nPhase: %s", v.Instance, v.CoreVersion, v.OperationID, v.Phase)
	case engine.Ownership:
		return fmt.Sprintf("%s\nDocker: %s\nProjekt: %s\n%s: %s", v.Instance, v.DaemonID, v.Project, label("Ownership geprüft", "Ownership verified", english), answer(v.Verified))
	case services.Planned:
		return fmt.Sprintf("%s\nDocker: %s\nProjekt: %s\n%s: %d", v.Instance, v.DaemonID, v.Project, label("Betroffene Dienste", "Affected services", english), len(v.Services))
	case services.Journal:
		return fmt.Sprintf("%s\n%s: %s\nDocker: %s\n%s: %s", v.Instance, label("Aktion", "Action", english), v.Action, v.DaemonID, label("Status", "Status", english), v.Phase)
	default:
		// Unsupported data types remain available on the diagnostic screen.
		return label("Befehl abgeschlossen. D für technische Details.", "Command completed. D for technical details.", english)
	}
	return label("Befehl abgeschlossen. D für technische Details.", "Command completed. D for technical details.", english)
}

func valueOrDash(v any) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprint(v)
}
