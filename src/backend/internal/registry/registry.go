package registry

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"nelvi/internal/coremodel"
)

type Source struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Version string `json:"version"`
}

type RegisteredEntity struct {
	Definition coremodel.EntityDefinition `json:"definition"`
	Source     Source                     `json:"source"`
}
type RegisteredCommand struct {
	Definition coremodel.CommandDefinition `json:"definition"`
	Source     Source                      `json:"source"`
}
type RegisteredEvent struct {
	Definition coremodel.EventDefinition `json:"definition"`
	Source     Source                    `json:"source"`
}
type RegisteredPermission struct {
	Definition coremodel.PermissionDefinition `json:"definition"`
	Source     Source                         `json:"source"`
}
type RegisteredCapability struct {
	Definition coremodel.CapabilityDefinition `json:"definition"`
	Source     Source                         `json:"source"`
}
type RegisteredAddon struct {
	Definition coremodel.AddonDefinition `json:"definition"`
	Source     Source                    `json:"source"`
}
type RegisteredNetworkPolicy struct {
	Definition coremodel.NetworkPolicyDefinition `json:"definition"`
	Source     Source                            `json:"source"`
}

type BundleInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
	Publisher   string `json:"publisher,omitempty"`
	Path        string `json:"-"`
}

type Snapshot struct {
	Generation       uint64                         `json:"generation"`
	LoadedAt         time.Time                      `json:"loadedAt"`
	CoreModel        string                         `json:"coreModel"`
	Protocol         string                         `json:"protocol"`
	Bundles          []BundleInfo                   `json:"bundles"`
	Addons           []RegisteredAddon              `json:"addons"`
	Entities         []RegisteredEntity             `json:"entities"`
	Commands         []RegisteredCommand            `json:"commands"`
	Events           []RegisteredEvent              `json:"events"`
	Permissions      []RegisteredPermission         `json:"permissions"`
	Capabilities     []RegisteredCapability         `json:"capabilities"`
	Providers        []coremodel.CapabilityProvider `json:"providers"`
	Requirements     []CapabilityNeed               `json:"capabilityRequirements"`
	Schemas          []SchemaSummary                `json:"schemas"`
	SchemaMigrations []RegisteredSchemaMigration    `json:"schemaMigrations"`
	NetworkPolicies  []RegisteredNetworkPolicy      `json:"networkPolicies"`
}

type CapabilityNeed struct {
	BundleID         string `json:"bundleId"`
	ID               string `json:"id"`
	InterfaceVersion string `json:"interfaceVersion"`
	Optional         bool   `json:"optional"`
	Satisfied        bool   `json:"satisfied"`
	Providers        int    `json:"providers"`
}

type Registry struct {
	mu               sync.RWMutex
	generation       uint64
	loadedAt         time.Time
	bundles          map[string]BundleInfo
	addons           map[string]RegisteredAddon
	entities         map[string]RegisteredEntity
	commands         map[string]RegisteredCommand
	events           map[string]RegisteredEvent
	permissions      map[string]RegisteredPermission
	capabilities     map[string]RegisteredCapability
	providers        []coremodel.CapabilityProvider
	requirements     map[string][]coremodel.CapabilityRequirement
	schemas          map[string]RegisteredSchema
	schemaMigrations []RegisteredSchemaMigration
	networkPolicies  map[string]RegisteredNetworkPolicy
}

func New() *Registry {
	r := &Registry{}
	r.reset()
	r.registerCore()
	r.generation = 1
	r.loadedAt = time.Now().UTC()
	return r
}

func Build(manifests []LoadedManifest, generation uint64) (*Registry, error) {
	r := New()
	if generation > 0 {
		r.generation = generation
	}
	for _, loaded := range manifests {
		if err := r.RegisterBundle(loaded.Manifest, loaded.Path, loaded.SchemaDocuments...); err != nil {
			return nil, err
		}
	}
	if err := r.Finalize(); err != nil {
		return nil, err
	}
	r.loadedAt = time.Now().UTC()
	return r, nil
}

type LoadedManifest struct {
	Manifest        coremodel.BundleManifest
	Path            string
	SchemaDocuments []LoadedSchemaDocument
}

func (r *Registry) reset() {
	r.bundles = map[string]BundleInfo{}
	r.addons = map[string]RegisteredAddon{}
	r.entities = map[string]RegisteredEntity{}
	r.commands = map[string]RegisteredCommand{}
	r.events = map[string]RegisteredEvent{}
	r.permissions = map[string]RegisteredPermission{}
	r.capabilities = map[string]RegisteredCapability{}
	r.providers = []coremodel.CapabilityProvider{}
	r.requirements = map[string][]coremodel.CapabilityRequirement{}
	r.schemas = map[string]RegisteredSchema{}
	r.schemaMigrations = []RegisteredSchemaMigration{}
	r.networkPolicies = map[string]RegisteredNetworkPolicy{}
}

func (r *Registry) RegisterBundle(manifest coremodel.BundleManifest, path string, documents ...LoadedSchemaDocument) error {
	if err := coremodel.ValidateManifest(manifest); err != nil {
		return fmt.Errorf("bundle %s: %w", manifest.ID, err)
	}
	source := Source{Kind: "bundle", ID: manifest.ID, Version: manifest.Version}
	schemas, err := schemasFromManifest(manifest, documents, source)
	if err != nil {
		return fmt.Errorf("bundle %s schemas: %w", manifest.ID, err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.bundles[manifest.ID]; exists {
		return fmt.Errorf("bundle %s ist bereits registriert", manifest.ID)
	}
	claims := []struct{ kind, id string }{}
	for _, v := range manifest.Addons {
		claims = append(claims, struct{ kind, id string }{"addon", v.ID})
	}
	for _, v := range manifest.Entities {
		claims = append(claims, struct{ kind, id string }{"entity", v.ID})
	}
	for _, v := range manifest.Commands {
		claims = append(claims, struct{ kind, id string }{"command", v.ID})
	}
	for _, v := range manifest.Events {
		claims = append(claims, struct{ kind, id string }{"event", v.ID})
	}
	for _, v := range manifest.Permissions {
		claims = append(claims, struct{ kind, id string }{"permission", v.ID})
	}
	for _, v := range manifest.Capabilities {
		claims = append(claims, struct{ kind, id string }{"capability", v.ID})
	}
	for _, v := range schemas {
		claims = append(claims, struct{ kind, id string }{"schema", v.Summary.ID})
	}
	claimSeen := map[string]string{}
	for _, claim := range claims {
		if previous, ok := claimSeen[claim.id]; ok {
			return fmt.Errorf("%s %s kollidiert innerhalb des Bundles mit %s", claim.kind, claim.id, previous)
		}
		claimSeen[claim.id] = claim.kind
		if owner := r.ownerOf(claim.id); owner != "" {
			return fmt.Errorf("%s %s kollidiert mit %s", claim.kind, claim.id, owner)
		}
	}

	r.bundles[manifest.ID] = BundleInfo{ID: manifest.ID, Name: manifest.Name, Version: manifest.Version, Description: manifest.Description, Publisher: manifest.Publisher, Path: path}
	for _, v := range manifest.Addons {
		r.addons[v.ID] = RegisteredAddon{Definition: v, Source: source}
	}
	for _, v := range manifest.Entities {
		r.entities[v.ID] = RegisteredEntity{Definition: v, Source: source}
	}
	for _, v := range manifest.Commands {
		r.commands[v.ID] = RegisteredCommand{Definition: v, Source: source}
	}
	for _, v := range manifest.Events {
		r.events[v.ID] = RegisteredEvent{Definition: v, Source: source}
	}
	for _, v := range manifest.Permissions {
		r.permissions[v.ID] = RegisteredPermission{Definition: v, Source: source}
	}
	for _, v := range manifest.Capabilities {
		r.capabilities[v.ID] = RegisteredCapability{Definition: v, Source: source}
	}
	for _, schema := range schemas {
		r.schemas[schema.Summary.ID] = schema
	}
	for _, migration := range manifest.SchemaMigrations {
		r.schemaMigrations = append(r.schemaMigrations, RegisteredSchemaMigration{Definition: migration, Source: source})
	}
	r.providers = append(r.providers, manifest.Provides...)
	r.requirements[manifest.ID] = append([]coremodel.CapabilityRequirement(nil), manifest.RequiresCaps...)
	if manifest.Network != nil {
		r.networkPolicies[manifest.ID] = RegisteredNetworkPolicy{Definition: *manifest.Network, Source: source}
	}
	return nil
}

func (r *Registry) NetworkPolicy(bundleID string) (RegisteredNetworkPolicy, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	item, ok := r.networkPolicies[strings.TrimSpace(bundleID)]
	return item, ok
}

func (r *Registry) NetworkPolicies() []RegisteredNetworkPolicy {
	r.mu.RLock()
	defer r.mu.RUnlock()
	items := make([]RegisteredNetworkPolicy, 0, len(r.networkPolicies))
	for _, item := range r.networkPolicies {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Source.ID < items[j].Source.ID })
	return items
}

func (r *Registry) Finalize() error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var problems []string
	for id, command := range r.commands {
		if permission := strings.TrimSpace(command.Definition.Permission); permission != "" {
			if _, ok := r.permissions[permission]; !ok {
				problems = append(problems, fmt.Sprintf("command %s referenziert unbekannte Permission %s", id, permission))
			}
		}
		for _, event := range command.Definition.Emits {
			if _, ok := r.events[event]; !ok {
				problems = append(problems, fmt.Sprintf("command %s referenziert unbekanntes Event %s", id, event))
			}
		}
		if command.Definition.Execution == coremodel.CommandAddon || (command.Definition.Execution == coremodel.CommandWorker && strings.TrimSpace(command.Definition.Addon) != "") {
			addon, ok := r.addons[command.Definition.Addon]
			if !ok {
				problems = append(problems, fmt.Sprintf("command %s referenziert unbekanntes Addon %s", id, command.Definition.Addon))
			} else if command.Source.Kind == "bundle" && addon.Source.ID != command.Source.ID {
				problems = append(problems, fmt.Sprintf("command %s darf Addon %s aus Bundle %s nicht verwenden", id, command.Definition.Addon, addon.Source.ID))
			}
		}
		if handler := command.Definition.Handler; handler != nil {
			entity, ok := r.entities[handler.EntityType]
			if !ok {
				problems = append(problems, fmt.Sprintf("command %s handler referenziert unbekannten Entity-Typ %s", id, handler.EntityType))
			} else if command.Source.Kind == "bundle" && entity.Source.ID != command.Source.ID {
				problems = append(problems, fmt.Sprintf("command %s darf keinen deklarativen Handler auf Entity %s aus Bundle %s registrieren", id, handler.EntityType, entity.Source.ID))
			}
		}
	}
	for id, addon := range r.addons {
		for _, permission := range addon.Definition.Permissions {
			registered, ok := r.permissions[permission]
			if !ok {
				problems = append(problems, fmt.Sprintf("addon %s referenziert unbekannte Permission %s", id, permission))
			} else if addon.Source.Kind == "bundle" && registered.Source.ID != addon.Source.ID {
				problems = append(problems, fmt.Sprintf("addon %s darf Permission %s aus Bundle %s nicht verwenden", id, permission, registered.Source.ID))
			}
		}
	}
	for id, event := range r.events {
		if permission := strings.TrimSpace(event.Definition.Permission); permission != "" {
			if _, ok := r.permissions[permission]; !ok {
				problems = append(problems, fmt.Sprintf("event %s referenziert unbekannte Permission %s", id, permission))
			}
		}
	}
	for id, entity := range r.entities {
		for _, permission := range []string{entity.Definition.Permissions.Read, entity.Definition.Permissions.Create, entity.Definition.Permissions.Update, entity.Definition.Permissions.Delete} {
			if permission != "" {
				if _, ok := r.permissions[permission]; !ok {
					problems = append(problems, fmt.Sprintf("entity %s referenziert unbekannte Permission %s", id, permission))
				}
			}
		}
		for _, relation := range entity.Definition.Relations {
			for _, target := range relation.TargetTypes {
				if _, ok := r.entities[target]; !ok {
					problems = append(problems, fmt.Sprintf("entity %s relation %s referenziert unbekannten Entity-Typ %s", id, relation.ID, target))
				}
			}
		}
	}
	for bundleID, policy := range r.networkPolicies {
		permission, ok := r.permissions[policy.Definition.Permission]
		if !ok {
			problems = append(problems, fmt.Sprintf("bundle %s network policy referenziert unbekannte Permission %s", bundleID, policy.Definition.Permission))
		} else if permission.Source.Kind != "bundle" || permission.Source.ID != bundleID {
			problems = append(problems, fmt.Sprintf("bundle %s network policy darf Permission %s aus %s nicht verwenden", bundleID, policy.Definition.Permission, permission.Source.ID))
		}
	}
	for _, provider := range r.providers {
		capability, ok := r.capabilities[provider.Capability]
		if !ok {
			problems = append(problems, fmt.Sprintf("provider %s referenziert unbekannte Capability %s", provider.Provider, provider.Capability))
			continue
		}
		if capability.Definition.InterfaceVersion != provider.InterfaceVersion {
			problems = append(problems, fmt.Sprintf("provider %s Interface-Version %s passt nicht zu %s", provider.Provider, provider.InterfaceVersion, capability.Definition.InterfaceVersion))
		}
	}
	for capabilityID, capability := range r.capabilities {
		if capability.Definition.Cardinality == "single" && r.providerCount(capabilityID, capability.Definition.InterfaceVersion) > 1 {
			problems = append(problems, fmt.Sprintf("capability %s erlaubt nur einen Provider", capabilityID))
		}
	}
	for bundleID, requirements := range r.requirements {
		for _, requirement := range requirements {
			count := r.providerCount(requirement.ID, requirement.InterfaceVersion)
			if count == 0 && !requirement.Optional {
				problems = append(problems, fmt.Sprintf("bundle %s benötigt Capability %s@%s", bundleID, requirement.ID, requirement.InterfaceVersion))
			}
		}
	}
	for _, migration := range r.schemaMigrations {
		schema, ok := r.schemas[migration.Definition.Schema]
		if !ok {
			problems = append(problems, fmt.Sprintf("schema migration %s %s->%s referenziert unbekanntes Schema", migration.Definition.Schema, migration.Definition.From, migration.Definition.To))
			continue
		}
		if schema.Summary.Source.ID != migration.Source.ID {
			problems = append(problems, fmt.Sprintf("bundle %s darf Schema %s aus Bundle %s nicht migrieren", migration.Source.ID, migration.Definition.Schema, schema.Summary.Source.ID))
		}
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

func (r *Registry) Addon(id string) (RegisteredAddon, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.addons[id]
	return v, ok
}
func (r *Registry) Bundle(id string) (BundleInfo, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.bundles[id]
	return v, ok
}
func (r *Registry) Entity(id string) (RegisteredEntity, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.entities[id]
	return v, ok
}
func (r *Registry) Command(id string) (RegisteredCommand, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.commands[id]
	return v, ok
}
func (r *Registry) Event(id string) (RegisteredEvent, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.events[id]
	return v, ok
}
func (r *Registry) Permission(id string) (RegisteredPermission, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.permissions[id]
	return v, ok
}
func (r *Registry) Schema(id string) (RegisteredSchema, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.schemas[id]
	return v, ok
}
func (r *Registry) HasPermission(id string) bool { _, ok := r.Permission(id); return ok }
func (r *Registry) Generation() uint64           { r.mu.RLock(); defer r.mu.RUnlock(); return r.generation }

func (r *Registry) Snapshot() Snapshot {
	r.mu.RLock()
	defer r.mu.RUnlock()
	result := Snapshot{Generation: r.generation, LoadedAt: r.loadedAt, CoreModel: coremodel.ModelVersion, Protocol: "nelvi/1"}
	for _, v := range r.bundles {
		result.Bundles = append(result.Bundles, v)
	}
	for _, v := range r.addons {
		result.Addons = append(result.Addons, v)
	}
	for _, v := range r.entities {
		result.Entities = append(result.Entities, v)
	}
	for _, v := range r.commands {
		result.Commands = append(result.Commands, v)
	}
	for _, v := range r.events {
		result.Events = append(result.Events, v)
	}
	for _, v := range r.permissions {
		result.Permissions = append(result.Permissions, v)
	}
	for _, v := range r.capabilities {
		result.Capabilities = append(result.Capabilities, v)
	}
	for _, v := range r.schemas {
		result.Schemas = append(result.Schemas, v.Summary)
	}
	result.SchemaMigrations = append(result.SchemaMigrations, r.schemaMigrations...)
	for _, v := range r.networkPolicies {
		result.NetworkPolicies = append(result.NetworkPolicies, v)
	}
	result.Providers = append(result.Providers, r.providers...)
	for bundleID, requirements := range r.requirements {
		for _, req := range requirements {
			count := r.providerCount(req.ID, req.InterfaceVersion)
			result.Requirements = append(result.Requirements, CapabilityNeed{BundleID: bundleID, ID: req.ID, InterfaceVersion: req.InterfaceVersion, Optional: req.Optional, Satisfied: count > 0, Providers: count})
		}
	}
	sort.Slice(result.Bundles, func(i, j int) bool { return result.Bundles[i].ID < result.Bundles[j].ID })
	sort.Slice(result.Addons, func(i, j int) bool { return result.Addons[i].Definition.ID < result.Addons[j].Definition.ID })
	sort.Slice(result.Entities, func(i, j int) bool { return result.Entities[i].Definition.ID < result.Entities[j].Definition.ID })
	sort.Slice(result.Commands, func(i, j int) bool { return result.Commands[i].Definition.ID < result.Commands[j].Definition.ID })
	sort.Slice(result.Events, func(i, j int) bool { return result.Events[i].Definition.ID < result.Events[j].Definition.ID })
	sort.Slice(result.Permissions, func(i, j int) bool { return result.Permissions[i].Definition.ID < result.Permissions[j].Definition.ID })
	sort.Slice(result.Capabilities, func(i, j int) bool {
		return result.Capabilities[i].Definition.ID < result.Capabilities[j].Definition.ID
	})
	sort.Slice(result.Schemas, func(i, j int) bool { return result.Schemas[i].ID < result.Schemas[j].ID })
	sort.Slice(result.NetworkPolicies, func(i, j int) bool { return result.NetworkPolicies[i].Source.ID < result.NetworkPolicies[j].Source.ID })
	sort.Slice(result.SchemaMigrations, func(i, j int) bool {
		a, b := result.SchemaMigrations[i].Definition, result.SchemaMigrations[j].Definition
		if a.Schema == b.Schema {
			if a.From == b.From {
				return a.To < b.To
			}
			return a.From < b.From
		}
		return a.Schema < b.Schema
	})
	sort.Slice(result.Providers, func(i, j int) bool {
		if result.Providers[i].Capability == result.Providers[j].Capability {
			return result.Providers[i].Priority > result.Providers[j].Priority
		}
		return result.Providers[i].Capability < result.Providers[j].Capability
	})
	sort.Slice(result.Requirements, func(i, j int) bool {
		if result.Requirements[i].BundleID == result.Requirements[j].BundleID {
			return result.Requirements[i].ID < result.Requirements[j].ID
		}
		return result.Requirements[i].BundleID < result.Requirements[j].BundleID
	})
	return result
}

func (r *Registry) ownerOf(id string) string {
	if v, ok := r.addons[id]; ok {
		return "addon " + v.Source.ID
	}
	if v, ok := r.entities[id]; ok {
		return "entity " + v.Source.ID
	}
	if v, ok := r.commands[id]; ok {
		return "command " + v.Source.ID
	}
	if v, ok := r.events[id]; ok {
		return "event " + v.Source.ID
	}
	if v, ok := r.permissions[id]; ok {
		return "permission " + v.Source.ID
	}
	if v, ok := r.capabilities[id]; ok {
		return "capability " + v.Source.ID
	}
	if v, ok := r.schemas[id]; ok {
		return "schema " + v.Summary.Source.ID
	}
	return ""
}
func (r *Registry) providerCount(capability, version string) int {
	count := 0
	for _, provider := range r.providers {
		if provider.Capability == capability && provider.InterfaceVersion == version {
			count++
		}
	}
	return count
}
