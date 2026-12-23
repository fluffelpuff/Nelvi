package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nelvi.host/internal/backup"
	"nelvi.host/internal/commands"
	"nelvi.host/internal/instances"
)

// openBackupPage asks for the new directory that receives one instance backup.
func (m *model) openBackupPage(req commands.Request) {
	m.pending = req
	m.installInput = ""
	if home, err := os.UserHomeDir(); err == nil {
		m.installInput = filepath.Join(home, fmt.Sprintf("nelvi-backup-%s-%s", req.Instance, time.Now().UTC().Format("20060102-1504")))
	}
	m.page = backupPathPage
	m.result = ""
}

func (m *model) openRestorePage() {
	m.scope = "restore"
	m.pending = commands.Request{}
	m.installInput = ""
	m.page = restorePathPage
	m.cursor = 0
	m.result = ""
}

func (m *model) confirmBackup() {
	directory := filepath.Clean(strings.TrimSpace(m.installInput))
	if !filepath.IsAbs(directory) {
		m.result = label("Bitte einen absoluten Pfad angeben.", "Enter an absolute path.", m.english)
		return
	}
	m.pending.BackupDir = directory
	m.confirmSummary = fmt.Sprintf("%s %s\n%s\n%s\n%s",
		label("Vollständige Sicherung von", "Full backup of", m.english), m.pending.Instance, directory,
		label("Die Instanz wird angehalten, bis die Daten kopiert sind.", "The instance is stopped until its data is copied.", m.english),
		label("Die Sicherung enthält alle Zugangsdaten und Nutzerdaten unverschlüsselt.", "The backup holds all credentials and user data unencrypted.", m.english))
	m.page = confirmPage
	m.result = ""
}

// confirmRestore shows what gets replaced. Confirming that page is the consent.
func (m *model) confirmRestore(reg instances.Registry) {
	directory := filepath.Clean(strings.TrimSpace(m.installInput))
	if !filepath.IsAbs(directory) {
		m.result = label("Bitte einen absoluten Pfad angeben.", "Enter an absolute path.", m.english)
		return
	}
	found, err := backup.DescribeInstanceBackup(directory)
	if err != nil {
		m.result = err.Error()
		return
	}
	m.pending = commands.Request{Name: "instances", Action: "restore", BackupDir: directory, Home: m.installSeed.Home, Context: m.installSeed.Context, Lang: label("de", "en", m.english)}
	summary := fmt.Sprintf("%s: %s\n%s: %s\n%s: %s",
		label("Instanz", "Instance", m.english), sanitize(found.Instance),
		label("Version", "Version", m.english), sanitize(found.Release),
		label("Gesichert am", "Backed up", m.english), sanitize(found.CreatedAt))
	if existing, err := reg.Read(found.Instance); err == nil && existing.Status != instances.StatusRestoring {
		m.pending.Replace = true
		summary = label("WARNUNG: Die vorhandene Instanz wird mit allen Daten gelöscht und durch die Sicherung ersetzt.", "WARNING: The existing instance is deleted including all its data and replaced by the backup.", m.english) + "\n" + summary
	}
	m.confirmSummary = summary
	m.page = confirmPage
	m.result = ""
}

func presentInstanceBackup(m backup.InstanceManifest, req commands.Request, english bool) string {
	title := label("Sicherung erstellt", "Backup created", english)
	switch req.Action {
	case "restore":
		title = label("Instanz wiederhergestellt", "Instance restored", english)
	case "backup-verify":
		title = label("Sicherung geprüft", "Backup verified", english)
	}
	var size int64
	for _, file := range m.Files {
		size += file.Bytes
	}
	return fmt.Sprintf("%s\n%s: %s\n%s: %s\n%s: %.1f GB\n%s", title,
		label("Instanz", "Instance", english), m.Instance,
		label("Version", "Version", english), m.Release,
		label("Größe", "Size", english), float64(size)/1e9, m.Directory)
}
