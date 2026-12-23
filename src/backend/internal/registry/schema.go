package registry

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"

	"nelvi/internal/coremodel"
)

const JSONSchemaDraft202012 = "https://json-schema.org/draft/2020-12/schema"

type LoadedSchemaDocument struct {
	Definition coremodel.SchemaDefinition
	Document   map[string]any
	SHA256     string
}

type SchemaSummary struct {
	ID         string `json:"id"`
	Version    string `json:"version"`
	Kind       string `json:"kind"`
	Resource   string `json:"resource,omitempty"`
	Format     string `json:"format"`
	SHA256     string `json:"sha256"`
	Deprecated bool   `json:"deprecated,omitempty"`
	Source     Source `json:"source"`
}

type RegisteredSchema struct {
	Summary  SchemaSummary  `json:"summary"`
	Document map[string]any `json:"document"`
}

type RegisteredSchemaMigration struct {
	Definition coremodel.SchemaMigrationDefinition `json:"definition"`
	Source     Source                              `json:"source"`
}

type SchemaChange struct {
	ID                string   `json:"id"`
	Kind              string   `json:"kind"`
	SourceBundle      string   `json:"sourceBundle"`
	Change            string   `json:"change"`
	FromVersion       string   `json:"fromVersion,omitempty"`
	ToVersion         string   `json:"toVersion,omitempty"`
	ContractChanged   bool     `json:"contractChanged,omitempty"`
	MigrationRequired bool     `json:"migrationRequired,omitempty"`
	MigrationPath     []string `json:"migrationPath,omitempty"`
}

type SchemaTransitionReport struct {
	Changes []SchemaChange `json:"changes"`
}

func schemaHash(document map[string]any) (string, error) {
	raw, err := json.Marshal(document)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func generatedSchema(id, version, kind, resource string, object coremodel.ObjectSchema, source Source) (RegisteredSchema, error) {
	doc := objectSchemaToJSONSchema(id, object)
	hash, err := schemaHash(doc)
	if err != nil {
		return RegisteredSchema{}, err
	}
	return RegisteredSchema{Summary: SchemaSummary{ID: id, Version: version, Kind: kind, Resource: resource, Format: "json-schema-2020-12", SHA256: hash, Source: source}, Document: doc}, nil
}

func objectSchemaToJSONSchema(id string, schema coremodel.ObjectSchema) map[string]any {
	properties := map[string]any{}
	required := make([]string, 0)
	for _, field := range schema.Fields {
		properties[field.ID] = fieldToJSONSchema(field)
		if field.Required {
			required = append(required, field.ID)
		}
	}
	sort.Strings(required)
	doc := map[string]any{"$schema": JSONSchemaDraft202012, "$id": "urn:nelvi:schema:" + id, "type": "object", "properties": properties, "additionalProperties": schema.AdditionalProperties}
	if len(required) > 0 {
		doc["required"] = required
	}
	return doc
}

func fieldToJSONSchema(field coremodel.FieldDefinition) map[string]any {
	doc := map[string]any{}
	switch field.Type {
	case coremodel.TypeString:
		doc["type"] = "string"
	case coremodel.TypeInteger:
		doc["type"] = "integer"
	case coremodel.TypeNumber:
		doc["type"] = "number"
	case coremodel.TypeBoolean:
		doc["type"] = "boolean"
	case coremodel.TypeEnum:
		doc["type"] = "string"
		values := make([]string, 0, len(field.Enum))
		for _, option := range field.Enum {
			values = append(values, option.Value)
		}
		doc["enum"] = values
	case coremodel.TypeDateTime:
		doc["type"] = "string"
		doc["format"] = "date-time"
	case coremodel.TypeDuration:
		doc["type"] = "string"
		doc["format"] = "duration"
	case coremodel.TypeFile, coremodel.TypeSecret:
		doc["type"] = "string"
	case coremodel.TypeObject:
		if field.Object != nil {
			doc = objectSchemaToJSONSchema("embedded", *field.Object)
			delete(doc, "$schema")
			delete(doc, "$id")
		} else {
			doc["type"] = "object"
		}
	case coremodel.TypeArray:
		doc["type"] = "array"
		if field.Items != nil {
			doc["items"] = fieldToJSONSchema(*field.Items)
		}
	case coremodel.TypeEntityRef:
		doc["type"] = "object"
		doc["required"] = []string{"type", "id"}
		doc["additionalProperties"] = false
		doc["properties"] = map[string]any{"type": map[string]any{"type": "string", "enum": field.EntityTypes}, "id": map[string]any{"type": "string", "minLength": 1}}
	}
	if field.Description != "" {
		doc["description"] = field.Description
	}
	if field.Default != nil {
		doc["default"] = field.Default
	}
	if field.ReadOnly {
		doc["readOnly"] = true
	}
	c := field.Constraints
	if c.MinLength != nil {
		doc["minLength"] = *c.MinLength
	}
	if c.MaxLength != nil {
		doc["maxLength"] = *c.MaxLength
	}
	if c.Minimum != nil {
		doc["minimum"] = *c.Minimum
	}
	if c.Maximum != nil {
		doc["maximum"] = *c.Maximum
	}
	if c.Pattern != "" {
		doc["pattern"] = c.Pattern
	}
	if c.Format != "" {
		doc["format"] = c.Format
	}
	return doc
}

func schemasFromManifest(manifest coremodel.BundleManifest, documents []LoadedSchemaDocument, source Source) ([]RegisteredSchema, error) {
	result := make([]RegisteredSchema, 0, len(manifest.Entities)+len(manifest.Commands)*2+len(manifest.Events)+len(manifest.Schemas))
	for _, entity := range manifest.Entities {
		schema, err := generatedSchema(entity.ID+".data", entity.Version, "entity-data", entity.ID, coremodel.ObjectSchema{Fields: entity.Fields}, source)
		if err != nil {
			return nil, err
		}
		result = append(result, schema)
	}
	for _, command := range manifest.Commands {
		input, err := generatedSchema(command.ID+".input", command.Version, "command-input", command.ID, command.Input, source)
		if err != nil {
			return nil, err
		}
		output, err := generatedSchema(command.ID+".output", command.Version, "command-output", command.ID, command.Output, source)
		if err != nil {
			return nil, err
		}
		result = append(result, input, output)
	}
	for _, event := range manifest.Events {
		payload, err := generatedSchema(event.ID+".payload", event.Version, "event-payload", event.ID, event.Payload, source)
		if err != nil {
			return nil, err
		}
		result = append(result, payload)
	}
	byID := map[string]LoadedSchemaDocument{}
	for _, document := range documents {
		byID[document.Definition.ID] = document
	}
	for _, definition := range manifest.Schemas {
		document, ok := byID[definition.ID]
		if !ok {
			return nil, fmt.Errorf("schema %s document %s wurde nicht geladen", definition.ID, definition.Path)
		}
		hash := document.SHA256
		if hash == "" {
			var err error
			hash, err = schemaHash(document.Document)
			if err != nil {
				return nil, err
			}
		}
		result = append(result, RegisteredSchema{Summary: SchemaSummary{ID: definition.ID, Version: definition.Version, Kind: definition.Kind, Resource: definition.Resource, Format: "json-schema-2020-12", SHA256: hash, Deprecated: definition.Deprecated, Source: source}, Document: document.Document})
	}
	if len(byID) != len(manifest.Schemas) {
		return nil, fmt.Errorf("geladene Schema-Dokumente stimmen nicht mit Manifest überein")
	}
	return result, nil
}

func dataBearingSchema(kind string) bool {
	return kind == "entity-data" || kind == "settings" || kind == "custom"
}

func ValidateSchemaTransition(current, next *Registry) (SchemaTransitionReport, error) {
	current.mu.RLock()
	oldSchemas := make(map[string]RegisteredSchema, len(current.schemas))
	for id, schema := range current.schemas {
		oldSchemas[id] = schema
	}
	oldMigrations := append([]RegisteredSchemaMigration(nil), current.schemaMigrations...)
	current.mu.RUnlock()
	next.mu.RLock()
	newSchemas := make(map[string]RegisteredSchema, len(next.schemas))
	for id, schema := range next.schemas {
		newSchemas[id] = schema
	}
	newMigrations := append([]RegisteredSchemaMigration(nil), next.schemaMigrations...)
	activeBundles := make(map[string]bool, len(next.bundles))
	for id := range next.bundles {
		activeBundles[id] = true
	}
	next.mu.RUnlock()
	report := SchemaTransitionReport{}
	var problems []string
	ids := map[string]bool{}
	for id := range oldSchemas {
		ids[id] = true
	}
	for id := range newSchemas {
		ids[id] = true
	}
	ordered := make([]string, 0, len(ids))
	for id := range ids {
		ordered = append(ordered, id)
	}
	sort.Strings(ordered)
	migrations := append(oldMigrations, newMigrations...)
	for _, id := range ordered {
		oldSchema, oldOK := oldSchemas[id]
		newSchema, newOK := newSchemas[id]
		switch {
		case !oldOK && newOK:
			report.Changes = append(report.Changes, SchemaChange{ID: id, Kind: newSchema.Summary.Kind, SourceBundle: newSchema.Summary.Source.ID, Change: "added", ToVersion: newSchema.Summary.Version})
		case oldOK && !newOK:
			if dataBearingSchema(oldSchema.Summary.Kind) && oldSchema.Summary.Kind != "entity-data" {
				if activeBundles[oldSchema.Summary.Source.ID] && !oldSchema.Summary.Deprecated {
					problems = append(problems, fmt.Sprintf("schema %s must be deprecated before removal from active bundle %s", id, oldSchema.Summary.Source.ID))
				}
			}
			report.Changes = append(report.Changes, SchemaChange{ID: id, Kind: oldSchema.Summary.Kind, SourceBundle: oldSchema.Summary.Source.ID, Change: "removed", FromVersion: oldSchema.Summary.Version})
		case oldOK && newOK:
			if oldSchema.Summary.Kind != newSchema.Summary.Kind {
				problems = append(problems, fmt.Sprintf("schema %s changed kind from %s to %s", id, oldSchema.Summary.Kind, newSchema.Summary.Kind))
			}
			if oldSchema.Summary.Source.ID != newSchema.Summary.Source.ID {
				problems = append(problems, fmt.Sprintf("schema %s changed owner from %s to %s", id, oldSchema.Summary.Source.ID, newSchema.Summary.Source.ID))
				continue
			}
			contractChanged := oldSchema.Summary.SHA256 != newSchema.Summary.SHA256
			versionChanged := oldSchema.Summary.Version != newSchema.Summary.Version
			deprecatedChanged := oldSchema.Summary.Deprecated != newSchema.Summary.Deprecated
			if !contractChanged && !versionChanged && !deprecatedChanged {
				continue
			}
			change := SchemaChange{ID: id, Kind: newSchema.Summary.Kind, SourceBundle: newSchema.Summary.Source.ID, Change: "updated", FromVersion: oldSchema.Summary.Version, ToVersion: newSchema.Summary.Version, ContractChanged: contractChanged}
			if contractChanged && !versionChanged {
				problems = append(problems, fmt.Sprintf("schema %s contract changed without version change (%s)", id, oldSchema.Summary.Version))
			}
			if contractChanged && versionChanged && dataBearingSchema(newSchema.Summary.Kind) {
				change.MigrationRequired = true
				path, ok := migrationPath(id, oldSchema.Summary.Version, newSchema.Summary.Version, migrations)
				if !ok {
					problems = append(problems, fmt.Sprintf("schema %s requires a migration path from %s to %s", id, oldSchema.Summary.Version, newSchema.Summary.Version))
				} else {
					change.MigrationPath = path
				}
			}
			report.Changes = append(report.Changes, change)
		}
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		return report, fmt.Errorf("schema transition rejected: %s", joinProblems(problems))
	}
	return report, nil
}

func joinProblems(problems []string) string {
	out := ""
	for i, problem := range problems {
		if i > 0 {
			out += "; "
		}
		out += problem
	}
	return out
}
func migrationPath(schemaID, from, to string, migrations []RegisteredSchemaMigration) ([]string, bool) {
	if from == to {
		return []string{from}, true
	}
	graph := map[string][]string{}
	for _, m := range migrations {
		d := m.Definition
		if d.Schema != schemaID || d.Mode != "validate" {
			continue
		}
		graph[d.From] = append(graph[d.From], d.To)
		if d.Reversible {
			graph[d.To] = append(graph[d.To], d.From)
		}
	}
	queue := []string{from}
	prev := map[string]string{from: ""}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		for _, candidate := range graph[current] {
			if _, seen := prev[candidate]; seen {
				continue
			}
			prev[candidate] = current
			if candidate == to {
				path := []string{to}
				for cursor := to; cursor != from; {
					cursor = prev[cursor]
					path = append(path, cursor)
				}
				for i, j := 0, len(path)-1; i < j; i, j = i+1, j-1 {
					path[i], path[j] = path[j], path[i]
				}
				return path, true
			}
			queue = append(queue, candidate)
		}
	}
	return nil, false
}
