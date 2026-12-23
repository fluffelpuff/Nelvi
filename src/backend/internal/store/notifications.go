package store

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"
)

const maxStoredNotifications = 5000

var ErrNotificationDisabled = errors.New("notification source disabled by user")

type NotificationRecord struct {
	ID             string    `json:"id"`
	OrganizationID string    `json:"organizationId,omitempty"`
	UserID         string    `json:"userId"`
	BundleID       string    `json:"bundleId,omitempty"`
	ComponentID    string    `json:"componentId,omitempty"`
	Title          string    `json:"title"`
	Body           string    `json:"body,omitempty"`
	Tone           string    `json:"tone"`
	CreatedAt      time.Time `json:"createdAt"`
	ReadAt         time.Time `json:"readAt,omitempty"`
}

type CreateNotificationInput struct {
	OrganizationID string
	UserID         string
	BundleID       string
	ComponentID    string
	Title          string
	Body           string
	Tone           string
}

func (s *Store) CreateNotification(ctx context.Context, input CreateNotificationInput) (NotificationRecord, error) {
	input.UserID = strings.TrimSpace(input.UserID)
	input.OrganizationID = strings.TrimSpace(input.OrganizationID)
	input.Title = strings.TrimSpace(input.Title)
	input.Body = strings.TrimSpace(input.Body)
	input.Tone = strings.ToLower(strings.TrimSpace(input.Tone))
	if input.UserID == "" {
		return NotificationRecord{}, errors.New("notification user is required")
	}
	if input.Title == "" {
		return NotificationRecord{}, errors.New("notification title is required")
	}
	if len(input.Title) > 160 || len(input.Body) > 2000 {
		return NotificationRecord{}, errors.New("notification content is too long")
	}
	if input.Tone == "" {
		input.Tone = "info"
	}
	switch input.Tone {
	case "info", "success", "warning", "error":
	default:
		return NotificationRecord{}, errors.New("invalid notification tone")
	}
	now := time.Now().UTC()
	item := NotificationRecord{ID: "notification-" + randomID(), OrganizationID: input.OrganizationID, UserID: input.UserID, BundleID: strings.TrimSpace(input.BundleID), ComponentID: strings.TrimSpace(input.ComponentID), Title: input.Title, Body: input.Body, Tone: input.Tone, CreatedAt: now}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return NotificationRecord{}, lockErr
	}
	defer s.mu.Unlock()
	key := notificationSourceKey(input.BundleID)
	for _, pref := range s.data.NotificationPreferences {
		if pref.UserID == input.UserID && pref.BundleID == key && !pref.Enabled {
			return NotificationRecord{}, ErrNotificationDisabled
		}
	}
	before := cloneState(s.data)
	s.data.Notifications = append(s.data.Notifications, item)
	if len(s.data.Notifications) > maxStoredNotifications {
		sort.Slice(s.data.Notifications, func(i, j int) bool {
			return s.data.Notifications[i].CreatedAt.Before(s.data.Notifications[j].CreatedAt)
		})
		s.data.Notifications = append([]NotificationRecord(nil), s.data.Notifications[len(s.data.Notifications)-maxStoredNotifications:]...)
	}
	if err := s.persistMutationLocked(before); err != nil {
		return NotificationRecord{}, err
	}
	return item, nil
}

func (s *Store) ListNotifications(ctx context.Context, userID, organizationID string, limit int, unreadOnly bool) ([]NotificationRecord, error) {
	userID, organizationID = strings.TrimSpace(userID), strings.TrimSpace(organizationID)
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	out := make([]NotificationRecord, 0)
	for _, item := range s.data.Notifications {
		if item.UserID != userID {
			continue
		}
		if item.OrganizationID != "" && organizationID != "" && item.OrganizationID != organizationID {
			continue
		}
		if unreadOnly && !item.ReadAt.IsZero() {
			continue
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return append([]NotificationRecord(nil), out...), nil
}

func (s *Store) MarkNotificationRead(ctx context.Context, id, userID string, at time.Time) (NotificationRecord, error) {
	id, userID = strings.TrimSpace(id), strings.TrimSpace(userID)
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return NotificationRecord{}, lockErr
	}
	defer s.mu.Unlock()
	for i := range s.data.Notifications {
		item := &s.data.Notifications[i]
		if item.ID != id || item.UserID != userID {
			continue
		}
		if !item.ReadAt.IsZero() {
			return *item, nil
		}
		before := cloneState(s.data)
		if at.IsZero() {
			at = time.Now().UTC()
		}
		item.ReadAt = at.UTC()
		if err := s.persistMutationLocked(before); err != nil {
			return NotificationRecord{}, err
		}
		return *item, nil
	}
	return NotificationRecord{}, errors.New("notification not found")
}

func (s *Store) MarkAllNotificationsRead(ctx context.Context, userID, organizationID string, at time.Time) (int, error) {
	userID, organizationID = strings.TrimSpace(userID), strings.TrimSpace(organizationID)
	if at.IsZero() {
		at = time.Now().UTC()
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return 0, lockErr
	}
	defer s.mu.Unlock()
	before := cloneState(s.data)
	changed := 0
	for i := range s.data.Notifications {
		item := &s.data.Notifications[i]
		if item.UserID != userID || !item.ReadAt.IsZero() {
			continue
		}
		if item.OrganizationID != "" && organizationID != "" && item.OrganizationID != organizationID {
			continue
		}
		item.ReadAt = at.UTC()
		changed++
	}
	if changed == 0 {
		return 0, nil
	}
	if err := s.persistMutationLocked(before); err != nil {
		return 0, err
	}
	return changed, nil
}

func (s *Store) DismissNotification(ctx context.Context, id, userID string) error {
	id, userID = strings.TrimSpace(id), strings.TrimSpace(userID)
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	before := cloneState(s.data)
	for i, item := range s.data.Notifications {
		if item.ID == id && item.UserID == userID {
			s.data.Notifications = append(s.data.Notifications[:i], s.data.Notifications[i+1:]...)
			return s.persistMutationLocked(before)
		}
	}
	return errors.New("notification not found")
}

func (s *Store) CleanupNotifications(ctx context.Context, before time.Time) (int, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return 0, lockErr
	}
	defer s.mu.Unlock()
	original := len(s.data.Notifications)
	if original == 0 {
		return 0, nil
	}
	prior := cloneState(s.data)
	next := s.data.Notifications[:0]
	for _, item := range s.data.Notifications {
		if !before.IsZero() && item.CreatedAt.Before(before) {
			continue
		}
		next = append(next, item)
	}
	s.data.Notifications = next
	removed := original - len(next)
	if removed == 0 {
		return 0, nil
	}
	if err := s.persistMutationLocked(prior); err != nil {
		return 0, err
	}
	return removed, nil
}

// NotificationPreference is a user-owned opt-out. Missing entries mean enabled.
// The reserved @system key represents Core messages without an app bundle.
type NotificationPreference struct {
	UserID   string `json:"userId"`
	BundleID string `json:"bundleId"`
	Enabled  bool   `json:"enabled"`
}

func notificationSourceKey(bundleID string) string {
	if strings.TrimSpace(bundleID) == "" {
		return "@system"
	}
	return strings.TrimSpace(bundleID)
}

func (s *Store) NotificationsEnabled(ctx context.Context, userID, bundleID string) (bool, error) {
	key := notificationSourceKey(bundleID)
	if err := s.mu.AcquireRead(ctx); err != nil {
		return false, err
	}
	defer s.mu.RUnlock()
	for _, item := range s.data.NotificationPreferences {
		if item.UserID == userID && item.BundleID == key {
			return item.Enabled, nil
		}
	}
	return true, nil
}

func (s *Store) ListNotificationPreferences(ctx context.Context, userID string) ([]NotificationPreference, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	out := []NotificationPreference{}
	for _, item := range s.data.NotificationPreferences {
		if item.UserID == userID {
			out = append(out, item)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].BundleID < out[j].BundleID })
	return out, nil
}

func (s *Store) SetNotificationPreference(ctx context.Context, userID, bundleID string, enabled bool) error {
	userID, bundleID = strings.TrimSpace(userID), strings.TrimSpace(bundleID)
	if userID == "" || bundleID == "" || len(bundleID) > 160 || strings.ContainsAny(bundleID, "\x00\n\r") {
		return errors.New("invalid notification preference")
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	before := cloneState(s.data)
	for i, item := range s.data.NotificationPreferences {
		if item.UserID == userID && item.BundleID == bundleID {
			if item.Enabled == enabled {
				return nil
			}
			if enabled {
				s.data.NotificationPreferences = append(s.data.NotificationPreferences[:i], s.data.NotificationPreferences[i+1:]...)
			} else {
				s.data.NotificationPreferences[i].Enabled = false
			}
			return s.persistMutationLocked(before)
		}
	}
	if !enabled {
		s.data.NotificationPreferences = append(s.data.NotificationPreferences, NotificationPreference{UserID: userID, BundleID: bundleID, Enabled: false})
	}
	if enabled {
		return nil
	}
	return s.persistMutationLocked(before)
}

// ListNotificationPage uses an opaque notification ID cursor. It does not expose
// notifications of other users or organizations and sorts ties deterministically.
func (s *Store) ListNotificationPage(ctx context.Context, userID, organizationID string, limit int, unreadOnly bool, beforeID string) ([]NotificationRecord, string, int, error) {
	if limit <= 0 || limit > 100 {
		limit = 40
	}
	userID, organizationID = strings.TrimSpace(userID), strings.TrimSpace(organizationID)
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, "", 0, err
	}
	defer s.mu.RUnlock()
	all := make([]NotificationRecord, 0)
	unread := 0
	var cursor NotificationRecord
	found := beforeID == ""
	for _, item := range s.data.Notifications {
		if item.UserID != userID || (item.OrganizationID != "" && item.OrganizationID != organizationID) {
			continue
		}
		if item.ReadAt.IsZero() {
			unread++
		}
		if item.ID == beforeID {
			cursor = item
			found = true
		}
		if !unreadOnly || item.ReadAt.IsZero() {
			all = append(all, item)
		}
	}
	if !found {
		return []NotificationRecord{}, "", unread, nil
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].CreatedAt.Equal(all[j].CreatedAt) {
			return all[i].ID > all[j].ID
		}
		return all[i].CreatedAt.After(all[j].CreatedAt)
	})
	if beforeID != "" {
		pos := 0
		for pos < len(all) && (all[pos].CreatedAt.After(cursor.CreatedAt) || (all[pos].CreatedAt.Equal(cursor.CreatedAt) && all[pos].ID >= cursor.ID)) {
			pos++
		}
		all = all[pos:]
	}
	next := ""
	if len(all) > limit {
		next = all[limit-1].ID
		all = all[:limit]
	}
	return append([]NotificationRecord(nil), all...), next, unread, nil
}

func (s *Store) deleteNotificationPreferencesForUserLocked(userID string) {
	filtered := s.data.NotificationPreferences[:0]
	for _, item := range s.data.NotificationPreferences {
		if item.UserID != userID {
			filtered = append(filtered, item)
		}
	}
	s.data.NotificationPreferences = filtered
}
