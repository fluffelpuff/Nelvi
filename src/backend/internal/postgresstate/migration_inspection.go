package postgresstate

import (
	"context"
	"fmt"
	"strings"

	"nelvi/internal/pgclient"
	"nelvi/internal/store"
)

// MigrationDescription comes from the same canonical migration chain that
// Backend.Open applies. It is not a second migration catalogue.
type MigrationDescription struct {
	Version int    `json:"version"`
	Name    string `json:"name"`
}

type MigrationReport struct {
	Schema           string                 `json:"schema"`
	Current          int                    `json:"current"`
	Supported        int                    `json:"supported"`
	Applied          []MigrationDescription `json:"applied"`
	Pending          []MigrationDescription `json:"pending"`
	StateVersion     int                    `json:"stateVersion"`
	RecognizedLegacy string                 `json:"recognizedLegacy,omitempty"`
}

// InspectMigrations NEVER creates a migration table or executes a DDL command.
// Unknown, renamed, noncontiguous or future migrations fail closed, including
// legacy databases that do not have the canonical registry yet.
func InspectMigrations(ctx context.Context, dsn string) (MigrationReport, error) {
	report := MigrationReport{Schema: "nelvi.postgres-migration-report/v1", Supported: SchemaVersion,
		Applied: []MigrationDescription{}, Pending: []MigrationDescription{}}
	if strings.TrimSpace(dsn) == "" {
		return report, fmt.Errorf("PostgreSQL connection string required")
	}
	pool, err := pgclient.OpenPool(dsn, 1)
	if err != nil {
		return report, err
	}
	defer pool.Close()
	registered, err := registryPresent(ctx, pool)
	if err != nil {
		return report, fmt.Errorf("PostgreSQL registry inspection: %w", err)
	}
	applied := make([]appliedMigration, 0)
	if !registered {
		known, err := classifyLegacyBaseline(ctx, pool)
		if err != nil {
			return report, fmt.Errorf("legacy database recognition: %w", err)
		}
		if !known {
			return report, fmt.Errorf("no canonical PostgreSQL migration registry or recognizable v1 baseline")
		}
		applied = append(applied, appliedMigration{version: 1, name: baselineMigrationName})
		report.RecognizedLegacy = "canonical-v1-without-registry"
	} else {
		result, err := pool.Query(ctx, `SELECT version::text,name FROM nelvi_schema_migrations ORDER BY version ASC`)
		if err != nil {
			return report, fmt.Errorf("canonical PostgreSQL migration registry not available: %w", err)
		}
		applied = make([]appliedMigration, 0, result.Rows())
		for i := 0; i < result.Rows(); i++ {
			v, ok := result.String(i, 0)
			if !ok {
				return report, fmt.Errorf("missing PostgreSQL migration version at row %d", i)
			}
			var n int
			if _, err := fmt.Sscanf(v, "%d", &n); err != nil {
				return report, fmt.Errorf("invalid PostgreSQL migration version at row %d: %w", i, err)
			}
			name, ok := result.String(i, 1)
			if !ok || strings.TrimSpace(name) == "" {
				return report, fmt.Errorf("missing migration name at row %d", i)
			}
			applied = append(applied, appliedMigration{version: n, name: name})
		}
	}
	current, err := validateMigrationHistory(applied)
	if err != nil {
		return report, err
	}
	// A source database must already contain actual Nelvi state. Otherwise a
	// just-created empty database could masquerade as a successful migration.
	version, err := pool.Query(ctx, `SELECT state_version::text, payload->>'version' FROM nelvi_state WHERE id=1`)
	if err != nil {
		return report, fmt.Errorf("canonical Nelvi state not available: %w", err)
	}
	if version.Rows() != 1 {
		return report, fmt.Errorf("canonical Nelvi state row is missing")
	}
	sv, pv := "", ""
	sv, _ = version.String(0, 0)
	pv, _ = version.String(0, 1)
	var a, b int
	if _, err = fmt.Sscanf(sv, "%d", &a); err != nil || a < 1 {
		return report, fmt.Errorf("invalid persisted Nelvi state version")
	}
	if _, err = fmt.Sscanf(pv, "%d", &b); err != nil || a != b {
		return report, fmt.Errorf("Nelvi state version differs from payload version")
	}
	if a != store.SupportedStateVersion() {
		return report, fmt.Errorf("source Nelvi state version %d is unsupported by target Core", a)
	}
	state, err := pool.Query(ctx, `SELECT payload::text FROM nelvi_state WHERE id=1`)
	if err != nil || state.Rows() != 1 {
		return report, fmt.Errorf("canonical state payload unavailable: %v", err)
	}
	payload, ok := state.String(0, 0)
	if !ok || store.ValidateSnapshot([]byte(payload)) != nil {
		return report, fmt.Errorf("canonical state payload is incompatible with target Core")
	}
	report.Current = current
	report.StateVersion = a
	for _, m := range migrations {
		description := MigrationDescription{Version: m.version, Name: m.name}
		if m.version <= current {
			report.Applied = append(report.Applied, description)
		} else {
			report.Pending = append(report.Pending, description)
		}
	}
	return report, nil
}

// MigrateForIsolatedProbe reuses Backend.Open's real transactional migrations.
// It must only be invoked against a throw-away copy of a cold snapshot, never
// the source/target volumes. The Docker orchestrator enforces that boundary.
func MigrateForIsolatedProbe(ctx context.Context, dsn string) (MigrationReport, error) {
	before, err := InspectMigrations(ctx, dsn)
	if err != nil {
		return before, err
	}
	backend, err := Open(ctx, dsn, 2)
	if err != nil {
		return before, err
	}
	// The same canonical Store that Core starts must also be able to open
	// this migrated state. It may apply its normal state normalization and
	// projections, but only on the disposable PostgreSQL clone.
	sourceStore, _, err := store.OpenWithBackend(backend, "", "", "")
	if err != nil {
		_ = backend.Close()
		return before, fmt.Errorf("target Core state initialization failed on isolated clone: %w", err)
	}
	if err := sourceStore.Close(); err != nil {
		return before, err
	}
	after, err := InspectMigrations(ctx, dsn)
	if err != nil {
		return after, err
	}
	if after.Current != SchemaVersion || len(after.Pending) != 0 || before.StateVersion != after.StateVersion {
		return after, fmt.Errorf("isolated database migration did not produce the expected canonical schema and state")
	}
	return after, nil
}
