package store

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	SettingScopeSystem       = "system"
	SettingScopeUser         = "user"
	SettingScopeOrganization = "organization"
	SettingScopeApp          = "app"
)

var settingPartPattern = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[._-][a-z0-9]+)*$`)

// ServiceLifecycleSettingsNamespace holds the persisted NService stop intents.
const ServiceLifecycleSettingsNamespace = "nelvi.nservice.lifecycle"

type SettingRecord struct {
	Scope     string    `json:"scope"`
	OwnerID   string    `json:"ownerId,omitempty"`
	Namespace string    `json:"namespace"`
	Key       string    `json:"key"`
	Value     any       `json:"value"`
	Revision  uint64    `json:"revision"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Setting distinguishes absence from unavailable authority.
func (s *Store) Setting(ctx context.Context, scope, ownerID, namespace, key string) (SettingRecord, bool, error) {
	scope, ownerID, namespace, key, err := normalizeSettingIdentity(scope, ownerID, namespace, key)
	if err != nil {
		return SettingRecord{}, false, err
	}
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return SettingRecord{}, false, lockErr
	}
	defer s.mu.RUnlock()
	item, found := s.settingLocked(scope, ownerID, namespace, key)
	return item, found, nil
}

func (s *Store) settingLocked(scope, ownerID, namespace, key string) (SettingRecord, bool) {
	for _, item := range s.data.SettingValues {
		if item.Scope == scope && item.OwnerID == ownerID && item.Namespace == namespace && item.Key == key {
			return cloneSettingRecord(item), true
		}
	}
	return SettingRecord{}, false
}

func (s *Store) ListSettings(ctx context.Context, scope, ownerID, namespace string) ([]SettingRecord, error) {
	scope = strings.ToLower(strings.TrimSpace(scope))
	ownerID = strings.TrimSpace(ownerID)
	namespace = strings.ToLower(strings.TrimSpace(namespace))
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	out := make([]SettingRecord, 0)
	for _, item := range s.data.SettingValues {
		if scope != "" && item.Scope != scope {
			continue
		}
		if ownerID != "" && item.OwnerID != ownerID {
			continue
		}
		if namespace != "" && item.Namespace != namespace {
			continue
		}
		out = append(out, cloneSettingRecord(item))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Scope != out[j].Scope {
			return out[i].Scope < out[j].Scope
		}
		if out[i].OwnerID != out[j].OwnerID {
			return out[i].OwnerID < out[j].OwnerID
		}
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		return out[i].Key < out[j].Key
	})
	return out, nil
}

func (s *Store) SetSetting(ctx context.Context, scope, ownerID, namespace, key string, value any) (SettingRecord, error) {
	scope, ownerID, namespace, key, err := normalizeSettingIdentity(scope, ownerID, namespace, key)
	if err != nil {
		return SettingRecord{}, err
	}
	if err := s.mu.AcquireWrite(ctx); err != nil {
		return SettingRecord{}, err
	}
	defer s.mu.Unlock()
	before := cloneState(s.data)
	item := s.setSettingLocked(scope, ownerID, namespace, key, value)
	if err := s.persistMutationLocked(before); err != nil {
		return SettingRecord{}, err
	}
	return item, nil
}

// setSettingLocked is the canonical in-memory mutation used by the standalone
// setting transaction and compound transactions. Caller owns the write guard.
func (s *Store) setSettingLocked(scope, ownerID, namespace, key string, value any) SettingRecord {
	value = cloneValue(value)
	now := time.Now().UTC()
	for i := range s.data.SettingValues {
		item := &s.data.SettingValues[i]
		if item.Scope == scope && item.OwnerID == ownerID && item.Namespace == namespace && item.Key == key {
			item.Value = value
			item.Revision++
			item.UpdatedAt = now
			return cloneSettingRecord(*item)
		}
	}
	item := SettingRecord{Scope: scope, OwnerID: ownerID, Namespace: namespace, Key: key, Value: value, Revision: 1, UpdatedAt: now}
	s.data.SettingValues = append(s.data.SettingValues, item)
	return cloneSettingRecord(item)
}

func (s *Store) DeleteSetting(ctx context.Context, scope, ownerID, namespace, key string) error {
	scope, ownerID, namespace, key, err := normalizeSettingIdentity(scope, ownerID, namespace, key)
	if err != nil {
		return err
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	before := cloneState(s.data)
	for i, item := range s.data.SettingValues {
		if item.Scope == scope && item.OwnerID == ownerID && item.Namespace == namespace && item.Key == key {
			s.data.SettingValues = append(s.data.SettingValues[:i], s.data.SettingValues[i+1:]...)
			return s.persistMutationLocked(before)
		}
	}
	return nil
}

func (s *Store) deleteSettingsForOwnerLocked(scope, ownerID string) {
	next := s.data.SettingValues[:0]
	for _, item := range s.data.SettingValues {
		if item.Scope == scope && item.OwnerID == ownerID {
			continue
		}
		next = append(next, item)
	}
	s.data.SettingValues = next
}

func normalizeSettingIdentity(scope, ownerID, namespace, key string) (string, string, string, string, error) {
	scope = strings.ToLower(strings.TrimSpace(scope))
	ownerID = strings.TrimSpace(ownerID)
	namespace = strings.ToLower(strings.TrimSpace(namespace))
	key = strings.ToLower(strings.TrimSpace(key))
	if scope != SettingScopeSystem && scope != SettingScopeUser && scope != SettingScopeOrganization && scope != SettingScopeApp {
		return "", "", "", "", errors.New("ungültiger Settings-Scope")
	}
	if scope == SettingScopeSystem {
		ownerID = ""
	} else if ownerID == "" {
		return "", "", "", "", errors.New("ownerId ist für diesen Settings-Scope erforderlich")
	}
	if !settingPartPattern.MatchString(namespace) || !settingPartPattern.MatchString(key) {
		return "", "", "", "", errors.New("namespace oder key ist ungültig")
	}
	return scope, ownerID, namespace, key, nil
}

func cloneSettingRecord(item SettingRecord) SettingRecord {
	item.Value = cloneValue(item.Value)
	return item
}
