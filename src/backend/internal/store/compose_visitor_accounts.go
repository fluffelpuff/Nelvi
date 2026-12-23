package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"strings"
)

// ComposeVisitorAccount is persisted independently from Workspace principals.
// Password and recovery secrets are never exposed in PublicUser projections.
type ComposeVisitorAccount struct {
	ID             string `json:"id"`
	OrganizationID string `json:"organizationId"`
	AppID          string `json:"appId"`
	Username       string `json:"username"`
	DisplayName    string `json:"displayName"`
	PasswordHash   string `json:"passwordHash"`
	RecoveryHash   string `json:"recoveryHash"`
	Enabled        bool   `json:"enabled"`
	CreatedAt      string `json:"createdAt"`
	UpdatedAt      string `json:"updatedAt"`
}

func composeVisitorPublic(v ComposeVisitorAccount) PublicUser {
	return PublicUser{ID: v.ID, Kind: PrincipalComposeVisitor, Username: v.Username, DisplayName: v.DisplayName, Role: "user", Enabled: v.Enabled, OrganizationID: v.OrganizationID, HomeOrganizationID: v.OrganizationID, OrganizationRole: "visitor", CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt}
}

func newRecoveryCode() (string, string, error) {
	data := make([]byte, 32)
	if _, err := rand.Read(data); err != nil {
		return "", "", err
	}
	code := hex.EncodeToString(data)
	digest := sha256.Sum256([]byte(code))
	return code, hex.EncodeToString(digest[:]), nil
}

func validVisitorPassword(password string) bool { return len(password) >= 12 && len(password) <= 4096 }
func validVisitorUsername(username string) bool {
	if len(username) < 3 || len(username) > 128 {
		return false
	}
	for _, c := range username {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

// RegisterComposeVisitor never creates a Workspace User or organization membership.
// The caller must establish publication and registration policy before invoking it.
func (s *Store) RegisterComposeVisitor(ctx context.Context, org, app, username, displayName, password string) (PublicUser, string, error) {
	username = normalizeUsername(username)
	if !validVisitorUsername(username) || !validVisitorPassword(password) || len(displayName) > 160 || len(app) > 160 || org == "" || app == "" {
		return PublicUser{}, "", errors.New("invalid visitor registration")
	}
	hash, err := hashPassword(password)
	if err != nil {
		return PublicUser{}, "", err
	}
	recovery, recHash, err := newRecoveryCode()
	if err != nil {
		return PublicUser{}, "", err
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return PublicUser{}, "", lockErr
	}
	defer s.mu.Unlock()
	if !s.organizationEnabledLocked(org) {
		return PublicUser{}, "", errors.New("registration unavailable")
	}
	for _, v := range s.data.ComposeVisitors {
		if v.OrganizationID == org && v.AppID == app && v.Username == username {
			return PublicUser{}, "", errors.New("registration unavailable")
		}
	}
	timestamp := now()
	v := ComposeVisitorAccount{ID: randomID(), OrganizationID: org, AppID: app, Username: username, DisplayName: strings.TrimSpace(displayName), PasswordHash: hash, RecoveryHash: recHash, Enabled: true, CreatedAt: timestamp, UpdatedAt: timestamp}
	if v.DisplayName == "" {
		v.DisplayName = username
	}
	before := cloneState(s.data)
	s.data.ComposeVisitors = append(s.data.ComposeVisitors, v)
	if err := s.persistMutationLocked(before); err != nil {
		return PublicUser{}, "", err
	}
	return composeVisitorPublic(v), recovery, nil
}

func (s *Store) AuthenticateComposeVisitor(ctx context.Context, org, app, username, password string) (PublicUser, bool, error) {
	username = normalizeUsername(username)
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return PublicUser{}, false, lockErr
	}
	defer s.mu.RUnlock()
	for _, v := range s.data.ComposeVisitors {
		if v.OrganizationID == org && v.AppID == app && v.Username == username && v.Enabled && verifyPassword(password, v.PasswordHash) {
			return composeVisitorPublic(v), true, nil
		}
	}
	return PublicUser{}, false, nil
}

func (s *Store) ComposeVisitorByID(ctx context.Context, id, org, app string) (PublicUser, bool, error) {
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return PublicUser{}, false, lockErr
	}
	defer s.mu.RUnlock()
	for _, v := range s.data.ComposeVisitors {
		if v.ID == id && v.OrganizationID == org && v.AppID == app && v.Enabled && s.organizationEnabledLocked(org) {
			return composeVisitorPublic(v), true, nil
		}
	}
	return PublicUser{}, false, nil
}

// Reset uses an offline recovery code. There is no email-based recovery claim.
// A successful reset returns the new recovery code and the persisted visitor ID.
func (s *Store) ResetComposeVisitorPassword(ctx context.Context, org, app, username, recovery, password string) (string, string, error) {
	if !validVisitorPassword(password) || len(recovery) != 64 {
		return "", "", errors.New("recovery denied")
	}
	hash, err := hashPassword(password)
	if err != nil {
		return "", "", err
	}
	next, nextHash, err := newRecoveryCode()
	if err != nil {
		return "", "", err
	}
	digest := sha256.Sum256([]byte(recovery))
	supplied := hex.EncodeToString(digest[:])
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return "", "", lockErr
	}
	defer s.mu.Unlock()
	for i, v := range s.data.ComposeVisitors {
		if v.OrganizationID != org || v.AppID != app || v.Username != normalizeUsername(username) || !v.Enabled {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(v.RecoveryHash), []byte(supplied)) != 1 {
			break
		}
		before := cloneState(s.data)
		s.data.ComposeVisitors[i].PasswordHash = hash
		s.data.ComposeVisitors[i].RecoveryHash = nextHash
		s.data.ComposeVisitors[i].UpdatedAt = now()
		if err := s.persistMutationLocked(before); err != nil {
			return "", "", err
		}
		return next, v.ID, nil
	}
	return "", "", errors.New("recovery denied")
}
