package coremodel

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"regexp"
	"sort"
	"strings"
)

const (
	ModelVersion    = "1"
	ManifestVersion = "nelvi.bundle/1"
)

var (
	identifierPattern = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[._-][a-z0-9]+)*$`)
	versionPattern    = regexp.MustCompile(`^(?:[0-9]+(?:\.[0-9]+){0,2}(?:[-+][A-Za-z0-9.-]+)?|[0-9]{2}\.(?:0[1-9]|1[0-2])\.(?:0|[1-9][0-9]{0,2})\.[0-9]{6}[1-9][0-9]*)$`)
)

type ValueType string

const (
	TypeString    ValueType = "string"
	TypeInteger   ValueType = "integer"
	TypeNumber    ValueType = "number"
	TypeBoolean   ValueType = "boolean"
	TypeEnum      ValueType = "enum"
	TypeDateTime  ValueType = "datetime"
	TypeDuration  ValueType = "duration"
	TypeObject    ValueType = "object"
	TypeArray     ValueType = "array"
	TypeEntityRef ValueType = "entity-ref"
	TypeFile      ValueType = "file"
	TypeSecret    ValueType = "secret"
)

type FieldConstraints struct {
	MinLength *int     `json:"minLength,omitempty"`
	MaxLength *int     `json:"maxLength,omitempty"`
	Minimum   *float64 `json:"minimum,omitempty"`
	Maximum   *float64 `json:"maximum,omitempty"`
	Pattern   string   `json:"pattern,omitempty"`
	Format    string   `json:"format,omitempty"`
}

type EnumOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type FieldDefinition struct {
	ID          string           `json:"id"`
	Label       string           `json:"label"`
	Description string           `json:"description,omitempty"`
	Type        ValueType        `json:"type"`
	Required    bool             `json:"required,omitempty"`
	ReadOnly    bool             `json:"readOnly,omitempty"`
	Searchable  bool             `json:"searchable,omitempty"`
	Sortable    bool             `json:"sortable,omitempty"`
	Sensitive   bool             `json:"sensitive,omitempty"`
	Default     any              `json:"default,omitempty"`
	Enum        []EnumOption     `json:"enum,omitempty"`
	Object      *ObjectSchema    `json:"object,omitempty"`
	Items       *FieldDefinition `json:"items,omitempty"`
	EntityTypes []string         `json:"entityTypes,omitempty"`
	Constraints FieldConstraints `json:"constraints,omitempty"`
}

type ObjectSchema struct {
	Fields               []FieldDefinition `json:"fields,omitempty"`
	AdditionalProperties bool              `json:"additionalProperties,omitempty"`
}

type RelationDefinition struct {
	ID          string   `json:"id"`
	Label       string   `json:"label"`
	TargetTypes []string `json:"targetTypes"`
	Multiple    bool     `json:"multiple,omitempty"`
	Required    bool     `json:"required,omitempty"`
}

type EntityPermissions struct {
	Read   string `json:"read,omitempty"`
	Create string `json:"create,omitempty"`
	Update string `json:"update,omitempty"`
	Delete string `json:"delete,omitempty"`
}

type EntityDefinition struct {
	ID           string               `json:"id"`
	Version      string               `json:"version"`
	Label        string               `json:"label"`
	PluralLabel  string               `json:"pluralLabel"`
	Description  string               `json:"description,omitempty"`
	Icon         string               `json:"icon,omitempty"`
	DisplayField string               `json:"displayField,omitempty"`
	Fields       []FieldDefinition    `json:"fields"`
	Relations    []RelationDefinition `json:"relations,omitempty"`
	Permissions  EntityPermissions    `json:"permissions,omitempty"`
}

type CommandExecution string

const (
	CommandSync   CommandExecution = "sync"
	CommandWorker CommandExecution = "worker"
	CommandAddon  CommandExecution = "addon"
)

type CommandRetry struct {
	MaxAttempts int    `json:"maxAttempts,omitempty"`
	Strategy    string `json:"strategy,omitempty"`
}

type CommandHandler struct {
	Kind       string `json:"kind"`
	EntityType string `json:"entityType,omitempty"`
}

type CommandDefinition struct {
	ID          string           `json:"id"`
	Version     string           `json:"version"`
	Label       string           `json:"label"`
	Description string           `json:"description,omitempty"`
	Permission  string           `json:"permission,omitempty"`
	Execution   CommandExecution `json:"execution"`
	Idempotent  bool             `json:"idempotent,omitempty"`
	TimeoutMs   int              `json:"timeoutMs,omitempty"`
	Retry       CommandRetry     `json:"retry,omitempty"`
	Priority    int              `json:"priority,omitempty"`
	Input       ObjectSchema     `json:"input,omitempty"`
	Output      ObjectSchema     `json:"output,omitempty"`
	Emits       []string         `json:"emits,omitempty"`
	Handler     *CommandHandler  `json:"handler,omitempty"`
	Addon       string           `json:"addon,omitempty"`
}

type EventDefinition struct {
	ID          string       `json:"id"`
	Version     string       `json:"version"`
	Label       string       `json:"label"`
	Description string       `json:"description,omitempty"`
	Permission  string       `json:"permission,omitempty"`
	Replay      bool         `json:"replay,omitempty"`
	Payload     ObjectSchema `json:"payload,omitempty"`
}

type PermissionDefinition struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Dangerous   bool   `json:"dangerous,omitempty"`
}

type CapabilityDefinition struct {
	ID               string `json:"id"`
	Label            string `json:"label"`
	Description      string `json:"description,omitempty"`
	InterfaceVersion string `json:"interfaceVersion"`
	Cardinality      string `json:"cardinality,omitempty"`
}

type CapabilityRequirement struct {
	ID               string `json:"id"`
	InterfaceVersion string `json:"interfaceVersion"`
	Optional         bool   `json:"optional,omitempty"`
}

type CapabilityProvider struct {
	Capability       string `json:"capability"`
	InterfaceVersion string `json:"interfaceVersion"`
	Provider         string `json:"provider"`
	Priority         int    `json:"priority,omitempty"`
}

// AddonDefinition declares a backend extension executed by the isolated addon
// runtime. v1 deliberately starts with PHP and a small JSONL host protocol.
type AddonDefinition struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Runtime     string   `json:"runtime"`
	Protocol    string   `json:"protocol"`
	Entry       string   `json:"entry"`
	Permissions []string `json:"permissions,omitempty"`
	TimeoutMs   int      `json:"timeoutMs,omitempty"`
	MemoryMB    int      `json:"memoryMb,omitempty"`
}

type BundleRequirements struct {
	CoreModel string `json:"coreModel"`
	Protocol  string `json:"protocol"`
}

// SchemaDefinition registers a bundle-owned JSON Schema document. Entity, command
// and event contracts are registered automatically by the registry; explicit
// documents are intended for settings and other bundle-owned structured data.
type SchemaDefinition struct {
	ID         string `json:"id"`
	Version    string `json:"version"`
	Kind       string `json:"kind"`
	Path       string `json:"path"`
	Resource   string `json:"resource,omitempty"`
	Deprecated bool   `json:"deprecated,omitempty"`
}

// SchemaMigrationDefinition describes a version edge. v1 deliberately supports
// only validate-only migrations; executable data transforms belong to the addon
// runtime rather than to a Nelvi-specific migration language.
type SchemaMigrationDefinition struct {
	Schema     string `json:"schema"`
	From       string `json:"from"`
	To         string `json:"to"`
	Mode       string `json:"mode"`
	Reversible bool   `json:"reversible,omitempty"`
}

// NetworkPolicyDefinition declares the outbound network surface a bundle may use.
// Hosts are exact matches; wildcard/domain suffix matching is deliberately omitted.
type NetworkPolicyDefinition struct {
	Permission string                    `json:"permission"`
	Targets    []NetworkTargetDefinition `json:"targets"`
}

type NetworkTargetDefinition struct {
	Host               string   `json:"host"`
	Schemes            []string `json:"schemes,omitempty"`
	Ports              []int    `json:"ports,omitempty"`
	Methods            []string `json:"methods,omitempty"`
	AllowPrivate       bool     `json:"allowPrivate,omitempty"`
	RateLimitPerMinute int      `json:"rateLimitPerMinute,omitempty"`
	MaxResponseBytes   int64    `json:"maxResponseBytes,omitempty"`
}

type BundleManifest struct {
	ManifestVersion  string                      `json:"manifestVersion"`
	ID               string                      `json:"id"`
	Name             string                      `json:"name"`
	Version          string                      `json:"version"`
	Description      string                      `json:"description,omitempty"`
	Publisher        string                      `json:"publisher,omitempty"`
	Requires         BundleRequirements          `json:"requires"`
	Addons           []AddonDefinition           `json:"addons,omitempty"`
	Permissions      []PermissionDefinition      `json:"permissions,omitempty"`
	Capabilities     []CapabilityDefinition      `json:"capabilities,omitempty"`
	Provides         []CapabilityProvider        `json:"provides,omitempty"`
	RequiresCaps     []CapabilityRequirement     `json:"requiresCapabilities,omitempty"`
	Entities         []EntityDefinition          `json:"entities,omitempty"`
	Commands         []CommandDefinition         `json:"commands,omitempty"`
	Events           []EventDefinition           `json:"events,omitempty"`
	Schemas          []SchemaDefinition          `json:"schemas,omitempty"`
	SchemaMigrations []SchemaMigrationDefinition `json:"schemaMigrations,omitempty"`
	Network          *NetworkPolicyDefinition    `json:"network,omitempty"`
	// Apps is read only so that bundles installed before the current app format still load.
	// Apps are NAR packages; new bundles that declare apps are rejected.
	Apps json.RawMessage `json:"apps,omitempty"`
}

type ValidationIssue struct {
	Path    string `json:"path"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type ValidationError struct {
	Issues []ValidationIssue `json:"issues"`
}

func (e *ValidationError) Error() string {
	if len(e.Issues) == 0 {
		return "validation failed"
	}
	return e.Issues[0].Message
}

func ValidIdentifier(value string) bool {
	return identifierPattern.MatchString(strings.TrimSpace(value))
}
func ValidVersion(value string) bool { return versionPattern.MatchString(strings.TrimSpace(value)) }

func ValidateManifest(manifest BundleManifest) error {
	issues := []ValidationIssue{}
	add := func(path, code, message string) {
		issues = append(issues, ValidationIssue{Path: path, Code: code, Message: message})
	}
	if manifest.ManifestVersion != ManifestVersion {
		add("manifestVersion", "UNSUPPORTED_MANIFEST", "manifestVersion muss nelvi.bundle/1 sein")
	}
	if !ValidIdentifier(manifest.ID) {
		add("id", "INVALID_IDENTIFIER", "Bundle-ID ist ungültig")
	}
	if manifest.ID == "nelvi" || strings.HasPrefix(manifest.ID, "nelvi.") {
		add("id", "RESERVED_NAMESPACE", "Der Namespace nelvi.* ist ausschließlich dem Nelvi Core vorbehalten")
	}
	if strings.TrimSpace(manifest.Name) == "" {
		add("name", "REQUIRED", "Bundle-Name ist erforderlich")
	}
	if !ValidVersion(manifest.Version) {
		add("version", "INVALID_VERSION", "Bundle-Version ist ungültig")
	}
	if manifest.Requires.CoreModel != ModelVersion {
		add("requires.coreModel", "INCOMPATIBLE_CORE_MODEL", "Bundle benötigt einen anderen Nelvi Core-Model-Vertrag")
	}
	if manifest.Requires.Protocol != "nelvi/1" {
		add("requires.protocol", "INCOMPATIBLE_PROTOCOL", "Bundle benötigt einen anderen Nelvi Protocol-Vertrag")
	}

	seen := map[string]string{}
	claim := func(kind, id string) {
		if previous, ok := seen[id]; ok {
			add(kind+"."+id, "DUPLICATE_ID", fmt.Sprintf("ID %s wird bereits als %s verwendet", id, previous))
			return
		}
		seen[id] = kind
		if !ValidIdentifier(id) {
			add(kind+"."+id, "INVALID_IDENTIFIER", fmt.Sprintf("Ungültige ID %s", id))
			return
		}
		if !OwnedBy(manifest.ID, id) {
			add(kind+"."+id, "NAMESPACE_VIOLATION", fmt.Sprintf("%s muss im Namespace %s.* liegen", id, manifest.ID))
		}
	}
	for i := range manifest.Permissions {
		p := &manifest.Permissions[i]
		claim("permission", p.ID)
		if strings.TrimSpace(p.Label) == "" {
			add(p.ID+".label", "REQUIRED", "Permission-Label fehlt")
		}
	}
	for i := range manifest.Capabilities {
		c := &manifest.Capabilities[i]
		claim("capability", c.ID)
		if !ValidVersion(c.InterfaceVersion) {
			add(c.ID+".interfaceVersion", "INVALID_VERSION", "Capability Interface-Version ist ungültig")
		}
		if c.Cardinality != "" && c.Cardinality != "single" && c.Cardinality != "multiple" {
			add(c.ID+".cardinality", "INVALID_VALUE", "Capability cardinality muss single oder multiple sein")
		}
	}
	for i := range manifest.Entities {
		e := &manifest.Entities[i]
		claim("entity", e.ID)
		validateEntity(*e, &issues)
	}
	for i := range manifest.Commands {
		c := &manifest.Commands[i]
		claim("command", c.ID)
		validateCommand(*c, &issues)
	}
	for i := range manifest.Events {
		e := &manifest.Events[i]
		claim("event", e.ID)
		validateEvent(*e, &issues)
	}
	for i := range manifest.Addons {
		addon := &manifest.Addons[i]
		claim("addon", addon.ID)
		if strings.TrimSpace(addon.Name) == "" {
			add(addon.ID+".name", "REQUIRED", "Addon-Name fehlt")
		}
		if addon.Runtime != "php" {
			add(addon.ID+".runtime", "UNSUPPORTED_RUNTIME", "Addon Runtime v1 unterstützt ausschließlich php")
		}
		if addon.Protocol != "nelvi.addon/1" {
			add(addon.ID+".protocol", "INCOMPATIBLE_PROTOCOL", "Addon benötigt protocol=nelvi.addon/1")
		}
		entry := strings.TrimSpace(addon.Entry)
		if entry == "" || strings.HasPrefix(entry, "/") || strings.Contains(entry, "..") || strings.Contains(entry, "\\") || !strings.HasPrefix(entry, "addons/") || !strings.HasSuffix(strings.ToLower(entry), ".php") {
			add(addon.ID+".entry", "INVALID_PATH", "Addon entry muss eine PHP-Datei unter addons/ sein")
		}
		if addon.TimeoutMs < 0 || addon.TimeoutMs > 300000 {
			add(addon.ID+".timeoutMs", "OUT_OF_RANGE", "Addon timeoutMs muss zwischen 0 und 300000 liegen")
		}
		if addon.MemoryMB < 0 || addon.MemoryMB > 1024 {
			add(addon.ID+".memoryMb", "OUT_OF_RANGE", "Addon memoryMb muss zwischen 0 und 1024 liegen")
		}
		for _, permission := range addon.Permissions {
			if !ValidIdentifier(permission) || !OwnedBy(manifest.ID, permission) {
				add(addon.ID+".permissions", "INVALID_PERMISSION", "Addon-Permissions müssen im Bundle-Namespace liegen")
			}
		}
	}
	for i := range manifest.Schemas {
		schema := &manifest.Schemas[i]
		claim("schema", schema.ID)
		if !ValidVersion(schema.Version) {
			add(schema.ID+".version", "INVALID_VERSION", "Schema-Version ist ungültig")
		}
		if schema.Kind != "settings" && schema.Kind != "custom" {
			add(schema.ID+".kind", "INVALID_VALUE", "Explizite Schemas unterstützen in v1 nur settings oder custom; Entity/Command/Event-Schemas werden automatisch registriert")
		}
		path := strings.TrimSpace(schema.Path)
		if path == "" || strings.HasPrefix(path, "/") || strings.Contains(path, "..") || strings.Contains(path, "\\") || !strings.HasPrefix(path, "schemas/") || !strings.HasSuffix(strings.ToLower(path), ".json") {
			add(schema.ID+".path", "INVALID_PATH", "Schema path muss eine JSON-Datei unter schemas/ sein")
		}
		if schema.Resource != "" {
			if !ValidIdentifier(schema.Resource) || !OwnedBy(manifest.ID, schema.Resource) {
				add(schema.ID+".resource", "INVALID_RESOURCE", "Schema resource muss im Bundle-Namespace liegen")
			}
		}
	}
	migrationEdges := map[string]bool{}
	for i, migration := range manifest.SchemaMigrations {
		path := fmt.Sprintf("schemaMigrations[%d]", i)
		if !ValidIdentifier(migration.Schema) || !OwnedBy(manifest.ID, migration.Schema) {
			add(path+".schema", "INVALID_SCHEMA", "Migration schema muss im Bundle-Namespace liegen")
		}
		if !ValidVersion(migration.From) || !ValidVersion(migration.To) || migration.From == migration.To {
			add(path, "INVALID_VERSION_EDGE", "Migration benötigt unterschiedliche gültige from/to-Versionen")
		}
		if migration.Mode != "validate" {
			add(path+".mode", "UNSUPPORTED_MIGRATION_MODE", "Schema Migration v1 unterstützt ausschließlich mode=validate")
		}
		edge := migration.Schema + "\x00" + migration.From + "\x00" + migration.To
		if migrationEdges[edge] {
			add(path, "DUPLICATE_MIGRATION", "Schema-Migrationskante ist doppelt")
		}
		migrationEdges[edge] = true
	}

	if manifest.Network != nil {
		network := manifest.Network
		if !ValidIdentifier(network.Permission) || !OwnedBy(manifest.ID, network.Permission) {
			add("network.permission", "INVALID_PERMISSION", "Network-Permission muss im Bundle-Namespace liegen")
		}
		if len(network.Targets) == 0 {
			add("network.targets", "REQUIRED", "Network-Policy benötigt mindestens ein Ziel")
		}
		seenTargets := map[string]bool{}
		for i, target := range network.Targets {
			path := fmt.Sprintf("network.targets[%d]", i)
			host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(target.Host), "."))
			if !validNetworkHost(host) {
				add(path+".host", "INVALID_HOST", "Network-Ziel benötigt einen exakten Hostnamen oder eine IP-Adresse")
			}
			if seenTargets[host] {
				add(path+".host", "DUPLICATE_HOST", "Network-Zielhost ist doppelt")
			}
			seenTargets[host] = true
			for _, scheme := range target.Schemes {
				if scheme != "http" && scheme != "https" {
					add(path+".schemes", "INVALID_SCHEME", "Network-Scheme muss http oder https sein")
				}
			}
			for _, port := range target.Ports {
				if port < 1 || port > 65535 {
					add(path+".ports", "INVALID_PORT", "Network-Port muss zwischen 1 und 65535 liegen")
				}
			}
			for _, method := range target.Methods {
				switch strings.ToUpper(strings.TrimSpace(method)) {
				case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE":
				default:
					add(path+".methods", "INVALID_METHOD", "Network-Methode wird vom Gateway nicht unterstützt")
				}
			}
			if target.RateLimitPerMinute < 0 || target.RateLimitPerMinute > 100000 {
				add(path+".rateLimitPerMinute", "OUT_OF_RANGE", "Network-Rate-Limit ist außerhalb des erlaubten Bereichs")
			}
			if target.MaxResponseBytes < 0 || target.MaxResponseBytes > 64*1024*1024 {
				add(path+".maxResponseBytes", "OUT_OF_RANGE", "Network-Response-Limit ist außerhalb des erlaubten Bereichs")
			}
		}
	}

	for _, provider := range manifest.Provides {
		if !ValidIdentifier(provider.Capability) {
			add("provides", "INVALID_IDENTIFIER", "Provider-Capability ist ungültig")
		}
		if !ValidIdentifier(provider.Provider) || !OwnedBy(manifest.ID, provider.Provider) {
			add("provides", "INVALID_PROVIDER", "Provider-ID muss im Bundle-Namespace liegen")
		}
		if !ValidVersion(provider.InterfaceVersion) {
			add("provides", "INVALID_VERSION", "Provider Interface-Version ist ungültig")
		}
	}
	for _, requirement := range manifest.RequiresCaps {
		if !ValidIdentifier(requirement.ID) {
			add("requiresCapabilities", "INVALID_IDENTIFIER", "Capability-Anforderung ist ungültig")
		}
		if !ValidVersion(requirement.InterfaceVersion) {
			add("requiresCapabilities", "INVALID_VERSION", "Capability-Anforderung hat ungültige Interface-Version")
		}
	}
	if len(issues) > 0 {
		return &ValidationError{Issues: issues}
	}
	return nil
}

func validNetworkHost(host string) bool {
	host = strings.TrimSpace(strings.ToLower(host))
	if host == "" || len(host) > 253 || strings.ContainsAny(host, "/\\@?#:* \t\r\n") {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

func OwnedBy(bundleID, id string) bool {
	return strings.HasPrefix(id, strings.TrimSuffix(bundleID, ".")+".")
}

func validateEntity(entity EntityDefinition, issues *[]ValidationIssue) {
	add := func(path, code, message string) {
		*issues = append(*issues, ValidationIssue{Path: path, Code: code, Message: message})
	}
	if !ValidVersion(entity.Version) {
		add(entity.ID+".version", "INVALID_VERSION", "Entity-Version ist ungültig")
	}
	if strings.TrimSpace(entity.Label) == "" || strings.TrimSpace(entity.PluralLabel) == "" {
		add(entity.ID, "REQUIRED", "Entity Label und PluralLabel sind erforderlich")
	}
	if strings.TrimSpace(entity.Permissions.Read) == "" {
		add(entity.ID+".permissions.read", "REQUIRED", "Bundle-Entities benötigen immer eine explizite Lese-Permission")
	}
	for _, field := range entity.Fields {
		if field.Type == TypeSecret {
			add(entity.ID+".fields."+field.ID, "SECRET_NOT_ALLOWED", "Secret-Felder gehören nicht in Entity-Daten; verwende später den Nelvi Secret Vault")
		}
	}
	validateFields(entity.ID+".fields", entity.Fields, issues)
	if entity.DisplayField != "" && !fieldExists(entity.Fields, entity.DisplayField) {
		add(entity.ID+".displayField", "UNKNOWN_FIELD", "displayField verweist auf ein unbekanntes Feld")
	}
	seenRelations := map[string]bool{}
	for _, relation := range entity.Relations {
		if !ValidIdentifier(relation.ID) || strings.Contains(relation.ID, ".") {
			add(entity.ID+".relations", "INVALID_IDENTIFIER", "Relation-ID muss eine einfache lokale ID sein")
		}
		if seenRelations[relation.ID] {
			add(entity.ID+".relations."+relation.ID, "DUPLICATE_ID", "Relation-ID ist doppelt")
		}
		seenRelations[relation.ID] = true
		if len(relation.TargetTypes) == 0 {
			add(entity.ID+".relations."+relation.ID, "REQUIRED", "Relation benötigt mindestens einen Zieltyp")
		}
		for _, target := range relation.TargetTypes {
			if !ValidIdentifier(target) {
				add(entity.ID+".relations."+relation.ID, "INVALID_IDENTIFIER", "Ungültiger Relation-Zieltyp")
			}
		}
	}
}

func validateCommand(command CommandDefinition, issues *[]ValidationIssue) {
	add := func(path, code, message string) {
		*issues = append(*issues, ValidationIssue{Path: path, Code: code, Message: message})
	}
	if !ValidVersion(command.Version) {
		add(command.ID+".version", "INVALID_VERSION", "Command-Version ist ungültig")
	}
	if strings.TrimSpace(command.Label) == "" {
		add(command.ID+".label", "REQUIRED", "Command-Label fehlt")
	}
	if strings.TrimSpace(command.Permission) == "" {
		add(command.ID+".permission", "REQUIRED", "Bundle-Commands benötigen immer eine explizite Permission")
	}
	if command.Execution != CommandSync && command.Execution != CommandWorker && command.Execution != CommandAddon {
		add(command.ID+".execution", "INVALID_VALUE", "Command execution muss sync, worker oder addon sein")
	}
	if command.TimeoutMs < 0 || command.TimeoutMs > 3_600_000 {
		add(command.ID+".timeoutMs", "OUT_OF_RANGE", "Command timeoutMs ist außerhalb des erlaubten Bereichs")
	}
	if command.Priority < -100 || command.Priority > 100 {
		add(command.ID+".priority", "OUT_OF_RANGE", "Command priority muss zwischen -100 und 100 liegen")
	}
	if command.Retry.MaxAttempts < 0 || command.Retry.MaxAttempts > 100 {
		add(command.ID+".retry.maxAttempts", "OUT_OF_RANGE", "maxAttempts ist außerhalb des erlaubten Bereichs")
	}
	if command.Retry.Strategy != "" && command.Retry.Strategy != "fixed" && command.Retry.Strategy != "exponential" {
		add(command.ID+".retry.strategy", "INVALID_VALUE", "Retry strategy muss fixed oder exponential sein")
	}
	if command.Execution == CommandAddon {
		if !ValidIdentifier(command.Addon) {
			add(command.ID+".addon", "REQUIRED", "Addon-Commands benötigen eine gültige addon-ID")
		}
		if command.Handler != nil {
			add(command.ID+".handler", "INVALID_HANDLER", "Addon-Commands dürfen keinen deklarativen Core-Handler besitzen")
		}
	}
	if command.Execution == CommandWorker {
		if !command.Idempotent {
			add(command.ID+".idempotent", "REQUIRED", "Worker-Commands müssen idempotent deklariert sein")
		}
		hasAddon := strings.TrimSpace(command.Addon) != ""
		hasHandler := command.Handler != nil
		if hasAddon == hasHandler {
			add(command.ID+".execution", "WORKER_IMPLEMENTATION_REQUIRED", "Worker-Commands benötigen genau einen Handler oder ein Addon")
		}
		if hasAddon && !ValidIdentifier(command.Addon) {
			add(command.ID+".addon", "INVALID_IDENTIFIER", "Worker-Addon-ID ist ungültig")
		}
	}
	if command.Execution == CommandSync && strings.TrimSpace(command.Addon) != "" {
		add(command.ID+".addon", "INVALID_ADDON", "sync-Commands dürfen kein Addon referenzieren")
	}
	if command.Handler != nil {
		if command.Execution == CommandAddon {
			add(command.ID+".handler", "INVALID_HANDLER", "Addon-Commands dürfen keinen deklarativen Handler besitzen")
		}
		switch command.Handler.Kind {
		case "entity.create", "entity.update", "entity.delete":
			if !ValidIdentifier(command.Handler.EntityType) {
				add(command.ID+".handler.entityType", "INVALID_IDENTIFIER", "Handler benötigt einen gültigen Entity-Typ")
			}
		default:
			add(command.ID+".handler.kind", "INVALID_HANDLER", "Unbekannter deklarativer Command-Handler")
		}
	}
	validateFields(command.ID+".input", command.Input.Fields, issues)
	validateFields(command.ID+".output", command.Output.Fields, issues)
	for _, event := range command.Emits {
		if !ValidIdentifier(event) {
			add(command.ID+".emits", "INVALID_IDENTIFIER", "Command referenziert ungültige Event-ID")
		}
	}
}

func validateEvent(event EventDefinition, issues *[]ValidationIssue) {
	add := func(path, code, message string) {
		*issues = append(*issues, ValidationIssue{Path: path, Code: code, Message: message})
	}
	if !ValidVersion(event.Version) {
		add(event.ID+".version", "INVALID_VERSION", "Event-Version ist ungültig")
	}
	if strings.TrimSpace(event.Label) == "" {
		add(event.ID+".label", "REQUIRED", "Event-Label fehlt")
	}
	if strings.TrimSpace(event.Permission) == "" {
		add(event.ID+".permission", "REQUIRED", "Bundle-Events benötigen immer eine explizite Permission")
	}
	validateFields(event.ID+".payload", event.Payload.Fields, issues)
}

func validateFields(path string, fields []FieldDefinition, issues *[]ValidationIssue) {
	seen := map[string]bool{}
	for _, field := range fields {
		fieldPath := path + "." + field.ID
		if !ValidIdentifier(field.ID) || strings.Contains(field.ID, ".") {
			*issues = append(*issues, ValidationIssue{Path: fieldPath, Code: "INVALID_IDENTIFIER", Message: "Feld-ID muss eine einfache lokale ID sein"})
		}
		if seen[field.ID] {
			*issues = append(*issues, ValidationIssue{Path: fieldPath, Code: "DUPLICATE_ID", Message: "Feld-ID ist doppelt"})
		}
		seen[field.ID] = true
		if strings.TrimSpace(field.Label) == "" {
			*issues = append(*issues, ValidationIssue{Path: fieldPath + ".label", Code: "REQUIRED", Message: "Feld-Label fehlt"})
		}
		switch field.Type {
		case TypeString, TypeInteger, TypeNumber, TypeBoolean, TypeDateTime, TypeDuration, TypeFile, TypeSecret:
		case TypeEnum:
			if len(field.Enum) == 0 {
				*issues = append(*issues, ValidationIssue{Path: fieldPath + ".enum", Code: "REQUIRED", Message: "Enum-Feld benötigt Optionen"})
			}
			values := map[string]bool{}
			for _, option := range field.Enum {
				if strings.TrimSpace(option.Value) == "" || values[option.Value] {
					*issues = append(*issues, ValidationIssue{Path: fieldPath + ".enum", Code: "INVALID_ENUM", Message: "Enum-Werte müssen eindeutig und nicht leer sein"})
				}
				values[option.Value] = true
			}
		case TypeObject:
			if field.Object == nil {
				*issues = append(*issues, ValidationIssue{Path: fieldPath + ".object", Code: "REQUIRED", Message: "Object-Feld benötigt object-Schema"})
			} else {
				validateFields(fieldPath+".object", field.Object.Fields, issues)
			}
		case TypeArray:
			if field.Items == nil {
				*issues = append(*issues, ValidationIssue{Path: fieldPath + ".items", Code: "REQUIRED", Message: "Array-Feld benötigt items-Schema"})
			}
		case TypeEntityRef:
			if len(field.EntityTypes) == 0 {
				*issues = append(*issues, ValidationIssue{Path: fieldPath + ".entityTypes", Code: "REQUIRED", Message: "Entity-Ref benötigt erlaubte Entity-Typen"})
			}
		default:
			*issues = append(*issues, ValidationIssue{Path: fieldPath + ".type", Code: "INVALID_TYPE", Message: "Unbekannter Feldtyp"})
		}
		c := field.Constraints
		if c.MinLength != nil && c.MaxLength != nil && *c.MinLength > *c.MaxLength {
			*issues = append(*issues, ValidationIssue{Path: fieldPath + ".constraints", Code: "INVALID_RANGE", Message: "minLength darf maxLength nicht überschreiten"})
		}
		if c.Minimum != nil && c.Maximum != nil && *c.Minimum > *c.Maximum {
			*issues = append(*issues, ValidationIssue{Path: fieldPath + ".constraints", Code: "INVALID_RANGE", Message: "minimum darf maximum nicht überschreiten"})
		}
		if c.Pattern != "" {
			if _, err := regexp.Compile(c.Pattern); err != nil {
				*issues = append(*issues, ValidationIssue{Path: fieldPath + ".constraints.pattern", Code: "INVALID_PATTERN", Message: "Regex-Pattern ist ungültig"})
			}
		}
	}
}

func fieldExists(fields []FieldDefinition, id string) bool {
	for _, field := range fields {
		if field.ID == id {
			return true
		}
	}
	return false
}

func ValidateObject(schema ObjectSchema, value map[string]any) error {
	issues := []ValidationIssue{}
	definitions := map[string]FieldDefinition{}
	for _, field := range schema.Fields {
		definitions[field.ID] = field
		raw, ok := value[field.ID]
		if !ok || raw == nil {
			if field.Required {
				issues = append(issues, ValidationIssue{Path: field.ID, Code: "REQUIRED", Message: fmt.Sprintf("%s ist erforderlich", field.Label)})
			}
			continue
		}
		validateValue(field.ID, field, raw, &issues)
	}
	if !schema.AdditionalProperties {
		keys := make([]string, 0, len(value))
		for key := range value {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if _, ok := definitions[key]; !ok {
				issues = append(issues, ValidationIssue{Path: key, Code: "UNKNOWN_FIELD", Message: fmt.Sprintf("Unbekanntes Feld %s", key)})
			}
		}
	}
	if len(issues) > 0 {
		return &ValidationError{Issues: issues}
	}
	return nil
}

// ValidateFieldValue validates one value against a registered field contract.
// It is used by APIs such as entity filters so invalid client input fails
// explicitly instead of silently producing an empty result set.
func ValidateFieldValue(field FieldDefinition, value any) error {
	issues := []ValidationIssue{}
	validateValue(field.ID, field, value, &issues)
	if len(issues) > 0 {
		return &ValidationError{Issues: issues}
	}
	return nil
}

func validateValue(path string, field FieldDefinition, value any, issues *[]ValidationIssue) {
	invalid := func(code, msg string) {
		*issues = append(*issues, ValidationIssue{Path: path, Code: code, Message: msg})
	}
	switch field.Type {
	case TypeString, TypeDateTime, TypeDuration, TypeFile, TypeSecret:
		s, ok := value.(string)
		if !ok {
			invalid("TYPE_MISMATCH", fmt.Sprintf("%s muss Text sein", field.Label))
			return
		}
		validateString(path, field, s, issues)
	case TypeInteger:
		if !isInteger(value) {
			invalid("TYPE_MISMATCH", fmt.Sprintf("%s muss eine Ganzzahl sein", field.Label))
			return
		}
		validateNumber(path, field, toFloat(value), issues)
	case TypeNumber:
		if !isNumber(value) {
			invalid("TYPE_MISMATCH", fmt.Sprintf("%s muss eine Zahl sein", field.Label))
			return
		}
		validateNumber(path, field, toFloat(value), issues)
	case TypeBoolean:
		if _, ok := value.(bool); !ok {
			invalid("TYPE_MISMATCH", fmt.Sprintf("%s muss true oder false sein", field.Label))
		}
	case TypeEnum:
		s, ok := value.(string)
		if !ok {
			invalid("TYPE_MISMATCH", fmt.Sprintf("%s muss ein Enum-Wert sein", field.Label))
			return
		}
		found := false
		for _, option := range field.Enum {
			if option.Value == s {
				found = true
				break
			}
		}
		if !found {
			invalid("INVALID_ENUM", fmt.Sprintf("%s enthält einen nicht erlaubten Wert", field.Label))
		}
	case TypeObject:
		obj, ok := value.(map[string]any)
		if !ok {
			invalid("TYPE_MISMATCH", fmt.Sprintf("%s muss ein Objekt sein", field.Label))
			return
		}
		if field.Object != nil {
			if err := ValidateObject(*field.Object, obj); err != nil {
				if ve, ok := err.(*ValidationError); ok {
					for _, issue := range ve.Issues {
						issue.Path = path + "." + issue.Path
						*issues = append(*issues, issue)
					}
				}
			}
		}
	case TypeArray:
		arr, ok := value.([]any)
		if !ok {
			invalid("TYPE_MISMATCH", fmt.Sprintf("%s muss eine Liste sein", field.Label))
			return
		}
		if field.Items != nil {
			for i, item := range arr {
				validateValue(fmt.Sprintf("%s[%d]", path, i), *field.Items, item, issues)
			}
		}
	case TypeEntityRef:
		obj, ok := value.(map[string]any)
		if !ok {
			invalid("TYPE_MISMATCH", fmt.Sprintf("%s muss eine Entity-Referenz sein", field.Label))
			return
		}
		typ, _ := obj["type"].(string)
		id, _ := obj["id"].(string)
		if typ == "" || id == "" {
			invalid("INVALID_ENTITY_REF", fmt.Sprintf("%s benötigt type und id", field.Label))
			return
		}
		allowed := false
		for _, candidate := range field.EntityTypes {
			if candidate == typ {
				allowed = true
				break
			}
		}
		if !allowed {
			invalid("INVALID_ENTITY_REF", fmt.Sprintf("Entity-Typ %s ist für %s nicht erlaubt", typ, field.Label))
		}
	}
}

func validateString(path string, field FieldDefinition, value string, issues *[]ValidationIssue) {
	c := field.Constraints
	length := len([]rune(value))
	if c.MinLength != nil && length < *c.MinLength {
		*issues = append(*issues, ValidationIssue{Path: path, Code: "TOO_SHORT", Message: fmt.Sprintf("%s ist zu kurz", field.Label)})
	}
	if c.MaxLength != nil && length > *c.MaxLength {
		*issues = append(*issues, ValidationIssue{Path: path, Code: "TOO_LONG", Message: fmt.Sprintf("%s ist zu lang", field.Label)})
	}
	if c.Pattern != "" {
		if re, err := regexp.Compile(c.Pattern); err == nil && !re.MatchString(value) {
			*issues = append(*issues, ValidationIssue{Path: path, Code: "PATTERN_MISMATCH", Message: fmt.Sprintf("%s hat ein ungültiges Format", field.Label)})
		}
	}
}
func validateNumber(path string, field FieldDefinition, value float64, issues *[]ValidationIssue) {
	c := field.Constraints
	if c.Minimum != nil && value < *c.Minimum {
		*issues = append(*issues, ValidationIssue{Path: path, Code: "TOO_SMALL", Message: fmt.Sprintf("%s ist zu klein", field.Label)})
	}
	if c.Maximum != nil && value > *c.Maximum {
		*issues = append(*issues, ValidationIssue{Path: path, Code: "TOO_LARGE", Message: fmt.Sprintf("%s ist zu groß", field.Label)})
	}
}
func isNumber(v any) bool {
	switch v.(type) {
	case float64, float32, int, int32, int64, uint, uint32, uint64, json.Number:
		return true
	}
	return false
}
func isInteger(v any) bool { f := toFloat(v); return !math.IsNaN(f) && math.Trunc(f) == f }
func toFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int32:
		return float64(n)
	case int64:
		return float64(n)
	case uint:
		return float64(n)
	case uint32:
		return float64(n)
	case uint64:
		return float64(n)
	case json.Number:
		f, _ := n.Float64()
		return f
	}
	return math.NaN()
}

func DecodeObject(raw json.RawMessage) (map[string]any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return map[string]any{}, nil
	}
	var value map[string]any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if value == nil {
		return nil, errors.New("object required")
	}
	return normalizeNumbers(value).(map[string]any), nil
}
func normalizeNumbers(value any) any {
	switch current := value.(type) {
	case json.Number:
		if i, err := current.Int64(); err == nil {
			return i
		}
		f, _ := current.Float64()
		return f
	case map[string]any:
		for k, v := range current {
			current[k] = normalizeNumbers(v)
		}
		return current
	case []any:
		for i, v := range current {
			current[i] = normalizeNumbers(v)
		}
		return current
	default:
		return current
	}
}
