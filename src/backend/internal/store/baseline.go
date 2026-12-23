package store

import "strings"

// Nelvi 1.0 RC1 is the first supported persistence baseline. There is no
// pre-1.0 core-state migration chain. New installs are created directly in the
// current shape; future 1.0+ releases may add migrations from this baseline.
func (s *Store) ensureStateContainersLocked() bool {
	changed := false
	if s.data.Settings == nil {
		s.data.Settings = map[string]UserSettings{}
		changed = true
	}
	if s.data.SettingValues == nil {
		s.data.SettingValues = []SettingRecord{}
		changed = true
	}
	if s.data.Entities == nil {
		s.data.Entities = map[string]map[string]EntityRecord{}
		changed = true
	}
	return changed
}

func (s *Store) normalizeSessionClientsLocked() bool {
	changed := false
	for i := range s.data.Sessions {
		item := &s.data.Sessions[i]
		kind := strings.ToLower(strings.TrimSpace(item.ClientKind))
		if kind != "web" && kind != "desktop" && kind != "service" {
			kind = "web"
		}
		if item.ClientKind != kind {
			item.ClientKind = kind
			changed = true
		}
	}
	return changed
}
