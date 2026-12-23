package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"nelvi/internal/postgresstate"
)

func runSchemaCommand(args []string) error {
	if len(args) != 1 || (args[0] != "inspect" && args[0] != "migrate-probe") {
		return errors.New("usage: nelvi schema inspect|migrate-probe (isolated snapshot only)")
	}
	// Explicit hard boundary: never offer an unauthenticated public database
	// migration endpoint through the running Nelvi server.
	if os.Getenv("NELVI_ISOLATED_MIGRATION_PROBE") != "1" {
		return errors.New("schema tooling is restricted to an isolated migration probe")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	dsn := os.Getenv("NELVI_POSTGRES_DSN")
	var report postgresstate.MigrationReport
	var err error
	if args[0] == "inspect" {
		report, err = postgresstate.InspectMigrations(ctx, dsn)
	} else {
		report, err = postgresstate.MigrateForIsolatedProbe(ctx, dsn)
	}
	if err != nil {
		return fmt.Errorf("PostgreSQL schema preflight: %w", err)
	}
	return json.NewEncoder(os.Stdout).Encode(report)
}
