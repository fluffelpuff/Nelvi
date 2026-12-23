package postgresstate

import (
	"strings"
	"testing"
)

func TestLegacyBaselineDefinitionDerivedFromCanonicalMigration(t *testing.T) {
	tables, err := expectedBaseline()
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) != 20 {
		t.Fatalf("expected exactly 20 original Nelvi tables, got %d", len(tables))
	}
	state := tables["nelvi_state"]
	if state == nil || len(state.columns) != 5 {
		t.Fatalf("canonical nelvi_state structure not recognized: %#v", state)
	}
	if got := state.indexes["nelvi_state_pkey"]; got != "unique:id" {
		t.Fatalf("state primary key not verified: %q", got)
	}
	memberships := tables["nelvi_organization_memberships"]
	if memberships == nil || memberships.indexes["nelvi_organization_memberships_pkey"] != "unique:organization_id,user_id" {
		t.Fatal("composite legacy membership primary key not recognized")
	}
	if _, ok := tables["nelvi_workspace_sessions"]; ok {
		t.Fatal("v2 table cannot be interpreted as v1 baseline")
	}
	if _, ok := tables["nelvi_organization_assignments"]; ok {
		t.Fatal("v4 table cannot be interpreted as v1 baseline")
	}
	if got := tables["nelvi_users"].indexes["nelvi_users_username_key"]; got != "unique:username" {
		t.Fatalf("username uniqueness not pinned: %q", got)
	}
	for _, name := range baselineTablesForTest() {
		if !strings.HasPrefix(name, "nelvi_") {
			t.Fatalf("unexpected table %s", name)
		}
		if len(tables[name].indexes) == 0 || len(tables[name].columns) == 0 {
			t.Fatalf("missing baseline fields for %s", name)
		}
	}
}
func TestLegacyDDLSplitPreservesCompositeKeysAndLiteralCommas(t *testing.T) {
	fields, err := splitDDL("owner text NOT NULL DEFAULT 'one,two', PRIMARY KEY(owner,kind), kind text NOT NULL")
	if err != nil || len(fields) != 3 {
		t.Fatalf("unexpected DDL parsing: %v %#v", err, fields)
	}
	if _, err := splitDDL("owner text CHECK(owner IN ('a','b')"); err == nil {
		t.Fatal("malformed DDL accepted")
	}
}
