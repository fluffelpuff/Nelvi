package ui

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"nelvi.host/internal/commands"
	"nelvi.host/internal/instances"
)

// The update menu edits the typed request; the actual current configuration
// and all ownership/port admission checks remain authoritative in BatchApplySettings.
func (m *model) batchSingleConfiguration() *instances.SystemConfiguration {
	if len(m.pending.Instances) != 1 {
		return nil
	}
	for _, inst := range m.instances {
		if inst.ID == m.pending.Instances[0] {
			return inst.Configuration
		}
	}
	return nil
}

func (m *model) batchEffectiveOrigin(c *instances.SystemConfiguration) string {
	origin := m.pending.Origin
	if origin == "" {
		origin = c.PublicOrigin
	}
	if u, err := url.Parse(origin); err == nil && u.Scheme == "http" && m.pending.WorkspacePort != 0 {
		u.Host = net.JoinHostPort(u.Hostname(), strconv.Itoa(m.pending.WorkspacePort))
		origin = u.String()
	}
	return origin
}

func (m *model) batchConfigEntries() []installConfigEntry {
	keep := label("Beibehalten", "Keep", m.english)
	choice := func(value string) string {
		if value == "" {
			return keep
		}
		return value
	}
	entries := []installConfigEntry{
		{label: label("Build-Modus: ", "Build mode: ", m.english) + choice(m.pending.BuildMode), target: batchBuildModePage},
		{label: "Edition: " + choice(m.pending.Edition), target: batchEditionPage},
	}
	if c := m.batchSingleConfiguration(); c != nil {
		port := func(value, current int) string {
			if value != 0 {
				return strconv.Itoa(value)
			}
			if current != 0 {
				return fmt.Sprintf("%s (%d)", keep, current)
			}
			return label("Automatisch", "Automatic", m.english)
		}
		origin := m.batchEffectiveOrigin(c)
		workspacePort := m.pending.WorkspacePort
		if u, err := url.Parse(origin); err == nil && u.Scheme == "http" {
			effective, _ := strconv.Atoi(u.Port())
			if effective != c.WorkspacePort {
				workspacePort = effective
			}
		}
		entries = append(entries, installConfigEntry{label: label("Workspace-Adresse: ", "Workspace address: ", m.english) + origin, target: batchOriginPage},
			installConfigEntry{label: "Workspace-Port: " + port(workspacePort, c.WorkspacePort), target: batchPortPage, port: "workspace"})
		edition := m.pending.Edition
		if edition == "" {
			edition = c.Edition
		}
		if edition == "enterprise" {
			entries = append(entries, installConfigEntry{label: "Consumer-Port: " + port(m.pending.ConsumerPort, c.ConsumerPort), target: batchPortPage, port: "consumer"})
		}
		nativeEnabled := !c.NativeRuntimeDisabled
		if m.pending.NativeMode != "" {
			nativeEnabled = m.pending.NativeMode == "on"
		}
		entries = append(entries, installConfigEntry{label: "Native Runtime: " + label(map[bool]string{true: "[x] Aktiv", false: "[ ] Inaktiv"}[nativeEnabled], map[bool]string{true: "[x] Enabled", false: "[ ] Disabled"}[nativeEnabled], m.english), target: batchConfigPage, port: "native-toggle"})
		terminalEnabled := !c.TerminalRuntimeDisabled
		if m.pending.TerminalMode != "" {
			terminalEnabled = m.pending.TerminalMode == "on"
		}
		entries = append(entries, installConfigEntry{label: "Terminal Runtime: " + label(map[bool]string{true: "[x] Aktiv", false: "[ ] Inaktiv"}[terminalEnabled], map[bool]string{true: "[x] Enabled", false: "[ ] Disabled"}[terminalEnabled], m.english), target: batchConfigPage, port: "terminal-toggle"})
		enabled := c.ComposeEnabled
		if m.pending.ComposeMode != "" {
			enabled = m.pending.ComposeMode == "on"
		}
		entries = append(entries, installConfigEntry{label: "Compose: " + label(map[bool]string{true: "[x] Aktiv", false: "[ ] Inaktiv"}[enabled], map[bool]string{true: "[x] Enabled", false: "[ ] Disabled"}[enabled], m.english), target: batchConfigPage, port: "compose-toggle"})
		if enabled {
			entries = append(entries, installConfigEntry{label: "Compose-Port: " + port(m.pending.ComposePort, c.ComposePort), target: batchPortPage, port: "compose"})
		}
	}
	return append(entries, installConfigEntry{label: label("Anwenden", "Apply", m.english), target: confirmPage})
}

func (m *model) returnToBatchConfig() {
	m.page = batchConfigPage
	m.installInput, m.installPortKind = "", ""
	m.result = ""
	m.focusButton = 0
	m.cursor = m.batchConfigCursor
	if n := len(m.batchConfigEntries()); m.cursor >= n {
		m.cursor = n - 1
	}
}

func (m *model) activateBatchConfig() {
	entries := m.batchConfigEntries()
	if m.cursor < 0 || m.cursor >= len(entries) {
		return
	}
	m.batchConfigCursor = m.cursor
	entry := entries[m.cursor]
	if entry.port == "native-toggle" {
		c := m.batchSingleConfiguration()
		if c == nil {
			return
		}
		enabled := !c.NativeRuntimeDisabled
		if m.pending.NativeMode != "" {
			enabled = m.pending.NativeMode == "on"
		}
		enabled = !enabled
		if enabled == !c.NativeRuntimeDisabled {
			m.pending.NativeMode = ""
		} else if enabled {
			m.pending.NativeMode = "on"
		} else {
			m.pending.NativeMode = "off"
		}
		m.returnToBatchConfig()
		return
	}
	if entry.port == "terminal-toggle" {
		c := m.batchSingleConfiguration()
		if c == nil {
			return
		}
		enabled := !c.TerminalRuntimeDisabled
		if m.pending.TerminalMode != "" {
			enabled = m.pending.TerminalMode == "on"
		}
		enabled = !enabled
		if enabled == !c.TerminalRuntimeDisabled {
			m.pending.TerminalMode = ""
		} else if enabled {
			m.pending.TerminalMode = "on"
		} else {
			m.pending.TerminalMode = "off"
		}
		m.returnToBatchConfig()
		return
	}
	if entry.port == "compose-toggle" {
		c := m.batchSingleConfiguration()
		if c == nil {
			return
		}
		enabled := c.ComposeEnabled
		if m.pending.ComposeMode != "" {
			enabled = m.pending.ComposeMode == "on"
		}
		enabled = !enabled
		if enabled == c.ComposeEnabled {
			m.pending.ComposeMode = ""
		} else if enabled {
			m.pending.ComposeMode = "on"
		} else {
			m.pending.ComposeMode = "off"
		}
		if !enabled {
			m.pending.ComposePort = 0
		}
		m.returnToBatchConfig()
		return
	}
	m.page = entry.target
	m.cursor = 0
	m.result = ""
	m.installInput = ""
	switch entry.target {
	case batchBuildModePage:
		for i, mode := range buildModes() {
			if m.pending.BuildMode == mode {
				m.cursor = i + 1
			}
		}
	case batchEditionPage:
		if m.pending.Edition == "basic" {
			m.cursor = 1
		} else if m.pending.Edition == "enterprise" {
			m.cursor = 2
		}
	case batchOriginPage:
		m.installInput = m.batchEffectiveOrigin(m.batchSingleConfiguration())
	case batchPortPage:
		m.installPortKind = entry.port
		var port int
		switch entry.port {
		case "workspace":
			port = m.pending.WorkspacePort
		case "consumer":
			port = m.pending.ConsumerPort
		case "compose":
			port = m.pending.ComposePort
		}
		if port != 0 {
			m.installInput = strconv.Itoa(port)
		}
	case confirmPage:
		var details []string
		for _, e := range entries[:len(entries)-1] {
			details = append(details, e.label)
		}
		m.confirmSummary = fmt.Sprintf("%s: %s\nRelease: %s\n%s\n\n%s:\n%s\n\n%s", label("Zielversion", "Target version", m.english), m.pending.Target, commands.ReleaseType, strings.Join(details, "\n"), label("Ausgewählte Instanzen (aktuell)", "Selected instances (current)", m.english), m.batchConfigurationSummary(), label("Offene Updates zuerst fortsetzen; dann Änderungen anwenden.", "Resume pending updates first; then apply changes.", m.english))
	}
}

func (m *model) applyBatchText() {
	value := strings.TrimSpace(m.installInput)
	if m.page == batchOriginPage {
		if value != "" {
			edition := m.pending.Edition
			if edition == "" {
				edition = m.batchSingleConfiguration().Edition
			}
			if err := instances.ValidateWorkspaceOrigin(value, edition); err != nil {
				m.result = err.Error()
				return
			}
			value = strings.TrimRight(value, "/")
			if u, _ := url.Parse(value); u.Scheme == "http" {
				m.pending.WorkspacePort = 0
			}
		}
		m.pending.Origin = value
	} else {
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
			m.pending.WorkspacePort = port
			if port != 0 && m.pending.Origin != "" {
				if u, _ := url.Parse(m.pending.Origin); u.Scheme == "http" {
					u.Host = net.JoinHostPort(u.Hostname(), strconv.Itoa(port))
					m.pending.Origin = u.String()
				}
			}
		case "consumer":
			m.pending.ConsumerPort = port
		case "compose":
			m.pending.ComposePort = port
		}
	}
	m.returnToBatchConfig()
}
