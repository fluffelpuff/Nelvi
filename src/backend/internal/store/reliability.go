package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var ErrIdempotencyConflict = errors.New("idempotency key conflict")

type OutboxEvent struct {
	ID             string          `json:"id"`
	OrganizationID string          `json:"organizationId,omitempty"`
	Topic          string          `json:"topic"`
	Internal       bool            `json:"internal,omitempty"`
	Data           json.RawMessage `json:"data"`
	CreatedAt      time.Time       `json:"createdAt"`
}

type IdempotencyRecord struct {
	Scope       string          `json:"scope"`
	Key         string          `json:"key"`
	Operation   string          `json:"operation"`
	Fingerprint string          `json:"fingerprint"`
	Result      json.RawMessage `json:"result"`
	CreatedAt   time.Time       `json:"createdAt"`
	ExpiresAt   time.Time       `json:"expiresAt"`
}

type MutationMeta struct {
	Schedule       *ScheduleMarker
	OrganizationID string
	VisitorOwnerID string
	VisitorAppID   string
	Scope          string
	Key            string
	Operation      string
	Fingerprint    string
	IdempotencyTTL time.Duration
}

func (m MutationMeta) validVisitorOwner() bool {
	return (m.VisitorOwnerID == "") == (m.VisitorAppID == "")
}

func (m MutationMeta) enabled() bool {
	return strings.TrimSpace(m.Scope) != "" && strings.TrimSpace(m.Key) != ""
}

func (s *Store) CreateEntityTransactional(ctx context.Context, entityType string, data map[string]any, meta MutationMeta) (EntityRecord, bool, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return EntityRecord{}, false, lockErr
	}
	defer s.mu.Unlock()
	entityType = strings.TrimSpace(entityType)
	if !meta.validVisitorOwner() {
		return EntityRecord{}, false, errors.New("invalid visitor scope")
	}
	if entityType == "" {
		return EntityRecord{}, false, errors.New("entity type is required")
	}
	if raw, replay, err := s.idempotencyReplayLocked(meta); replay || err != nil {
		if err != nil {
			return EntityRecord{}, false, err
		}
		var record EntityRecord
		if err := json.Unmarshal(raw, &record); err != nil {
			return EntityRecord{}, false, fmt.Errorf("decode idempotent entity create result: %w", err)
		}
		return cloneRecord(record), true, nil
	}

	before := cloneState(s.data)
	if s.data.Entities == nil {
		s.data.Entities = map[string]map[string]EntityRecord{}
	}
	if s.data.Entities[entityType] == nil {
		s.data.Entities[entityType] = map[string]EntityRecord{}
	}
	timestamp := now()
	record := EntityRecord{ID: randomID(), Type: entityType, OrganizationID: strings.TrimSpace(meta.OrganizationID), VisitorOwnerID: meta.VisitorOwnerID, VisitorAppID: meta.VisitorAppID, Data: cloneMap(data), Revision: 1, CreatedAt: timestamp, UpdatedAt: timestamp}
	s.data.Entities[entityType][record.ID] = record
	if err := s.enqueueOutboxScopedLocked(meta.OrganizationID, "nelvi.entity.created", map[string]any{"entityType": entityType, "entity": record}); err != nil {
		s.data = before
		return EntityRecord{}, false, err
	}
	if err := s.rememberIdempotencyLocked(meta, record); err != nil {
		s.data = before
		return EntityRecord{}, false, err
	}
	if err := s.persistMutationLocked(before); err != nil {
		return EntityRecord{}, false, err
	}
	return cloneRecord(record), false, nil
}

func (s *Store) UpdateEntityTransactional(ctx context.Context, entityType, id string, data map[string]any, expectedRevision uint64, meta MutationMeta) (EntityRecord, bool, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return EntityRecord{}, false, lockErr
	}
	defer s.mu.Unlock()
	if raw, replay, err := s.idempotencyReplayLocked(meta); replay || err != nil {
		if err != nil {
			return EntityRecord{}, false, err
		}
		var record EntityRecord
		if err := json.Unmarshal(raw, &record); err != nil {
			return EntityRecord{}, false, fmt.Errorf("decode idempotent entity update result: %w", err)
		}
		return cloneRecord(record), true, nil
	}
	records := s.data.Entities[entityType]
	record, ok := records[id]
	if !ok {
		return EntityRecord{}, false, errors.New("entity not found")
	}
	if meta.OrganizationID != "" && record.OrganizationID != meta.OrganizationID {
		return EntityRecord{}, false, errors.New("entity not found")
	}
	if meta.VisitorOwnerID != "" && (record.VisitorOwnerID != meta.VisitorOwnerID || record.VisitorAppID != meta.VisitorAppID) {
		return EntityRecord{}, false, errors.New("entity not found")
	}
	if expectedRevision > 0 && record.Revision != expectedRevision {
		return EntityRecord{}, false, ErrRevisionConflict
	}
	before := cloneState(s.data)
	record.Data = cloneMap(data)
	record.Revision++
	record.UpdatedAt = now()
	records[id] = record
	if err := s.enqueueOutboxScopedLocked(meta.OrganizationID, "nelvi.entity.updated", map[string]any{"entityType": entityType, "entity": record}); err != nil {
		s.data = before
		return EntityRecord{}, false, err
	}
	if err := s.rememberIdempotencyLocked(meta, record); err != nil {
		s.data = before
		return EntityRecord{}, false, err
	}
	if err := s.persistMutationLocked(before); err != nil {
		return EntityRecord{}, false, err
	}
	return cloneRecord(record), false, nil
}

func (s *Store) DeleteEntityTransactional(ctx context.Context, entityType, id string, expectedRevision uint64, meta MutationMeta) (map[string]any, bool, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return nil, false, lockErr
	}
	defer s.mu.Unlock()
	if raw, replay, err := s.idempotencyReplayLocked(meta); replay || err != nil {
		if err != nil {
			return nil, false, err
		}
		var result map[string]any
		if err := json.Unmarshal(raw, &result); err != nil {
			return nil, false, fmt.Errorf("decode idempotent entity delete result: %w", err)
		}
		return cloneMap(result), true, nil
	}
	records := s.data.Entities[entityType]
	record, ok := records[id]
	if !ok {
		return nil, false, errors.New("entity not found")
	}
	if meta.OrganizationID != "" && record.OrganizationID != meta.OrganizationID {
		return nil, false, errors.New("entity not found")
	}
	if meta.VisitorOwnerID != "" && (record.VisitorOwnerID != meta.VisitorOwnerID || record.VisitorAppID != meta.VisitorAppID) {
		return nil, false, errors.New("entity not found")
	}
	if expectedRevision > 0 && record.Revision != expectedRevision {
		return nil, false, ErrRevisionConflict
	}
	before := cloneState(s.data)
	delete(records, id)
	result := map[string]any{"deleted": true, "type": entityType, "id": id}
	if err := s.enqueueOutboxScopedLocked(meta.OrganizationID, "nelvi.entity.deleted", map[string]any{"entityType": entityType, "id": id}); err != nil {
		s.data = before
		return nil, false, err
	}
	if err := s.rememberIdempotencyLocked(meta, result); err != nil {
		s.data = before
		return nil, false, err
	}
	if err := s.persistMutationLocked(before); err != nil {
		return nil, false, err
	}
	return result, false, nil
}

func (s *Store) idempotencyReplayLocked(meta MutationMeta) (json.RawMessage, bool, error) {
	if !meta.enabled() {
		return nil, false, nil
	}
	nowValue := time.Now().UTC()
	for _, item := range s.data.Idempotency {
		if item.Scope != meta.Scope || item.Key != meta.Key || !nowValue.Before(item.ExpiresAt) {
			continue
		}
		if item.Operation != meta.Operation || item.Fingerprint != meta.Fingerprint {
			return nil, false, ErrIdempotencyConflict
		}
		return append(json.RawMessage(nil), item.Result...), true, nil
	}
	return nil, false, nil
}

func (s *Store) rememberIdempotencyLocked(meta MutationMeta, result any) error {
	if !meta.enabled() {
		return nil
	}
	ttl := meta.IdempotencyTTL
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	nowValue := time.Now().UTC()
	s.data.Idempotency = append(s.data.Idempotency, IdempotencyRecord{
		Scope: strings.TrimSpace(meta.Scope), Key: strings.TrimSpace(meta.Key), Operation: strings.TrimSpace(meta.Operation),
		Fingerprint: strings.TrimSpace(meta.Fingerprint), Result: raw, CreatedAt: nowValue, ExpiresAt: nowValue.Add(ttl),
	})
	return nil
}

func (s *Store) enqueueOutboxLocked(topic string, data any) error {
	return s.enqueueOutboxScopedLocked("", topic, data)
}

func (s *Store) enqueueOutboxScopedLocked(organizationID, topic string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	s.data.Outbox = append(s.data.Outbox, OutboxEvent{ID: "out-" + randomID(), OrganizationID: strings.TrimSpace(organizationID), Topic: topic, Data: raw, CreatedAt: time.Now().UTC()})
	return nil
}

func (s *Store) PendingOutbox(ctx context.Context, limit int) ([]OutboxEvent, error) {
	return s.pendingOutbox(ctx, limit, nil)
}

// PendingOutboxForDispatch separates private work from public event delivery.
func (s *Store) PendingOutboxForDispatch(ctx context.Context, limit int, internal bool) ([]OutboxEvent, error) {
	return s.pendingOutbox(ctx, limit, &internal)
}

func (s *Store) pendingOutbox(ctx context.Context, limit int, internal *bool) ([]OutboxEvent, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	result := make([]OutboxEvent, 0)
	for _, item := range s.data.Outbox {
		if internal != nil && item.Internal != *internal {
			continue
		}
		item.Data = append(json.RawMessage(nil), item.Data...)
		result = append(result, item)
		if limit > 0 && len(result) >= limit {
			break
		}
	}
	return result, nil
}

func (s *Store) AcknowledgeOutbox(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	wanted := map[string]bool{}
	for _, id := range ids {
		wanted[id] = true
	}
	before := cloneState(s.data)
	filtered := s.data.Outbox[:0]
	for _, item := range s.data.Outbox {
		if !wanted[item.ID] {
			filtered = append(filtered, item)
		}
	}
	if len(filtered) == len(s.data.Outbox) {
		return nil
	}
	s.data.Outbox = filtered
	return s.persistMutationLocked(before)
}

func (s *Store) ReliabilityCounts(ctx context.Context) (int, int, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return 0, 0, err
	}
	defer s.mu.RUnlock()
	return len(s.data.Outbox), len(s.data.Idempotency), nil
}

func (s *Store) CleanupReliability(ctx context.Context, nowValue time.Time) (int, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return 0, lockErr
	}
	defer s.mu.Unlock()
	before := cloneState(s.data)
	filtered := s.data.Idempotency[:0]
	removed := 0
	for _, item := range s.data.Idempotency {
		if !nowValue.Before(item.ExpiresAt) {
			removed++
			continue
		}
		filtered = append(filtered, item)
	}
	if removed == 0 {
		return 0, nil
	}
	s.data.Idempotency = filtered
	if err := s.persistMutationLocked(before); err != nil {
		return 0, err
	}
	return removed, nil
}
