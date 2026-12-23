package ui

import (
	"net"
	"net/url"
	"strconv"
	"strings"

	"nelvi.host/internal/commands"
	"nelvi.host/internal/install"
)

// The overview uses the same typed installer options as CLI. Subdialogs edit
// one field and return to the overview; no additional configuration store.
type installConfigEntry struct {
	label  string
	target page
	port   string
}

func (m *model) installTextPage() bool {
	switch m.page {
	case backupPathPage, restorePathPage, batchPortPage, batchOriginPage, installIDPage, installOrganizationPage, installURLPage, installPortPage, installAdminUserPage, installAdminDisplayPage, installAdminPasswordPage, installAdminConfirmPage:
		return true
	}
	return false
}

func (m *model) openInstallConfiguration() {
	m.scope = "install"
	m.installID, m.installOrganization, m.installURL = "", "", "http://localhost:8080"
	m.installEdition, m.installBuildMode = "basic", "MAIN"
	m.installWorkspacePort, m.installConsumerPort, m.installComposePort = 0, 0, 0
	m.installCompose, m.installAdminDuring, m.installNativeDisabled, m.installTerminalDisabled = false, false, false, false
	m.installAdminUser, m.installAdminDisplay, m.installAdminPassword = "", "", ""
	seed := m.installSeed
	m.installID, m.installOrganization = seed.Instance, seed.Organization
	if seed.Origin != "" {
		m.installURL = seed.Origin
	} else if seed.WorkspacePort != 0 {
		m.installURL = "http://localhost:" + strconv.Itoa(seed.WorkspacePort)
	}
	if seed.Edition != "" {
		m.installEdition = seed.Edition
	}
	if seed.BuildMode != "" {
		m.installBuildMode = seed.BuildMode
	}
	m.installWorkspacePort, m.installConsumerPort, m.installComposePort = seed.WorkspacePort, seed.ConsumerPort, seed.ComposePort
	m.installCompose = seed.Compose
	// The experimental Native Runtime is opt-in; Terminal Runtime is opt-out.
	m.installNativeDisabled, m.installTerminalDisabled = seed.NativeMode != "on", seed.TerminalMode == "off"
	m.installAdminDuring = seed.AdminDuringInstall
	m.installAdminUser, m.installAdminDisplay, m.installAdminPassword = seed.AdminUsername, seed.AdminDisplayName, seed.AdminPassword
	m.installConfigCursor = 0
	m.returnToInstallConfig()
}

func (m *model) returnToInstallConfig() {
	m.page = installConfigPage
	m.installInput = ""
	m.installPortKind = ""
	m.cursor = m.installConfigCursor
	if n := len(m.installConfigEntries()); m.cursor >= n {
		m.cursor = n - 1
	}
	m.focusButton = 0
	m.result = ""
}

func (m *model) portLabel(port int) string {
	if port == 0 {
		return label("Automatisch", "Automatic", m.english)
	}
	return strconv.Itoa(port)
}

func (m *model) workspacePortLabel() string {
	if u, err := url.Parse(m.installURL); err == nil && u.Scheme == "http" && u.Port() != "" {
		return u.Port()
	}
	return m.portLabel(m.installWorkspacePort)
}

func (m *model) installRelease() string {
	if m.installSeed.Target != "" {
		return m.installSeed.Target
	}
	return commands.Version
}

func (m *model) installConfigEntries() []installConfigEntry {
	display := func(s string) string {
		if s == "" {
			return label("Nicht gesetzt", "Not set", m.english)
		}
		return s
	}
	compose := "[ ] Nelvi Compose"
	if m.installCompose {
		compose = "[x] Nelvi Compose"
	}
	admin := label("Später im Browser", "Later in browser", m.english)
	if m.installAdminDuring {
		admin = label("Während der Installation", "During installation", m.english) + " (" + m.installAdminUser + ")"
	}
	workspaceName := label("Workspace-Port", "Workspace port", m.english)
	if m.installEdition == "enterprise" {
		workspaceName = label("Admin-Workspace-Port", "Admin Workspace port", m.english)
	}
	entries := []installConfigEntry{
		{label: label("Edition", "Edition", m.english) + ": " + display(m.installEdition), target: installEditionPage},
		{label: label("Build-Modus", "Build mode", m.english) + ": " + display(m.installBuildMode) + " · " + m.installRelease(), target: installBuildModePage},
		{label: label("Instanz", "Instance", m.english) + ": " + display(m.installID), target: installIDPage},
		{label: label("Primäre Organisation", "Primary organization", m.english) + ": " + display(m.installOrganization), target: installOrganizationPage},
		{label: label("Workspace-Adresse", "Workspace address", m.english) + ": " + display(m.installURL), target: installURLPage},
		{label: workspaceName + ": " + m.workspacePortLabel(), target: installPortPage, port: "workspace"},
	}
	if m.installEdition == "enterprise" {
		entries = append(entries, installConfigEntry{label: "Consumer-Port: " + m.portLabel(m.installConsumerPort), target: installPortPage, port: "consumer"})
	}
	native := "[x] Native Runtime"
	if m.installNativeDisabled {
		native = "[ ] Native Runtime"
	}
	terminal := "[x] Terminal Runtime"
	if m.installTerminalDisabled {
		terminal = "[ ] Terminal Runtime"
	}
	entries = append(entries, installConfigEntry{label: native, target: installConfigPage, port: "native-toggle"}, installConfigEntry{label: terminal, target: installConfigPage, port: "terminal-toggle"}, installConfigEntry{label: compose, target: installFeaturesPage})
	if m.installCompose {
		entries = append(entries, installConfigEntry{label: "Compose-Port: " + m.portLabel(m.installComposePort), target: installPortPage, port: "compose"})
	}
	entries = append(entries, installConfigEntry{label: label("Administrator", "Administrator", m.english) + ": " + admin, target: installAdminMethodPage}, installConfigEntry{label: label("Installieren", "Install", m.english), target: confirmPage})
	return entries
}

func (m *model) installOptions() install.DinDOptions {
	p := install.DinDOptions{Instance: m.installID, Organization: m.installOrganization, Origin: m.installURL, Edition: m.installEdition, BuildMode: m.installBuildMode, Compose: m.installCompose, NativeRuntimeDisabled: m.installNativeDisabled, TerminalRuntimeDisabled: m.installTerminalDisabled, WorkspacePort: m.installWorkspacePort, ConsumerPort: m.installConsumerPort, ComposePort: m.installComposePort, Root: m.installSeed.SourceRoot, Release: m.installSeed.Target, Context: m.installSeed.Context}
	if m.installAdminDuring {
		p.Admin = &install.InitialAdmin{Username: m.installAdminUser, DisplayName: m.installAdminDisplay, Password: m.installAdminPassword}
	}
	return p
}

func (m *model) activateInstallConfig() {
	entries := m.installConfigEntries()
	if m.cursor < 0 || m.cursor >= len(entries) {
		return
	}
	m.installConfigCursor = m.cursor
	entry := entries[m.cursor]
	if entry.port == "native-toggle" {
		m.installNativeDisabled = !m.installNativeDisabled
		m.returnToInstallConfig()
		return
	}
	if entry.port == "terminal-toggle" {
		m.installTerminalDisabled = !m.installTerminalDisabled
		m.returnToInstallConfig()
		return
	}
	if entry.target == confirmPage {
		m.installConfirmation()
		return
	}
	m.page = entry.target
	m.cursor = 0
	m.result = ""
	m.installInput = ""
	switch entry.target {
	case installEditionPage:
		if m.installEdition == "enterprise" {
			m.cursor = 1
		}
	case installBuildModePage:
		for i, mode := range buildModes() {
			if mode == m.installBuildMode {
				m.cursor = i
				break
			}
		}
	case installIDPage:
		m.installInput = m.installID
	case installOrganizationPage:
		m.installInput = m.installOrganization
	case installURLPage:
		m.installInput = m.installURL
	case installAdminMethodPage:
		if !m.installAdminDuring {
			m.cursor = 1
		}
	case installPortPage:
		m.installPortKind = entry.port
		port := 0
		switch entry.port {
		case "workspace":
			port = m.installWorkspacePort
			if u, err := url.Parse(m.installURL); err == nil && u.Scheme == "http" {
				port, _ = strconv.Atoi(u.Port())
			}
		case "consumer":
			port = m.installConsumerPort
		case "compose":
			port = m.installComposePort
		}
		if port != 0 {
			m.installInput = strconv.Itoa(port)
		}
	}
}

func (m *model) applyInstallPort() {
	value := strings.TrimSpace(m.installInput)
	port := 0
	if value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 65535 {
			m.result = label("Ungültiger Host-Port (1–65535).", "Invalid host port (1–65535).", m.english)
			return
		}
		port = n
	}
	switch m.installPortKind {
	case "workspace":
		if u, err := url.Parse(m.installURL); err == nil && u.Scheme == "http" {
			// HTTP public origin and published port must always agree.
			if port == 0 {
				m.result = label("HTTP benötigt einen expliziten Port.", "HTTP requires an explicit port.", m.english)
				return
			}
			u.Host = net.JoinHostPort(u.Hostname(), strconv.Itoa(port))
			m.installURL = u.String()
			m.installWorkspacePort = 0
		} else {
			m.installWorkspacePort = port
		}
	case "consumer":
		m.installConsumerPort = port
	case "compose":
		m.installComposePort = port
	default:
		return
	}
	m.returnToInstallConfig()
}
