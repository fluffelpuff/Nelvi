package postgresstate

import (
	"strings"
	"testing"
	"time"
)

func TestRC71WorkspaceMigrationIsIncremental(t *testing.T) {
	if SchemaVersion < 2 {
		t.Fatalf("SchemaVersion=%d, want at least 2", SchemaVersion)
	}
	if len(migrations) < 2 || migrations[0].version != 1 || migrations[1].version != 2 {
		t.Fatalf("unexpected migration chain: %#v", migrations)
	}
	joined := strings.Join(migrations[1].statements, "\n")
	for _, table := range []string{"nelvi_workspace_sessions", "nelvi_workspace_recovery", "nelvi_workspace_mutations"} {
		if !strings.Contains(joined, table) {
			t.Fatalf("RC7.1 migration missing %s", table)
		}
	}
	if strings.Contains(joined, "nelvi_state (") {
		t.Fatal("workspace migration must not redefine the monolithic state table")
	}
}

func TestParsePostgresTimeAcceptsPostgresISOFormat(t *testing.T) {
	value, err := parsePostgresTime("2026-10-03 18:11:12.123456+02")
	if err != nil {
		t.Fatal(err)
	}
	if value.UTC().Format(time.RFC3339Nano) != "2026-10-03T16:11:12.123456Z" {
		t.Fatalf("unexpected time: %s", value.UTC().Format(time.RFC3339Nano))
	}
}

func TestRC74RecoveryMutationDigestMigrationIsIncremental(t *testing.T) {
	if SchemaVersion < 3 {
		t.Fatalf("SchemaVersion=%d, want at least 3", SchemaVersion)
	}
	if len(migrations) < 3 || migrations[2].version != 3 {
		t.Fatalf("unexpected migration chain: %#v", migrations)
	}
	joined := strings.Join(migrations[2].statements, "\n")
	if !strings.Contains(joined, "nelvi_workspace_mutations") || !strings.Contains(joined, "request_hash") {
		t.Fatalf("RC7.4 migration must add request_hash to workspace mutations: %s", joined)
	}
	if strings.Contains(joined, "nelvi_state (") {
		t.Fatal("RC7.4 migration must not touch the monolithic state table")
	}
}

func TestRC717MigrationHistoryMustBeContiguousAndNamed(t *testing.T) {
	valid := []appliedMigration{
		{version: 1, name: baselineMigrationName},
		{version: 2, name: workspaceMigrationName},
		{version: 3, name: recoveryMutationMigrationName},
		{version: 4, name: organizationAssignmentMigrationName},
		{version: 5, name: workspaceExecutionMigrationName},
		{version: 6, name: "nelvi-workspace-access-scope"},
	}
	if current, err := validateMigrationHistory(valid); err != nil || current != SchemaVersion {
		t.Fatalf("valid migration history rejected: current=%d err=%v", current, err)
	}
	cases := []struct {
		name    string
		applied []appliedMigration
		want    string
	}{
		{name: "gap", applied: []appliedMigration{{version: 1, name: baselineMigrationName}, {version: 3, name: recoveryMutationMigrationName}}, want: "history gap"},
		{name: "renamed", applied: []appliedMigration{{version: 1, name: "unexpected-baseline"}}, want: "unsupported PostgreSQL schema migration"},
		{name: "future", applied: []appliedMigration{{version: 1, name: baselineMigrationName}, {version: 2, name: workspaceMigrationName}, {version: 3, name: recoveryMutationMigrationName}, {version: 4, name: organizationAssignmentMigrationName}, {version: 5, name: workspaceExecutionMigrationName}, {version: 6, name: "nelvi-workspace-access-scope"}, {version: 7, name: "future"}}, want: "unsupported PostgreSQL schema version"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := validateMigrationHistory(tc.applied); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("history %#v error=%v, want containing %q", tc.applied, err, tc.want)
			}
		})
	}
}

func TestRC104OrganizationAssignmentProjectionMigration(t *testing.T) {
	if SchemaVersion < 4 {
		t.Fatalf("SchemaVersion=%d, want at least 4", SchemaVersion)
	}
	if len(migrations) < 4 || migrations[3].version != 4 || migrations[3].name != organizationAssignmentMigrationName {
		t.Fatalf("unexpected migration chain: %#v", migrations)
	}
	joined := strings.Join(migrations[3].statements, "\n")
	for _, token := range []string{"nelvi_organization_assignments", "PRIMARY KEY", "DROP TABLE IF EXISTS nelvi_organization_memberships"} {
		if !strings.Contains(joined, token) {
			t.Fatalf("RC10.4 assignment migration missing %q: %s", token, joined)
		}
	}
}
