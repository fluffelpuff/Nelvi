package coremodel

import "testing"

func intPtr(v int) *int { return &v }

func TestManifestValidationAndNamespace(t *testing.T) {
	manifest := BundleManifest{
		ManifestVersion: ManifestVersion,
		ID:              "example.notes",
		Name:            "Notes",
		Version:         "1.0.0",
		Requires:        BundleRequirements{CoreModel: ModelVersion, Protocol: "nelvi/1"},
		Permissions:     []PermissionDefinition{{ID: "example.notes.read", Label: "Notes lesen"}},
		Addons:          []AddonDefinition{{ID: "example.notes.worker", Name: "Worker", Runtime: "php", Protocol: "nelvi.addon/1", Entry: "addons/worker/main.php", Permissions: []string{"example.notes.read"}}},
		Entities: []EntityDefinition{{
			ID: "example.notes.note", Version: "1.0.0", Label: "Notiz", PluralLabel: "Notizen", DisplayField: "title", Permissions: EntityPermissions{Read: "example.notes.read"},
			Fields: []FieldDefinition{{ID: "title", Label: "Titel", Type: TypeString, Required: true, Constraints: FieldConstraints{MinLength: intPtr(1)}}},
		}},
		Commands: []CommandDefinition{{ID: "example.notes.archive", Version: "1.0.0", Label: "Archivieren", Execution: CommandAddon, Permission: "example.notes.read", Addon: "example.notes.worker"}},
		Events:   []EventDefinition{{ID: "example.notes.archived", Version: "1.0.0", Label: "Archiviert", Replay: true, Permission: "example.notes.read"}},
	}
	if err := ValidateManifest(manifest); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}
	manifest.Entities[0].ID = "other.note"
	if err := ValidateManifest(manifest); err == nil {
		t.Fatal("namespace violation accepted")
	}
}

func TestObjectValidation(t *testing.T) {
	schema := ObjectSchema{Fields: []FieldDefinition{
		{ID: "title", Label: "Titel", Type: TypeString, Required: true, Constraints: FieldConstraints{MinLength: intPtr(2)}},
		{ID: "done", Label: "Erledigt", Type: TypeBoolean},
		{ID: "priority", Label: "Priorität", Type: TypeEnum, Enum: []EnumOption{{Value: "low", Label: "Niedrig"}, {Value: "high", Label: "Hoch"}}},
	}}
	if err := ValidateObject(schema, map[string]any{"title": "OK", "done": false, "priority": "high"}); err != nil {
		t.Fatalf("valid object rejected: %v", err)
	}
	if err := ValidateObject(schema, map[string]any{"title": "x", "priority": "invalid", "extra": 1}); err == nil {
		t.Fatal("invalid object accepted")
	}
}

func TestNestedAndEntityRefValidation(t *testing.T) {
	schema := ObjectSchema{Fields: []FieldDefinition{
		{ID: "owner", Label: "Owner", Type: TypeEntityRef, EntityTypes: []string{"example.person"}, Required: true},
		{ID: "meta", Label: "Meta", Type: TypeObject, Object: &ObjectSchema{Fields: []FieldDefinition{{ID: "label", Label: "Label", Type: TypeString, Required: true}}}},
	}}
	if err := ValidateObject(schema, map[string]any{"owner": map[string]any{"type": "example.person", "id": "42"}, "meta": map[string]any{"label": "x"}}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateObject(schema, map[string]any{"owner": map[string]any{"type": "other.person", "id": "42"}}); err == nil {
		t.Fatal("invalid entity ref accepted")
	}
}

func TestNetworkPolicyValidation(t *testing.T) {
	manifest := BundleManifest{
		ManifestVersion: ManifestVersion,
		ID:              "example.net",
		Name:            "Network Example",
		Version:         "1.0.0",
		Requires:        BundleRequirements{CoreModel: ModelVersion, Protocol: "nelvi/1"},
		Permissions:     []PermissionDefinition{{ID: "example.net.network", Label: "Network"}},
		Network:         &NetworkPolicyDefinition{Permission: "example.net.network", Targets: []NetworkTargetDefinition{{Host: "api.example.com", Schemes: []string{"https"}, Ports: []int{443}, Methods: []string{"GET", "POST"}, RateLimitPerMinute: 30, MaxResponseBytes: 1024}}},
	}
	if err := ValidateManifest(manifest); err != nil {
		t.Fatalf("valid network policy rejected: %v", err)
	}
	manifest.Network.Targets[0].Host = "*.example.com"
	if err := ValidateManifest(manifest); err == nil {
		t.Fatal("wildcard host unexpectedly accepted")
	}
}
