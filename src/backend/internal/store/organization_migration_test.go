package store

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRC104LegacyOrganizationAssignmentFieldMigratesAndReports(t *testing.T) {
	sourceDir := t.TempDir()
	source, _, err := Open(sourceDir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, err := source.CreateOrganization(context.Background(), "Legacy Target", "legacy-target")
	if err != nil {
		t.Fatal(err)
	}
	user, err := source.CreateUser(context.Background(), "legacy-user", "Legacy User", "user", "LegacyUserPass123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := source.SetOrganizationAssignment(context.Background(), org.ID, user.ID, "member", nil); err != nil {
		t.Fatal(err)
	}

	if err := source.mu.AcquireRead(context.Background()); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(source.data)
	assignmentCount := len(source.data.OrganizationAssignments)
	source.mu.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	doc["organizationMemberships"] = doc["organizationAssignments"]
	delete(doc, "organizationAssignments")
	legacyRaw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}

	targetDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(targetDir, "nelvi-state.json"), legacyRaw, 0600); err != nil {
		t.Fatal(err)
	}
	migrated, _, err := Open(targetDir, "", "")
	if err != nil {
		t.Fatal(err)
	}
	report, err := migrated.OrganizationMigrationReport(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !report.Applied || report.LegacyStateRecords != assignmentCount {
		t.Fatalf("migration report=%#v, want applied with %d legacy records", report, assignmentCount)
	}
	assignment, ok := mustOrganizationAssignmentRead(t, migrated, user.ID)
	if !ok || assignment.OrganizationID != org.ID {
		t.Fatalf("assignment=%#v ok=%v, want organization %s", assignment, ok, org.ID)
	}
	persisted, err := os.ReadFile(filepath.Join(targetDir, "nelvi-state.json"))
	if err != nil {
		t.Fatal(err)
	}
	payload := string(persisted)
	if !strings.Contains(payload, `"organizationAssignments"`) || strings.Contains(payload, `"organizationMemberships"`) {
		t.Fatalf("canonical state field was not rewritten: %s", payload)
	}
}

func TestRC104LegacyDuplicateCollapseIsDeterministic(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	user, err := s.CreateUser(context.Background(), "deterministic-user", "Deterministic User", "user", "DeterministicPass123!")
	if err != nil {
		t.Fatal(err)
	}
	orgA, _ := s.CreateOrganization(context.Background(), "A", "migration-a")
	orgB, _ := s.CreateOrganization(context.Background(), "B", "migration-b")

	if err := s.mu.AcquireWrite(context.Background()); err != nil {
		panic(err)
	}
	s.data.OrganizationAssignments = []OrganizationAssignment{
		{OrganizationID: DefaultOrganizationID, UserID: s.data.Users[0].ID, Role: "admin", Enabled: true, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z"},
		{OrganizationID: orgB.ID, UserID: user.ID, Role: "member", Enabled: true, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-02-01T00:00:00Z"},
		{OrganizationID: orgA.ID, UserID: user.ID, Role: "member", Enabled: true, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-02-01T00:00:00Z"},
	}
	changed, report := s.ensureSingleOrganizationAssignmentsLocked()
	s.mu.Unlock()
	if !changed || report.DuplicateAssignmentsCollapsed != 1 {
		t.Fatalf("changed=%v report=%#v", changed, report)
	}
	assignment, ok := mustOrganizationAssignmentRead(t, s, user.ID)
	if !ok {
		t.Fatal("assignment missing")
	}
	want := orgA.ID
	if orgB.ID < orgA.ID {
		want = orgB.ID
	}
	if assignment.OrganizationID != want {
		t.Fatalf("deterministic tie-break chose %s, want lexical %s", assignment.OrganizationID, want)
	}
}
