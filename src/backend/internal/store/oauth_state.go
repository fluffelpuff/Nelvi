package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// OAuthStateRecord stores only encrypted OAuth provider settings, grants and
// bearer tokens. The Core seals its payload using the instance Secrets key.
// Keys and expiry metadata are authenticated as associated data by the Core.
type OAuthStateRecord struct {
	Key       string          `json:"key"`
	Envelope  json.RawMessage `json:"envelope"`
	ExpiresAt int64           `json:"expiresAt,omitempty"`
}

var ErrOAuthKey = errors.New("invalid OAuth state key")

func validOAuthKey(k string) bool {
	return len(k) > 0 && len(k) <= 512 && !strings.ContainsAny(k, "\x00\n\r")
}
func oauthExpired(item OAuthStateRecord) bool {
	return item.ExpiresAt > 0 && item.ExpiresAt <= time.Now().Unix()
}
func oauthClone(item OAuthStateRecord) OAuthStateRecord {
	item.Envelope = append(json.RawMessage(nil), item.Envelope...)
	return item
}
func (s *Store) OAuthRecords(ctx context.Context, prefix string) ([]OAuthStateRecord, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	out := []OAuthStateRecord{}
	for _, item := range s.data.OAuthState {
		if strings.HasPrefix(item.Key, prefix) && !oauthExpired(item) {
			out = append(out, oauthClone(item))
		}
	}
	return out, nil
}
func (s *Store) OAuthRecord(ctx context.Context, key string) (OAuthStateRecord, bool, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return OAuthStateRecord{}, false, err
	}
	defer s.mu.RUnlock()
	for _, item := range s.data.OAuthState {
		if item.Key == key && !oauthExpired(item) {
			return oauthClone(item), true, nil
		}
	}
	return OAuthStateRecord{}, false, nil
}
func (s *Store) SaveOAuthRecord(ctx context.Context, item OAuthStateRecord) error {
	if !validOAuthKey(item.Key) || len(item.Envelope) == 0 || len(item.Envelope) > 1<<20 || !json.Valid(item.Envelope) {
		return ErrOAuthKey
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	before := cloneState(s.data)
	next := make([]OAuthStateRecord, 0, len(s.data.OAuthState)+1)
	for _, existing := range s.data.OAuthState {
		if existing.Key != item.Key && !oauthExpired(existing) {
			next = append(next, existing)
		}
	}
	next = append(next, oauthClone(item))
	s.data.OAuthState = next
	return s.persistMutationLocked(before)
}

// ConsumeOAuthRecord atomically removes a one-time OAuth ticket/state/grant.
// The coordinated Store lock also serializes this on a SQL-backed cluster.
func (s *Store) ConsumeOAuthRecord(ctx context.Context, key string) (OAuthStateRecord, bool, error) {
	if !validOAuthKey(key) {
		return OAuthStateRecord{}, false, ErrOAuthKey
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return OAuthStateRecord{}, false, lockErr
	}
	defer s.mu.Unlock()
	before := cloneState(s.data)
	var result OAuthStateRecord
	found := false
	next := make([]OAuthStateRecord, 0, len(s.data.OAuthState))
	for _, item := range s.data.OAuthState {
		if item.Key == key {
			if !oauthExpired(item) {
				result = oauthClone(item)
				found = true
			}
			continue
		}
		if !oauthExpired(item) {
			next = append(next, item)
		}
	}
	if len(next) == len(s.data.OAuthState) {
		return OAuthStateRecord{}, false, nil
	}
	s.data.OAuthState = next
	if err := s.persistMutationLocked(before); err != nil {
		return OAuthStateRecord{}, false, err
	}
	return result, found, nil
}
func (s *Store) DeleteOAuthRecord(ctx context.Context, key string) error {
	_, _, err := s.ConsumeOAuthRecord(ctx, key)
	return err
}

// DeleteOAuthRecordIfMatch removes exactly the encrypted revision that was
// inspected. A missing record is already clean; a replacement is never
// deleted. Compare and delete share the canonical coordinated Store mutation.
func (s *Store) DeleteOAuthRecordIfMatch(ctx context.Context, expected OAuthStateRecord) (bool, error) {
	if !validOAuthKey(expected.Key) || len(expected.Envelope) == 0 {
		return false, ErrOAuthKey
	}
	if err := s.mu.AcquireWrite(ctx); err != nil {
		return false, err
	}
	defer s.mu.Unlock()
	for i, current := range s.data.OAuthState {
		if current.Key != expected.Key {
			continue
		}
		if current.ExpiresAt != expected.ExpiresAt || !bytes.Equal(current.Envelope, expected.Envelope) {
			return false, nil
		}
		before := cloneState(s.data)
		s.data.OAuthState = append(s.data.OAuthState[:i], s.data.OAuthState[i+1:]...)
		if err := s.persistMutationLocked(before); err != nil {
			return false, err
		}
		return true, nil
	}
	return true, nil
}
