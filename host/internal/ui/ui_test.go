package ui

import (
	"context"
	"nelvi.host/internal/commands"
	"nelvi.host/internal/instances"
	"strings"
	"testing"
)

func TestPreviewTUIMapsSelectionToTypedReadOnlyCommands(t *testing.T) {
	for _, scope := range []string{"instances", "upgrades", "runtime"} {
		m := model{scope: scope, page: actionsPage, selected: "example", english: true}
		for index := range actions(scope) {
			m.cursor = index
			req, ok := m.selectedRequest()
			if !ok || req.Instance != "example" || req.Name != actions(scope)[index].command || req.Action != actions(scope)[index].action || req.Confirm {
				t.Fatalf("unsafe UI request: %+v", req)
			}
		}
	}
}
func TestBackNavigationMaintainsSelectionContract(t *testing.T) {
	m := model{page: resultPage, from: actionsPage, scope: "upgrades", selected: "example", result: "Update abgeschlossen", debug: "Details", instances: []instances.Instance{{ID: "example"}}}
	m.back()
	if m.page != homePage || m.scope != "" || m.selected != "" || m.result != "" || m.debug != "" {
		t.Fatal(m)
	}
}

func TestFinishedResultHasOnlyMainMenuButton(t *testing.T) {
	for _, english := range []bool{false, true} {
		m := model{page: resultPage, scope: "batch", resultSucceeded: true, result: "Update abgeschlossen", english: english}
		back, action := m.screenButtons()
		if back != "" || (english && action != "Main menu") || (!english && action != "Zum Hauptmenü") {
			t.Fatalf("unexpected finish buttons: %q / %q", back, action)
		}
		for _, details := range []bool{false, true} {
			m.details = details
			output := m.renderAt(90, 28)
			if !strings.Contains(output, action) || strings.Contains(output, "< Zurück >") || strings.Contains(output, "< Übersicht >") {
				t.Fatalf("finish screen contains a back or summary button: %s", output)
			}
		}
	}
}
func TestTUIControlsSanitizeTerminalInput(t *testing.T) {
	if got := sanitize("evil\x1b[2J\nOK"); got != "evil[2J\nOK" {
		t.Fatal(got)
	}
	if len([]rune(crop("überlanger Titel", 5))) > 5 {
		t.Fatal("not cropped")
	}
}

func TestInstallWizardReplacesOneTimeMigration(t *testing.T) {
	m := model{page: homePage, english: false}
	labels := m.labels()
	if len(labels) != 5 || labels[0] != "Neue Instanz installieren" || labels[3] != "Runtime" || labels[4] != "Sicherung wiederherstellen" {
		t.Fatalf("unexpected home menu: %v", labels)
	}
	m = model{page: homePage, cursor: 0}
	if m.activate(context.Background(), instances.Registry{}) {
		t.Fatal("install wizard exited")
	}
	if m.page != installConfigPage || m.scope != "install" {
		t.Fatalf("install wizard did not open: %+v", m)
	}
	m.installID = "example"
	m.installOrganization = "Acme"
	m.installURL = "http://localhost:8080"
	m.installCompose = true
	m.page = installFeaturesPage
	if m.activate(context.Background(), instances.Registry{}) || m.page != installConfigPage {
		t.Fatalf("missing admin choice: %+v", m)
	}
	m.page = installAdminMethodPage
	m.cursor = 1 // Browser setup, no credentials collected.
	m.activate(context.Background(), instances.Registry{})
	m.cursor = len(m.installConfigEntries()) - 1
	if m.activate(context.Background(), instances.Registry{}) || m.page != confirmPage || m.pending.Name != "install" || m.pending.Instance != "example" || m.pending.Organization != "Acme" || !m.pending.Compose || m.pending.AdminDuringInstall || m.pending.Confirm {
		t.Fatalf("invalid install confirmation: %+v", m.pending)
	}
}

func TestInstallerAdminUsesExistingSetupWithoutShowingPassword(t *testing.T) {
	m := model{page: installAdminMethodPage, scope: "install", installID: "example", installOrganization: "Acme", installURL: "http://localhost:8080", installEdition: "basic", installBuildMode: "MAIN"}
	m.activate(context.Background(), instances.Registry{})
	if m.page != installAdminUserPage || m.installInput != "admin" {
		t.Fatal("installer mode did not ask for username")
	}
	m.activate(context.Background(), instances.Registry{})
	if m.page != installAdminDisplayPage || m.installInput != "Administrator" {
		t.Fatal("display name missing")
	}
	m.activate(context.Background(), instances.Registry{})
	if m.page != installAdminPasswordPage {
		t.Fatal("password input missing")
	}
	m.installInput = "Super-Safe-Test-Password"
	if screen := m.render(); containsSecret(screen, m.installInput) {
		t.Fatal("password leaked in password screen")
	}
	m.activate(context.Background(), instances.Registry{})
	m.installInput = "Super-Safe-Test-Password"
	if screen := m.render(); containsSecret(screen, m.installInput) {
		t.Fatal("password leaked in confirmation screen")
	}
	m.activate(context.Background(), instances.Registry{})
	if m.page != installConfigPage || !m.installAdminDuring {
		t.Fatal("administrator not retained in system configuration")
	}
	m.cursor = len(m.installConfigEntries()) - 1
	m.activate(context.Background(), instances.Registry{})
	if m.page != confirmPage || !m.pending.AdminDuringInstall || m.pending.AdminUsername != "admin" || m.pending.AdminPassword != "Super-Safe-Test-Password" {
		t.Fatal("installer credentials not passed to Core bootstrap")
	}
	if containsSecret(m.render(), m.pending.AdminPassword) {
		t.Fatal("password leaked in summary")
	}
}

func containsSecret(s, secret string) bool { return secret != "" && strings.Contains(s, secret) }

func TestInstanceInspectionIsNotRawJSON(t *testing.T) {
	inst := instances.Instance{ID: "example", Engine: "dind", Status: "running"}
	got := present(map[string]any{"instance": inst, "recoveryLock": false}, commands.Request{Name: "instances", Action: "inspect"}, false)
	if !strings.Contains(got, "Docker-in-Docker") || !strings.Contains(got, "Recovery-Sperre: Nein") || strings.Contains(got, "\"schema\"") {
		t.Fatal(got)
	}
}

func TestLanguageSelectionUsesSelectedLanguageOnButtons(t *testing.T) {
	for _, tt := range []struct {
		cursor                       int
		title, prompt, back, forward string
	}{
		{0, "Nelvi · Sprache", "Sprache auswählen:", "Beenden", "Weiter"},
		{1, "Nelvi · Language", "Choose your language:", "Exit", "Continue"},
	} {
		m := model{page: languagePage, cursor: tt.cursor}
		left, right := m.screenButtons()
		if m.title() != tt.title || m.helpText() != tt.prompt || left != tt.back || right != tt.forward {
			t.Fatalf("cursor %d: title=%q, prompt=%q, buttons=%q/%q", tt.cursor, m.title(), m.helpText(), left, right)
		}
	}
}

func TestInstallWizardLeavesNativeRuntimeOffByDefault(t *testing.T) {
	m := model{page: homePage}
	m.openInstallConfiguration()
	if options := m.installOptions(); !options.NativeRuntimeDisabled || options.TerminalRuntimeDisabled {
		t.Fatalf("unexpected runtime defaults: %+v", options)
	}
	m.installSeed.NativeMode = "on"
	m.openInstallConfiguration()
	if m.installOptions().NativeRuntimeDisabled {
		t.Fatal("explicit Native Runtime selection was lost")
	}
}

func TestInstallWizardPreservesCLIOptions(t *testing.T) {
	r, err := commands.Parse([]string{"install", "--home", "/custom/nelvi", "--docker-context", "local-test", "--source-root", "/custom/source", "--release", "26.12.0.2612131", "--lang", "de", "--native-mode", "off", "--terminal-mode", "off", "--build-mode", "DEV", "--workspace-port", "9080", "--compose", "--compose-port", "9081"})
	if err != nil {
		t.Fatal(err)
	}
	m := model{page: homePage, installSeed: r}
	m.openInstallConfiguration()
	m.installID, m.installOrganization = "example", "Acme"
	m.installConfirmation()
	got := m.pending
	if m.page != confirmPage || got.Home != r.Home || got.Context != r.Context || got.SourceRoot != r.SourceRoot || got.Target != r.Target || got.Lang != r.Lang || got.NativeMode != "off" || got.TerminalMode != "off" || got.BuildMode != r.BuildMode || got.WorkspacePort != 9080 || got.ComposePort != 9081 || !got.Compose || got.Origin != "http://localhost:9080" || got.Confirm {
		t.Fatalf("CLI install options lost: %+v (result %s)", got, m.result)
	}
	m.installNativeDisabled = false
	m.installConfirmation()
	if m.pending.NativeMode != "on" || m.pending.TerminalMode != "off" || m.pending.Context != r.Context {
		t.Fatal("wizard edit did not preserve unrelated CLI options")
	}
}
