package main

import (
	"strings"
	"testing"
)

func TestSchemaProbeIsNotAnUnrestrictedCoreMigrationCommand(t *testing.T) {
	t.Setenv("NELVI_ISOLATED_MIGRATION_PROBE", "")
	if err := runSchemaCommand([]string{"inspect"}); err == nil || !strings.Contains(err.Error(), "isolated migration probe") {
		t.Fatalf("schema inspection allowed outside isolated probe: %v", err)
	}
	if err := runSchemaCommand([]string{"migrate-probe"}); err == nil || !strings.Contains(err.Error(), "isolated migration probe") {
		t.Fatalf("schema migration allowed outside isolated probe: %v", err)
	}
	if err := runSchemaCommand([]string{"unknown"}); err == nil || !strings.Contains(err.Error(), "usage:") {
		t.Fatalf("unknown schema command accepted: %v", err)
	}
	t.Setenv("NELVI_ISOLATED_MIGRATION_PROBE", "1")
	t.Setenv("NELVI_POSTGRES_DSN", "")
	if err := runSchemaCommand([]string{"inspect"}); err == nil || !strings.Contains(err.Error(), "required") {
		t.Fatalf("empty DSN accepted: %v", err)
	}
}
