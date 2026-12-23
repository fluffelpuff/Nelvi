package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nelvi.host/internal/instances"
)

func TestBackupAndRestoreAskForADirectoryAndConfirmation(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	reg := instances.Registry{Home: home}
	m := model{scope: "instances", page: actionsPage, selected: "demo", english: true}
	for i, action := range actions("instances") {
		if action.action == "backup" {
			m.cursor = i
		}
	}
	m.activate(context.Background(), reg)
	if m.page != backupPathPage || !m.installTextPage() {
		t.Fatalf("no target directory page: %+v", m.page)
	}
	m.installInput = "relative"
	m.activate(context.Background(), reg)
	if m.page != backupPathPage || m.result == "" {
		t.Fatal("relative path accepted")
	}
	m.installInput = "/backups/demo"
	m.activate(context.Background(), reg)
	if m.page != confirmPage || m.pending.BackupDir != "/backups/demo" || m.pending.Instance != "demo" || m.pending.Confirm || !strings.Contains(m.confirmSummary, "unencrypted") {
		t.Fatalf("backup confirmation: %+v", m.pending)
	}

	// Restore is reachable without any registered instance.
	m = model{page: homePage, cursor: 4, english: true}
	m.activate(context.Background(), reg)
	if m.page != restorePathPage {
		t.Fatalf("restore not reachable: %+v", m.page)
	}
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(directory, "manifest.json"), []byte(`{"schema":"nelvi.host-instance-backup/v1","instance":"demo","release":"26.12.0.2612181"}`), 0600); err != nil {
		t.Fatal(err)
	}
	m.installInput = directory
	m.activate(context.Background(), reg)
	if m.page != confirmPage || m.pending.Replace || m.pending.Action != "restore" {
		t.Fatalf("restore confirmation: %+v", m.pending)
	}
	m.back()
	if m.page != restorePathPage {
		t.Fatalf("back from confirmation: %+v", m.page)
	}
	config := filepath.Join(home, "instances", "demo", "config")
	if err = os.MkdirAll(config, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(config, "instance.json"), []byte(`{"schema":"nelvi.host-instance/v1","id":"demo","engine":"dind","status":"running","activeRelease":"26.12.0.2612181"}`), 0600); err != nil {
		t.Fatal(err)
	}
	m.installInput = directory
	m.activate(context.Background(), reg)
	if !m.pending.Replace || !strings.HasPrefix(m.confirmSummary, "WARNING") {
		t.Fatalf("replacement not announced: %q", m.confirmSummary)
	}
}
