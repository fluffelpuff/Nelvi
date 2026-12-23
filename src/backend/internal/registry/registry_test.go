package registry

import (
	"strings"
	"testing"

	"nelvi/internal/coremodel"
)

func manifest(id string) coremodel.BundleManifest {
	return coremodel.BundleManifest{ManifestVersion: coremodel.ManifestVersion, ID: id, Name: id, Version: "1.0.0", Requires: coremodel.BundleRequirements{CoreModel: coremodel.ModelVersion, Protocol: "nelvi/1"}}
}

func TestRegistryBundleAndCollision(t *testing.T) {
	m := manifest("example.notes")
	m.Permissions = []coremodel.PermissionDefinition{{ID: "example.notes.read", Label: "Read"}}
	m.Entities = []coremodel.EntityDefinition{{ID: "example.notes.note", Version: "1.0.0", Label: "Note", PluralLabel: "Notes", Permissions: coremodel.EntityPermissions{Read: "example.notes.read"}, Fields: []coremodel.FieldDefinition{{ID: "title", Label: "Title", Type: coremodel.TypeString}}}}
	r := New()
	if err := r.RegisterBundle(m, "/tmp/notes"); err != nil {
		t.Fatal(err)
	}
	if err := r.Finalize(); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Entity("example.notes.note"); !ok {
		t.Fatal("entity missing")
	}
	if err := r.RegisterBundle(m, "/tmp/notes2"); err == nil {
		t.Fatal("duplicate bundle accepted")
	}
}

func TestRegistryRejectsMissingPermissionReference(t *testing.T) {
	m := manifest("example.bad")
	m.Entities = []coremodel.EntityDefinition{{ID: "example.bad.entity", Version: "1.0.0", Label: "Bad", PluralLabel: "Bad", Permissions: coremodel.EntityPermissions{Read: "example.bad.missing"}, Fields: []coremodel.FieldDefinition{}}}
	r := New()
	if err := r.RegisterBundle(m, ""); err != nil {
		t.Fatal(err)
	}
	if err := r.Finalize(); err == nil {
		t.Fatal("missing permission reference accepted")
	}
}

func TestRegistryGeneratesContractSchemas(t *testing.T) {
	m := manifest("example.schema")
	m.Permissions = []coremodel.PermissionDefinition{{ID: "example.schema.read", Label: "Read"}}
	m.Entities = []coremodel.EntityDefinition{{ID: "example.schema.item", Version: "1.0.0", Label: "Item", PluralLabel: "Items", Permissions: coremodel.EntityPermissions{Read: "example.schema.read"}, Fields: []coremodel.FieldDefinition{{ID: "name", Label: "Name", Type: coremodel.TypeString, Required: true}}}}
	r := New()
	if err := r.RegisterBundle(m, "/tmp/schema"); err != nil {
		t.Fatal(err)
	}
	if err := r.Finalize(); err != nil {
		t.Fatal(err)
	}
	schema, ok := r.Schema("example.schema.item.data")
	if !ok {
		t.Fatal("generated entity schema missing")
	}
	if schema.Summary.Kind != "entity-data" || schema.Summary.Version != "1.0.0" {
		t.Fatalf("unexpected schema summary: %+v", schema.Summary)
	}
	if schema.Document["$schema"] != JSONSchemaDraft202012 {
		t.Fatalf("wrong draft: %+v", schema.Document)
	}
}

func TestSchemaTransitionRequiresVersionBumpAndMigration(t *testing.T) {
	oldManifest := manifest("example.transition")
	oldManifest.Permissions = []coremodel.PermissionDefinition{{ID: "example.transition.read", Label: "Read"}}
	oldManifest.Entities = []coremodel.EntityDefinition{{ID: "example.transition.item", Version: "1.0.0", Label: "Item", PluralLabel: "Items", Permissions: coremodel.EntityPermissions{Read: "example.transition.read"}, Fields: []coremodel.FieldDefinition{{ID: "name", Label: "Name", Type: coremodel.TypeString}}}}
	oldRegistry := New()
	if err := oldRegistry.RegisterBundle(oldManifest, "/old"); err != nil {
		t.Fatal(err)
	}
	if err := oldRegistry.Finalize(); err != nil {
		t.Fatal(err)
	}

	changedSameVersion := oldManifest
	changedSameVersion.Entities = []coremodel.EntityDefinition{{ID: "example.transition.item", Version: "1.0.0", Label: "Item", PluralLabel: "Items", Permissions: coremodel.EntityPermissions{Read: "example.transition.read"}, Fields: []coremodel.FieldDefinition{{ID: "name", Label: "Name", Type: coremodel.TypeString}, {ID: "code", Label: "Code", Type: coremodel.TypeString}}}}
	next := New()
	if err := next.RegisterBundle(changedSameVersion, "/same"); err != nil {
		t.Fatal(err)
	}
	if err := next.Finalize(); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateSchemaTransition(oldRegistry, next); err == nil || !strings.Contains(err.Error(), "without version change") {
		t.Fatalf("expected version gate, got %v", err)
	}

	changed := changedSameVersion
	changed.Entities[0].Version = "2.0.0"
	next = New()
	if err := next.RegisterBundle(changed, "/new"); err != nil {
		t.Fatal(err)
	}
	if err := next.Finalize(); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateSchemaTransition(oldRegistry, next); err == nil || !strings.Contains(err.Error(), "requires a migration path") {
		t.Fatalf("expected migration gate, got %v", err)
	}

	changed.SchemaMigrations = []coremodel.SchemaMigrationDefinition{{Schema: "example.transition.item.data", From: "1.0.0", To: "2.0.0", Mode: "validate", Reversible: true}}
	next = New()
	if err := next.RegisterBundle(changed, "/new"); err != nil {
		t.Fatal(err)
	}
	if err := next.Finalize(); err != nil {
		t.Fatal(err)
	}
	report, err := ValidateSchemaTransition(oldRegistry, next)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Changes) == 0 {
		t.Fatal("expected schema changes")
	}
	if _, err := ValidateSchemaTransition(next, oldRegistry); err != nil {
		t.Fatalf("reversible rollback rejected: %v", err)
	}
}

func TestSchemaTransitionRequiresDeprecationBeforeExplicitSchemaRemoval(t *testing.T) {
	oldManifest := manifest("example.settings")
	definition := coremodel.SchemaDefinition{ID: "example.settings.preferences", Version: "1.0.0", Kind: "settings", Path: "schemas/preferences.schema.json"}
	oldManifest.Schemas = []coremodel.SchemaDefinition{definition}
	document := LoadedSchemaDocument{Definition: definition, Document: map[string]any{"$schema": JSONSchemaDraft202012, "$id": "urn:nelvi:schema:example.settings.preferences", "type": "object", "additionalProperties": false}}
	oldRegistry := New()
	if err := oldRegistry.RegisterBundle(oldManifest, "/old", document); err != nil {
		t.Fatal(err)
	}
	if err := oldRegistry.Finalize(); err != nil {
		t.Fatal(err)
	}

	nextManifest := manifest("example.settings")
	nextRegistry := New()
	if err := nextRegistry.RegisterBundle(nextManifest, "/next"); err != nil {
		t.Fatal(err)
	}
	if err := nextRegistry.Finalize(); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateSchemaTransition(oldRegistry, nextRegistry); err == nil || !strings.Contains(err.Error(), "must be deprecated before removal") {
		t.Fatalf("expected deprecation gate, got %v", err)
	}

	definition.Deprecated = true
	oldManifest.Schemas = []coremodel.SchemaDefinition{definition}
	document.Definition = definition
	deprecatedRegistry := New()
	if err := deprecatedRegistry.RegisterBundle(oldManifest, "/old", document); err != nil {
		t.Fatal(err)
	}
	if err := deprecatedRegistry.Finalize(); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateSchemaTransition(deprecatedRegistry, nextRegistry); err != nil {
		t.Fatalf("deprecated schema removal rejected: %v", err)
	}
}

func TestBundleNetworkPolicyUsesOwnedPermission(t *testing.T) {
	manifest := coremodel.BundleManifest{
		ManifestVersion: coremodel.ManifestVersion,
		ID:              "example.net", Name: "Network", Version: "1.0.0",
		Requires:    coremodel.BundleRequirements{CoreModel: coremodel.ModelVersion, Protocol: "nelvi/1"},
		Permissions: []coremodel.PermissionDefinition{{ID: "example.net.network", Label: "Network"}},
		Network:     &coremodel.NetworkPolicyDefinition{Permission: "example.net.network", Targets: []coremodel.NetworkTargetDefinition{{Host: "api.example.com"}}},
	}
	reg, err := Build([]LoadedManifest{{Manifest: manifest}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	policy, ok := reg.NetworkPolicy("example.net")
	if !ok || policy.Definition.Permission != "example.net.network" {
		t.Fatalf("policy=%+v ok=%v", policy, ok)
	}
	snapshot := reg.Snapshot()
	if len(snapshot.NetworkPolicies) != 1 {
		t.Fatalf("network policies=%d", len(snapshot.NetworkPolicies))
	}
}
