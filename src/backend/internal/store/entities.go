package store

import (
	"context"
	"errors"
	"sort"
	"strings"
)

var ErrRevisionConflict = errors.New("entity revision conflict")

func (s *Store) CreateEntity(ctx context.Context, entityType string, data map[string]any) (EntityRecord, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return EntityRecord{}, lockErr
	}
	defer s.mu.Unlock()
	entityType = strings.TrimSpace(entityType)
	if entityType == "" {
		return EntityRecord{}, errors.New("entity type is required")
	}
	before := cloneState(s.data)
	if s.data.Entities == nil {
		s.data.Entities = map[string]map[string]EntityRecord{}
	}
	if s.data.Entities[entityType] == nil {
		s.data.Entities[entityType] = map[string]EntityRecord{}
	}
	timestamp := now()
	record := EntityRecord{ID: randomID(), Type: entityType, Data: cloneMap(data), Revision: 1, CreatedAt: timestamp, UpdatedAt: timestamp}
	s.data.Entities[entityType][record.ID] = record
	if err := s.persistMutationLocked(before); err != nil {
		return EntityRecord{}, err
	}
	return cloneRecord(record), nil
}

func (s *Store) Entity(ctx context.Context, entityType, id string) (EntityRecord, bool, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return EntityRecord{}, false, err
	}
	defer s.mu.RUnlock()
	record, ok := s.data.Entities[entityType][id]
	if !ok {
		return EntityRecord{}, false, nil
	}
	return cloneRecord(record), true, nil
}

func (s *Store) EntityForOrganization(ctx context.Context, organizationID, entityType, id string) (EntityRecord, bool, error) {
	record, ok, err := s.Entity(ctx, entityType, id)
	if err != nil {
		return EntityRecord{}, false, err
	}
	if !ok || (strings.TrimSpace(organizationID) != "" && record.OrganizationID != strings.TrimSpace(organizationID)) {
		return EntityRecord{}, false, nil
	}
	return record, true, nil
}

func (s *Store) ListEntitiesForOrganization(ctx context.Context, organizationID, entityType string) ([]EntityRecord, error) {
	organizationID = strings.TrimSpace(organizationID)
	items, err := s.ListEntities(ctx, entityType)
	if err != nil {
		return nil, err
	}
	if organizationID == "" {
		return items, nil
	}
	filtered := make([]EntityRecord, 0, len(items))
	for _, item := range items {
		if item.OrganizationID == organizationID {
			filtered = append(filtered, item)
		}
	}
	return filtered, nil
}

func (s *Store) ListEntities(ctx context.Context, entityType string) ([]EntityRecord, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	records := s.data.Entities[entityType]
	result := make([]EntityRecord, 0, len(records))
	for _, record := range records {
		result = append(result, cloneRecord(record))
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].UpdatedAt == result[j].UpdatedAt {
			return result[i].ID < result[j].ID
		}
		return result[i].UpdatedAt > result[j].UpdatedAt
	})
	return result, nil
}

func (s *Store) UpdateEntity(ctx context.Context, entityType, id string, data map[string]any, expectedRevision uint64) (EntityRecord, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return EntityRecord{}, lockErr
	}
	defer s.mu.Unlock()
	records := s.data.Entities[entityType]
	record, ok := records[id]
	if !ok {
		return EntityRecord{}, errors.New("entity not found")
	}
	if expectedRevision > 0 && record.Revision != expectedRevision {
		return EntityRecord{}, ErrRevisionConflict
	}
	before := cloneState(s.data)
	record.Data = cloneMap(data)
	record.Revision++
	record.UpdatedAt = now()
	records[id] = record
	if err := s.persistMutationLocked(before); err != nil {
		return EntityRecord{}, err
	}
	return cloneRecord(record), nil
}

func (s *Store) DeleteEntity(ctx context.Context, entityType, id string, expectedRevision uint64) error {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	records := s.data.Entities[entityType]
	record, ok := records[id]
	if !ok {
		return errors.New("entity not found")
	}
	if expectedRevision > 0 && record.Revision != expectedRevision {
		return ErrRevisionConflict
	}
	before := cloneState(s.data)
	delete(records, id)
	return s.persistMutationLocked(before)
}

func (s *Store) EntityCounts(ctx context.Context) (map[string]int, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	result := map[string]int{}
	for typ, records := range s.data.Entities {
		if len(records) > 0 {
			result[typ] = len(records)
		}
	}
	return result, nil
}

func cloneRecord(record EntityRecord) EntityRecord {
	record.Data = cloneMap(record.Data)
	return record
}
func cloneMap(source map[string]any) map[string]any {
	if source == nil {
		return map[string]any{}
	}
	result := make(map[string]any, len(source))
	for key, value := range source {
		result[key] = cloneValue(value)
	}
	return result
}
func cloneValue(value any) any {
	switch current := value.(type) {
	case map[string]any:
		return cloneMap(current)
	case []any:
		result := make([]any, len(current))
		for i, item := range current {
			result[i] = cloneValue(item)
		}
		return result
	default:
		return current
	}
}
