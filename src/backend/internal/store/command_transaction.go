package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// CommandAuditContext identifies the authenticated request that owns a command
// transaction. Successful audit records are persisted in the same state commit
// as entity changes, outbox events and the optional idempotency result.
type CommandAuditContext struct {
	OrganizationID  string
	UserID          string
	Username        string
	CommandID       string
	RequestID       string
	TraceID         string
	ClientKind      string
	ClientName      string
	Retention       int
	SensitiveFields map[string][]string
}

type EntityMutationAudit struct {
	Operation string        `json:"operation"`
	Type      string        `json:"type"`
	ID        string        `json:"id"`
	Before    *EntityRecord `json:"before,omitempty"`
	After     *EntityRecord `json:"after,omitempty"`
}

type CommandAuditEntry struct {
	ID             string                `json:"id"`
	OrganizationID string                `json:"organizationId,omitempty"`
	Time           time.Time             `json:"time"`
	UserID         string                `json:"userId"`
	Username       string                `json:"username"`
	CommandID      string                `json:"commandId"`
	RequestID      string                `json:"requestId"`
	TraceID        string                `json:"traceId,omitempty"`
	ClientKind     string                `json:"clientKind,omitempty"`
	ClientName     string                `json:"clientName,omitempty"`
	ResultSHA256   string                `json:"resultSha256"`
	Mutations      []EntityMutationAudit `json:"mutations,omitempty"`
	Events         []string              `json:"events,omitempty"`
}

// CommandTransaction is an in-memory transaction facade for the current JSON
// store. Its API intentionally mirrors a future SQL transaction boundary: all
// mutations stay private until RunCommandTransaction persists one atomic state.
// CommandTx is the backend-neutral transaction facade consumed by command
// handlers. Local Store implements it with CommandTransaction; SQL backends
// can provide their own implementation while preserving the same atomic
// command boundary.
type CommandTx interface {
	CreateEntity(entityType string, data map[string]any) (EntityRecord, error)
	UpdateEntity(entityType, id string, data map[string]any, expectedRevision uint64) (EntityRecord, error)
	DeleteEntity(entityType, id string, expectedRevision uint64) (map[string]any, error)
	Emit(topic string, data any) error
}

type CommandTransaction struct {
	store          *Store
	organizationID string
	mutations      []EntityMutationAudit
	events         []string
}

func (tx *CommandTransaction) CreateEntity(entityType string, data map[string]any) (EntityRecord, error) {
	entityType = strings.TrimSpace(entityType)
	if entityType == "" {
		return EntityRecord{}, errors.New("entity type is required")
	}
	if tx.store.data.Entities == nil {
		tx.store.data.Entities = map[string]map[string]EntityRecord{}
	}
	if tx.store.data.Entities[entityType] == nil {
		tx.store.data.Entities[entityType] = map[string]EntityRecord{}
	}
	timestamp := now()
	record := EntityRecord{ID: randomID(), Type: entityType, OrganizationID: tx.organizationID, Data: cloneMap(data), Revision: 1, CreatedAt: timestamp, UpdatedAt: timestamp}
	tx.store.data.Entities[entityType][record.ID] = record
	if err := tx.store.enqueueOutboxScopedLocked(tx.organizationID, "nelvi.entity.created", map[string]any{"entityType": entityType, "entity": record}); err != nil {
		return EntityRecord{}, err
	}
	after := cloneRecord(record)
	tx.mutations = append(tx.mutations, EntityMutationAudit{Operation: "create", Type: entityType, ID: record.ID, After: &after})
	tx.events = append(tx.events, "nelvi.entity.created")
	return cloneRecord(record), nil
}

func (tx *CommandTransaction) UpdateEntity(entityType, id string, data map[string]any, expectedRevision uint64) (EntityRecord, error) {
	records := tx.store.data.Entities[entityType]
	record, ok := records[id]
	if !ok {
		return EntityRecord{}, errors.New("entity not found")
	}
	if tx.organizationID != "" && record.OrganizationID != tx.organizationID {
		return EntityRecord{}, errors.New("entity not found")
	}
	if expectedRevision > 0 && record.Revision != expectedRevision {
		return EntityRecord{}, ErrRevisionConflict
	}
	before := cloneRecord(record)
	record.Data = cloneMap(data)
	record.Revision++
	record.UpdatedAt = now()
	records[id] = record
	if err := tx.store.enqueueOutboxScopedLocked(tx.organizationID, "nelvi.entity.updated", map[string]any{"entityType": entityType, "entity": record}); err != nil {
		return EntityRecord{}, err
	}
	after := cloneRecord(record)
	tx.mutations = append(tx.mutations, EntityMutationAudit{Operation: "update", Type: entityType, ID: id, Before: &before, After: &after})
	tx.events = append(tx.events, "nelvi.entity.updated")
	return cloneRecord(record), nil
}

func (tx *CommandTransaction) DeleteEntity(entityType, id string, expectedRevision uint64) (map[string]any, error) {
	records := tx.store.data.Entities[entityType]
	record, ok := records[id]
	if !ok {
		return nil, errors.New("entity not found")
	}
	if tx.organizationID != "" && record.OrganizationID != tx.organizationID {
		return nil, errors.New("entity not found")
	}
	if expectedRevision > 0 && record.Revision != expectedRevision {
		return nil, ErrRevisionConflict
	}
	before := cloneRecord(record)
	delete(records, id)
	if err := tx.store.enqueueOutboxScopedLocked(tx.organizationID, "nelvi.entity.deleted", map[string]any{"entityType": entityType, "id": id}); err != nil {
		return nil, err
	}
	tx.mutations = append(tx.mutations, EntityMutationAudit{Operation: "delete", Type: entityType, ID: id, Before: &before})
	tx.events = append(tx.events, "nelvi.entity.deleted")
	return map[string]any{"deleted": true, "type": entityType, "id": id}, nil
}

// Emit persists a custom event in the same outbox as canonical entity events.
// Event schema validation stays in the server/registry layer before Emit is
// called, so Store does not duplicate the Core Model.
func (tx *CommandTransaction) Emit(topic string, data any) error {
	topic = strings.TrimSpace(topic)
	if topic == "" {
		return errors.New("event topic is required")
	}
	if err := tx.store.enqueueOutboxScopedLocked(tx.organizationID, topic, data); err != nil {
		return err
	}
	tx.events = append(tx.events, topic)
	return nil
}

// RunCommandTransaction is the defined atomic boundary for synchronous command
// handlers. Entity changes, canonical/custom outbox events, the success audit
// entry and idempotency result are persisted by one atomic state-file replace.
func (s *Store) RunCommandTransaction(ctx context.Context, meta MutationMeta, audit CommandAuditContext, fn func(CommandTx) (any, error)) (json.RawMessage, bool, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return json.RawMessage{}, false, lockErr
	}
	defer s.mu.Unlock()

	if raw, replay, err := s.idempotencyReplayLocked(meta); replay || err != nil {
		return raw, replay, err
	}

	before := cloneState(s.data)
	tx := &CommandTransaction{store: s, organizationID: strings.TrimSpace(audit.OrganizationID)}
	result, err := fn(tx)
	if err != nil {
		s.data = before
		return nil, false, err
	}
	raw, err := json.Marshal(result)
	if err != nil {
		s.data = before
		return nil, false, fmt.Errorf("encode command result: %w", err)
	}
	if err := s.rememberIdempotencyLocked(meta, result); err != nil {
		s.data = before
		return nil, false, err
	}

	digest := sha256.Sum256(raw)
	entry := CommandAuditEntry{
		ID:             "cmd-audit-" + randomID(),
		OrganizationID: strings.TrimSpace(audit.OrganizationID),
		Time:           time.Now().UTC(),
		UserID:         strings.TrimSpace(audit.UserID),
		Username:       strings.TrimSpace(audit.Username),
		CommandID:      strings.TrimSpace(audit.CommandID),
		RequestID:      strings.TrimSpace(audit.RequestID),
		TraceID:        strings.TrimSpace(audit.TraceID),
		ClientKind:     strings.TrimSpace(audit.ClientKind),
		ClientName:     strings.TrimSpace(audit.ClientName),
		ResultSHA256:   hex.EncodeToString(digest[:]),
		Mutations:      redactMutationAudits(cloneMutationAudits(tx.mutations), audit.SensitiveFields),
		Events:         append([]string(nil), tx.events...),
	}
	s.data.CommandAudit = append(s.data.CommandAudit, entry)
	if err := s.enqueueOutboxScopedLocked(entry.OrganizationID, "nelvi.audit.command.created", entry); err != nil {
		s.data = before
		return nil, false, err
	}
	retention := audit.Retention
	if retention <= 0 {
		retention = 10000
	}
	if len(s.data.CommandAudit) > retention {
		trim := len(s.data.CommandAudit) - retention
		s.data.CommandAudit = append([]CommandAuditEntry(nil), s.data.CommandAudit[trim:]...)
	}

	if err := s.persistMutationLocked(before); err != nil {
		return nil, false, err
	}
	return append(json.RawMessage(nil), raw...), false, nil
}

func (s *Store) ListCommandAudit(ctx context.Context, limit int) ([]CommandAuditEntry, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	start := len(s.data.CommandAudit) - limit
	if start < 0 {
		start = 0
	}
	result := make([]CommandAuditEntry, 0, len(s.data.CommandAudit)-start)
	for i := len(s.data.CommandAudit) - 1; i >= start; i-- {
		result = append(result, cloneCommandAudit(s.data.CommandAudit[i]))
	}
	return result, nil
}

func (s *Store) ListCommandAuditForOrganization(ctx context.Context, organizationID string, limit int) ([]CommandAuditEntry, error) {
	organizationID = strings.TrimSpace(organizationID)
	items, err := s.ListCommandAudit(ctx, 1000)
	if err != nil {
		return nil, err
	}
	result := make([]CommandAuditEntry, 0, len(items))
	for _, item := range items {
		if organizationID == "" || item.OrganizationID == organizationID {
			result = append(result, item)
			if limit > 0 && len(result) >= limit {
				break
			}
		}
	}
	return result, nil
}

func (s *Store) CommandAuditCountForOrganization(ctx context.Context, organizationID string) (int, error) {
	organizationID = strings.TrimSpace(organizationID)
	if err := s.mu.AcquireRead(ctx); err != nil {
		return 0, err
	}
	defer s.mu.RUnlock()
	count := 0
	for _, item := range s.data.CommandAudit {
		if organizationID == "" || item.OrganizationID == organizationID {
			count++
		}
	}
	return count, nil
}

func (s *Store) CommandAuditCount(ctx context.Context) (int, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return 0, err
	}
	defer s.mu.RUnlock()
	return len(s.data.CommandAudit), nil
}

func redactMutationAudits(mutations []EntityMutationAudit, sensitive map[string][]string) []EntityMutationAudit {
	if len(sensitive) == 0 {
		return mutations
	}
	for i := range mutations {
		fields := sensitive[mutations[i].Type]
		if len(fields) == 0 {
			continue
		}
		redact := func(record *EntityRecord) {
			if record == nil || record.Data == nil {
				return
			}
			for _, field := range fields {
				if _, exists := record.Data[field]; exists {
					record.Data[field] = "[REDACTED]"
				}
			}
		}
		redact(mutations[i].Before)
		redact(mutations[i].After)
	}
	return mutations
}

func cloneMutationAudits(source []EntityMutationAudit) []EntityMutationAudit {
	result := make([]EntityMutationAudit, len(source))
	for i, mutation := range source {
		result[i] = mutation
		if mutation.Before != nil {
			before := cloneRecord(*mutation.Before)
			result[i].Before = &before
		}
		if mutation.After != nil {
			after := cloneRecord(*mutation.After)
			result[i].After = &after
		}
	}
	return result
}

func cloneCommandAudit(entry CommandAuditEntry) CommandAuditEntry {
	entry.Mutations = cloneMutationAudits(entry.Mutations)
	entry.Events = append([]string(nil), entry.Events...)
	return entry
}
