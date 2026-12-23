package server

import (
	"context"
	"testing"

	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/store"
)

func installDiagnosticFixture(t *testing.T, s *Server) string {
	t.Helper()
	doc := nar.NewDocument(nar.FormatApp, "org.example.diagnostics", "1.0.0", "Diagnostic Test App")
	doc.Resources = []nar.Resource{nar.NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	win := nar.WindowDefinition{ID: "main", Title: "Main", UI: "ui.main", Initial: true}
	doc.App = &nar.AppSpec{Windows: []nar.WindowDefinition{win}}
	raw, err := nar.Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.narStore.InstallArtifact("diagnostics.napp", raw); err != nil {
		t.Fatal(err)
	}
	return doc.ID
}

func hasDiagnostic(checks []NARDiagnosticCheck, id, status string) bool {
	for _, c := range checks {
		if c.ID == id && c.Status == status {
			return true
		}
	}
	return false
}

func TestNARDiagnoseDetectsMissingGrant(t *testing.T) {
	dataStore := testStore(t)
	s, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), EventReplayCapacity: 32}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	admin, ok := mustContextualUserRead(t, dataStore, mustListUsers(t, dataStore)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("admin context missing")
	}
	id := installDiagnosticFixture(t, s)
	report, exists, err := s.diagnoseNARInstallation(context.Background(), admin, id)
	if err != nil || !exists {
		t.Fatalf("diagnostics missing: %v", err)
	}
	if report.Status != "blocked" || report.Failed < 2 {
		t.Fatalf("missing grant must block: %+v", report)
	}
	if !hasDiagnostic(report.Checks, "organization.access", "fail") || !hasDiagnostic(report.Checks, "window."+id+".main.ui", "pass") || !hasDiagnostic(report.Checks, "catalog.visible."+id, "fail") {
		t.Fatalf("missing failure checks: %+v", report.Checks)
	}
	if report.LaunchTested {
		t.Fatal("static probe claimed to test launch")
	}
}

func TestNARDiagnosePermissionsEnableAndResponse(t *testing.T) {
	dataStore := testStore(t)
	s, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), EventReplayCapacity: 32}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	admin, _ := mustContextualUserRead(t, dataStore, mustListUsers(t, dataStore)[0].ID, store.DefaultOrganizationID)
	id := installDiagnosticFixture(t, s)
	if _, err := dataStore.AssignOrganizationBundle(context.Background(), admin.OrganizationID, id, id, true); err != nil {
		t.Fatal(err)
	}
	result := dispatchNARTest(t, s, admin, "nar.installations.diagnose", map[string]any{"id": id})
	if !result.OK {
		t.Fatalf("diagnostics request failed: %+v", result.Error)
	}
	report, ok := result.Result.(map[string]any)["diagnostics"].(NARDiagnosticReport)
	if !ok {
		t.Fatalf("unexpected response: %+v", result.Result)
	}
	if report.Status != "attention" || report.Failed != 0 || report.Passed < 5 || !hasDiagnostic(report.Checks, "window."+id+".main.ui", "pass") || !hasDiagnostic(report.Checks, "catalog.visible."+id, "pass") {
		t.Fatalf("unexpected healthy report: %+v", report)
	}
	if report.LaunchTested {
		t.Fatal("static probe cannot claim real launch")
	}
	if _, err := s.narStore.SetEnabled(context.Background(), id, false); err != nil {
		t.Fatal(err)
	}
	disabled, _, err := s.diagnoseNARInstallation(context.Background(), admin, id)
	if err != nil || disabled.Status != "blocked" || !hasDiagnostic(disabled.Checks, "installation.enabled", "fail") {
		t.Fatalf("disabled state not detected: %+v (%v)", disabled, err)
	}
	missing := dispatchNARTest(t, s, admin, "nar.installations.diagnose", map[string]any{"id": "missing"})
	if missing.OK || missing.Error == nil || missing.Error.Code != "NAR_INSTALLATION_NOT_FOUND" {
		t.Fatalf("missing id not rejected: %+v", missing)
	}
}
