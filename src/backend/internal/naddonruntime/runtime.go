package naddonruntime

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/protocol"
)

const Protocol = "nelvi.naddon/1"

type Invocation struct {
	Addon          narstore.ResolvedComponent
	Kind           string
	OperationID    string
	Handler        string
	RequestID      string
	OrganizationID string
	UserID         string
	AccessScope    string
	AppID          string
	Input          any
	Event          *protocol.Event
}

type HostCall func(context.Context, Invocation, string, map[string]any) (any, error)
type EventFilter func(narstore.ResolvedComponent, protocol.Event) (bool, error)

type Executor interface {
	Supports(runtime, protocol string) bool
	Invoke(context.Context, Invocation, HostCall) (any, error)
}

type OperationDefinition struct {
	ID         string `json:"id"`
	Handler    string `json:"handler"`
	Permission string `json:"permission,omitempty"`
}

type Definition struct {
	BundleID      string                `json:"bundleId"`
	BundleVersion string                `json:"bundleVersion"`
	AddonID       string                `json:"addonId"`
	AddonVersion  string                `json:"addonVersion"`
	Name          string                `json:"name"`
	Runtime       string                `json:"runtime"`
	Protocol      string                `json:"protocol"`
	Commands      []OperationDefinition `json:"commands,omitempty"`
	APIs          []OperationDefinition `json:"apis,omitempty"`
	Subscriptions int                   `json:"subscriptions"`
	Workers       int                   `json:"workers"`
	Supported     bool                  `json:"supported"`
}

type Status struct {
	Protocol    string       `json:"protocol"`
	Definitions []Definition `json:"definitions"`
	Invocations uint64       `json:"invocations"`
	Failures    uint64       `json:"failures"`
}

type Manager struct {
	store    *narstore.Store
	executor Executor
	host     HostCall
	filter   EventFilter
	invoked  atomic.Uint64
	failed   atomic.Uint64
}

func New(store *narstore.Store, executor Executor, host HostCall, filter EventFilter) *Manager {
	return &Manager{store: store, executor: executor, host: host, filter: filter}
}

func (m *Manager) Status() Status {
	definitions, _ := m.Definitions()
	return Status{Protocol: Protocol, Definitions: definitions, Invocations: m.invoked.Load(), Failures: m.failed.Load()}
}

func (m *Manager) Definitions() ([]Definition, error) {
	if m.store == nil {
		return nil, errors.New("NAR addon component store is unavailable")
	}
	components, err := m.store.AddonComponents(true)
	if err != nil {
		return nil, err
	}
	out := make([]Definition, 0, len(components))
	for _, resolved := range components {
		doc := resolved.Document
		if doc == nil || doc.Addon == nil {
			continue
		}
		spec := doc.Addon
		def := Definition{
			BundleID: resolved.BundleID, BundleVersion: resolved.BundleVersion,
			AddonID: doc.ID, AddonVersion: doc.Version, Name: doc.Metadata.Name,
			Runtime: spec.Runtime, Protocol: spec.Protocol,
			Subscriptions: len(spec.Subscriptions), Workers: len(spec.Workers),
			Supported: m.executor != nil && m.executor.Supports(spec.Runtime, spec.Protocol),
		}
		for _, command := range spec.Commands {
			def.Commands = append(def.Commands, OperationDefinition{ID: command.ID, Handler: command.Handler, Permission: command.Permission})
		}
		for _, api := range spec.APIs {
			def.APIs = append(def.APIs, OperationDefinition{ID: api.ID, Handler: api.Handler, Permission: api.Permission})
		}
		sort.Slice(def.Commands, func(i, j int) bool { return def.Commands[i].ID < def.Commands[j].ID })
		sort.Slice(def.APIs, func(i, j int) bool { return def.APIs[i].ID < def.APIs[j].ID })
		out = append(out, def)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AddonID < out[j].AddonID })
	return out, nil
}

func (m *Manager) ResolveOperation(addonID, kind, operationID string) (narstore.ResolvedComponent, string, string, error) {
	if m.store == nil {
		return narstore.ResolvedComponent{}, "", "", errors.New("NAR addon component store is unavailable")
	}
	resolved, err := m.store.AddonComponent(strings.TrimSpace(addonID), true)
	if err != nil {
		return narstore.ResolvedComponent{}, "", "", err
	}
	if resolved.Document == nil || resolved.Document.Addon == nil {
		return narstore.ResolvedComponent{}, "", "", errors.New("NAR addon definition is missing")
	}
	operationID = strings.TrimSpace(operationID)
	switch kind {
	case "command":
		for _, value := range resolved.Document.Addon.Commands {
			if value.ID == operationID {
				return resolved, value.Handler, value.Permission, nil
			}
		}
	case "api":
		for _, value := range resolved.Document.Addon.APIs {
			if value.ID == operationID {
				return resolved, value.Handler, value.Permission, nil
			}
		}
	default:
		return narstore.ResolvedComponent{}, "", "", fmt.Errorf("unsupported addon operation kind %q", kind)
	}
	return narstore.ResolvedComponent{}, "", "", fmt.Errorf("NAR addon %s %s %q not found", addonID, kind, operationID)
}

func (m *Manager) Invoke(ctx context.Context, inv Invocation) (result any, err error) {
	if m.executor == nil {
		return nil, errors.New("NAR addon executor is unavailable")
	}
	if inv.Addon.Document == nil || inv.Addon.Document.Addon == nil {
		return nil, errors.New("NAR addon definition is missing")
	}
	spec := inv.Addon.Document.Addon
	if !m.executor.Supports(spec.Runtime, spec.Protocol) {
		return nil, fmt.Errorf("NAR addon runtime %s/%s is unsupported", spec.Runtime, spec.Protocol)
	}
	m.invoked.Add(1)
	result, err = m.executor.Invoke(ctx, inv, m.host)
	if err != nil {
		m.failed.Add(1)
	}
	return result, err
}

func (m *Manager) HandleEvent(event protocol.Event) error {
	if m.store == nil || m.executor == nil {
		return nil
	}
	addons, err := m.store.AddonComponents(true)
	if err != nil {
		return err
	}
	var pending []Invocation
	for _, resolved := range addons {
		if resolved.Document == nil || resolved.Document.Addon == nil {
			continue
		}
		spec := resolved.Document.Addon
		if !m.executor.Supports(spec.Runtime, spec.Protocol) {
			continue
		}
		subscribed := false
		for _, sub := range spec.Subscriptions {
			if sub.Event == event.Topic {
				subscribed = true
				break
			}
		}
		if !subscribed {
			continue
		}
		if m.filter != nil {
			allowed, err := m.filter(resolved, event)
			if err != nil {
				return err
			}
			if !allowed {
				continue
			}
		}
		for _, sub := range spec.Subscriptions {
			if sub.Event != event.Topic {
				continue
			}
			current := event
			pending = append(pending, Invocation{Addon: resolved, Kind: "event", OperationID: current.Topic, Handler: sub.Handler, RequestID: current.ID, OrganizationID: current.OrganizationID, Event: &current})
		}
	}
	for _, invocation := range pending {
		go func(inv Invocation) { _, _ = m.Invoke(context.Background(), inv) }(invocation)
	}
	return nil
}

func FindWorker(document *nar.Document, workerID string) (nar.WorkerDefinition, bool) {
	if document == nil || document.Addon == nil {
		return nar.WorkerDefinition{}, false
	}
	for _, worker := range document.Addon.Workers {
		if worker.ID == strings.TrimSpace(workerID) {
			return worker, true
		}
	}
	return nar.WorkerDefinition{}, false
}
