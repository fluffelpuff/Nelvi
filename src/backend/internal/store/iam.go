package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	sessionTokenPrefix = "nvs1"
	apiTokenPrefix     = "nvt1"
)

type SessionClient struct {
	Name           string `json:"name"`
	Version        string `json:"version,omitempty"`
	Kind           string `json:"kind,omitempty"`
	Platform       string `json:"platform,omitempty"`
	InstallationID string `json:"installationId,omitempty"`
}

type AuthSession struct {
	ID             string    `json:"id"`
	UserID         string    `json:"userId"`
	OrganizationID string    `json:"organizationId,omitempty"`
	TokenHash      string    `json:"tokenHash"`
	ClientName     string    `json:"clientName,omitempty"`
	ClientKind     string    `json:"clientKind,omitempty"`
	ClientVersion  string    `json:"clientVersion,omitempty"`
	ClientPlatform string    `json:"clientPlatform,omitempty"`
	InstallationID string    `json:"installationId,omitempty"`
	CreatedAt      time.Time `json:"createdAt"`
	ExpiresAt      time.Time `json:"expiresAt"`
}

type PublicSession struct {
	ID             string    `json:"id"`
	UserID         string    `json:"userId"`
	OrganizationID string    `json:"organizationId,omitempty"`
	ClientName     string    `json:"clientName,omitempty"`
	ClientKind     string    `json:"clientKind,omitempty"`
	ClientVersion  string    `json:"clientVersion,omitempty"`
	ClientPlatform string    `json:"clientPlatform,omitempty"`
	InstallationID string    `json:"installationId,omitempty"`
	CreatedAt      time.Time `json:"createdAt"`
	ExpiresAt      time.Time `json:"expiresAt"`
}

type APIToken struct {
	ID         string    `json:"id"`
	UserID     string    `json:"userId"`
	Name       string    `json:"name"`
	SecretHash string    `json:"secretHash"`
	Prefix     string    `json:"prefix"`
	CreatedAt  time.Time `json:"createdAt"`
	ExpiresAt  time.Time `json:"expiresAt"`
	LastUsedAt time.Time `json:"lastUsedAt,omitempty"`
}

type PublicAPIToken struct {
	ID         string    `json:"id"`
	UserID     string    `json:"userId"`
	Name       string    `json:"name"`
	Prefix     string    `json:"prefix"`
	CreatedAt  time.Time `json:"createdAt"`
	ExpiresAt  time.Time `json:"expiresAt"`
	LastUsedAt time.Time `json:"lastUsedAt,omitempty"`
}

func (s *Store) ListServiceAccounts(ctx context.Context) ([]PublicUser, error) {
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return nil, lockErr
	}
	defer s.mu.RUnlock()
	result := make([]PublicUser, 0)
	for _, user := range s.data.Users {
		if principalKind(user) == PrincipalService {
			result = append(result, public(user))
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Username < result[j].Username })
	return result, nil
}

func (s *Store) ListPrincipals(ctx context.Context) ([]PublicUser, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	result := make([]PublicUser, 0, len(s.data.Users))
	for _, user := range s.data.Users {
		result = append(result, public(user))
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Username < result[j].Username })
	return result, nil
}

func (s *Store) CreateServiceAccount(ctx context.Context, username, displayName string, groupIDs []string) (PublicUser, error) {
	return s.CreateServiceAccountInOrganization(ctx, username, displayName, groupIDs, DefaultOrganizationID, "member", nil)
}

// CreateServiceAccountInOrganization mirrors human identity creation: the
// technical identity and its single home-organization assignment are persisted
// atomically so automation credentials never inherit a transient root scope.
func (s *Store) CreateServiceAccountInOrganization(ctx context.Context, username, displayName string, groupIDs []string, organizationID, organizationRole string, organizationGroupIDs []string) (PublicUser, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return PublicUser{}, lockErr
	}
	defer s.mu.Unlock()
	username = normalizeUsername(username)
	organizationID = strings.TrimSpace(organizationID)
	if username == "" {
		return PublicUser{}, errors.New("Servicekonto-Name ist erforderlich")
	}
	if len(username) > 120 {
		return PublicUser{}, errors.New("Servicekonto-Name ist zu lang")
	}
	if organizationID == "" {
		organizationID = DefaultOrganizationID
	}
	if !s.organizationEnabledLocked(organizationID) {
		return PublicUser{}, errors.New("Zielorganisation wurde nicht gefunden oder ist deaktiviert")
	}
	for _, user := range s.data.Users {
		if user.Username == username {
			return PublicUser{}, errors.New("Name ist bereits vergeben")
		}
	}
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = username
	}
	before := cloneState(s.data)
	timestamp := now()
	user := User{
		ID:          randomID(),
		Kind:        PrincipalService,
		Username:    username,
		DisplayName: displayName,
		Role:        "user",
		Enabled:     true,
		GroupIDs:    s.normalizeGroupIDsLocked(groupIDs, "user"),
		CreatedAt:   timestamp,
		UpdatedAt:   timestamp,
	}
	s.data.Users = append(s.data.Users, user)
	s.data.OrganizationAssignments = append(s.data.OrganizationAssignments, OrganizationAssignment{
		OrganizationID: organizationID,
		UserID:         user.ID,
		Role:           normalizeOrganizationRole(organizationRole),
		Enabled:        true,
		GroupIDs:       s.normalizeOrganizationGroupIDsLocked(organizationID, organizationGroupIDs),
		CreatedAt:      timestamp,
		UpdatedAt:      timestamp,
	})
	if err := s.persistMutationLocked(before); err != nil {
		return PublicUser{}, err
	}
	out := public(user)
	out.HomeOrganizationID = organizationID
	return out, nil
}

func (s *Store) UpdateServiceAccount(ctx context.Context, id, displayName string, enabled bool, groupIDs []string) (PublicUser, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return PublicUser{}, lockErr
	}
	defer s.mu.Unlock()
	for index := range s.data.Users {
		user := &s.data.Users[index]
		if user.ID != id {
			continue
		}
		if principalKind(*user) != PrincipalService {
			return PublicUser{}, errors.New("Identität ist kein Servicekonto")
		}
		before := cloneState(s.data)
		user.DisplayName = strings.TrimSpace(displayName)
		if user.DisplayName == "" {
			user.DisplayName = user.Username
		}
		user.Enabled = enabled
		user.Role = "user"
		user.GroupIDs = s.normalizeGroupIDsLocked(groupIDs, "user")
		user.UpdatedAt = now()
		for membershipIndex := range s.data.OrganizationAssignments {
			membership := &s.data.OrganizationAssignments[membershipIndex]
			if membership.OrganizationID == DefaultOrganizationID && membership.UserID == user.ID {
				membership.GroupIDs = s.normalizeOrganizationGroupIDsLocked(DefaultOrganizationID, user.GroupIDs)
				membership.UpdatedAt = user.UpdatedAt
				break
			}
		}
		if err := s.persistMutationLocked(before); err != nil {
			return PublicUser{}, err
		}
		return public(*user), nil
	}
	return PublicUser{}, errors.New("Servicekonto wurde nicht gefunden")
}

func (s *Store) DeleteServiceAccount(ctx context.Context, id string) error {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	for index, user := range s.data.Users {
		if user.ID != id {
			continue
		}
		if principalKind(user) != PrincipalService {
			return errors.New("Identität ist kein Servicekonto")
		}
		before := cloneState(s.data)
		s.removePrincipalLocked(index, id)
		return s.persistMutationLocked(before)
	}
	return errors.New("Servicekonto wurde nicht gefunden")
}

func (s *Store) removePrincipalLocked(index int, id string) {
	s.data.Users = append(s.data.Users[:index], s.data.Users[index+1:]...)
	filtered := s.data.OrganizationAssignments[:0]
	for _, assignment := range s.data.OrganizationAssignments {
		if assignment.UserID != id {
			filtered = append(filtered, assignment)
		}
	}
	s.data.OrganizationAssignments = filtered
	delete(s.data.Settings, id)
	s.deleteSettingsForOwnerLocked(SettingScopeUser, id)
	s.deleteNotificationPreferencesForUserLocked(id)
	s.removeAuthArtifactsForUserLocked(id)
}

func (s *Store) removeAuthArtifactsForUserLocked(userID string) {
	s.revokeUserSessionsLocked(userID, "")
	filteredTokens := s.data.APITokens[:0]
	for _, token := range s.data.APITokens {
		if token.UserID != userID {
			filteredTokens = append(filteredTokens, token)
		}
	}
	s.data.APITokens = filteredTokens
}

func (s *Store) CreateSession(ctx context.Context, userID, clientName string, ttl time.Duration) (string, PublicSession, error) {
	return s.CreateSessionForClient(ctx, userID, SessionClient{Name: strings.TrimSpace(clientName), Kind: "web"}, ttl)
}

func (s *Store) CreateSessionForClient(ctx context.Context, userID string, client SessionClient, ttl time.Duration) (string, PublicSession, error) {
	if ttl <= 0 {
		return "", PublicSession{}, errors.New("Sitzungsdauer muss positiv sein")
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return "", PublicSession{}, lockErr
	}
	defer s.mu.Unlock()
	var principal *User
	for i := range s.data.Users {
		if s.data.Users[i].ID == userID {
			principal = &s.data.Users[i]
			break
		}
	}
	if principal == nil || !principal.Enabled {
		return "", PublicSession{}, errors.New("Identität ist nicht aktiv")
	}
	secret, err := randomCredentialSecret(32)
	if err != nil {
		return "", PublicSession{}, err
	}
	id := randomID()
	raw := sessionTokenPrefix + "." + id + "." + secret
	nowValue := time.Now().UTC()
	item := AuthSession{
		ID:             id,
		UserID:         userID,
		TokenHash:      credentialHash(secret),
		ClientName:     strings.TrimSpace(client.Name),
		ClientKind:     normalizeClientKind(client.Kind),
		ClientVersion:  strings.TrimSpace(client.Version),
		ClientPlatform: strings.TrimSpace(client.Platform),
		InstallationID: strings.TrimSpace(client.InstallationID),
		CreatedAt:      nowValue,
		ExpiresAt:      nowValue.Add(ttl),
	}
	if assignment, ok := s.organizationAssignmentLocked(userID); ok && assignment.Enabled {
		item.OrganizationID = assignment.OrganizationID
	}
	before := cloneState(s.data)
	s.data.Sessions = append(s.data.Sessions, item)
	if err := s.persistMutationLocked(before); err != nil {
		return "", PublicSession{}, err
	}
	return raw, publicSession(item), nil
}

func (s *Store) ResolveSession(ctx context.Context, raw string) (PublicUser, PublicSession, bool, error) {
	id, secret, ok := parseCredential(raw, sessionTokenPrefix)
	if !ok {
		return PublicUser{}, PublicSession{}, false, nil
	}
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return PublicUser{}, PublicSession{}, false, lockErr
	}
	defer s.mu.RUnlock()
	nowValue := time.Now().UTC()
	for _, item := range s.data.Sessions {
		if item.ID != id || !secureHashEqual(item.TokenHash, credentialHash(secret)) || !nowValue.Before(item.ExpiresAt) {
			continue
		}
		for _, user := range s.data.Users {
			if user.ID == item.UserID && user.Enabled {
				contextual, ok := s.contextualUserLocked(user, item.OrganizationID)
				if !ok {
					return PublicUser{}, PublicSession{}, false, nil
				}
				return contextual, publicSession(item), true, nil
			}
		}
		return PublicUser{}, PublicSession{}, false, nil
	}
	return PublicUser{}, PublicSession{}, false, nil
}

func (s *Store) ListSessions(ctx context.Context, userID string) ([]PublicSession, error) {
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return nil, lockErr
	}
	defer s.mu.RUnlock()
	nowValue := time.Now().UTC()
	result := make([]PublicSession, 0)
	for _, item := range s.data.Sessions {
		if userID != "" && item.UserID != userID {
			continue
		}
		if !nowValue.Before(item.ExpiresAt) {
			continue
		}
		result = append(result, publicSession(item))
	}
	sort.Slice(result, func(i, j int) bool { return result[i].CreatedAt.After(result[j].CreatedAt) })
	return result, nil
}

func (s *Store) SessionByID(ctx context.Context, id string) (PublicSession, bool, error) {
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return PublicSession{}, false, lockErr
	}
	defer s.mu.RUnlock()
	nowValue := time.Now().UTC()
	for _, item := range s.data.Sessions {
		if item.ID == id && nowValue.Before(item.ExpiresAt) {
			return publicSession(item), true, nil
		}
	}
	return PublicSession{}, false, nil
}

func (s *Store) RevokeSession(ctx context.Context, id string) (bool, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return false, lockErr
	}
	defer s.mu.Unlock()
	for index, item := range s.data.Sessions {
		if item.ID != id {
			continue
		}
		before := cloneState(s.data)
		s.data.Sessions = append(s.data.Sessions[:index], s.data.Sessions[index+1:]...)
		if err := s.persistMutationLocked(before); err != nil {
			return false, err
		}
		return true, nil
	}
	return false, nil
}

func (s *Store) RevokeUserSessions(ctx context.Context, userID, exceptSessionID string) (int, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return 0, lockErr
	}
	defer s.mu.Unlock()
	if s.syncErr != nil {
		return 0, s.syncErr
	}
	before := cloneState(s.data)
	count := s.revokeUserSessionsLocked(userID, exceptSessionID)
	if count == 0 {
		return 0, nil
	}
	if err := s.persistMutationLocked(before); err != nil {
		return 0, err
	}
	return count, nil
}

func (s *Store) revokeUserSessionsLocked(userID, exceptSessionID string) int {
	filtered := s.data.Sessions[:0]
	count := 0
	for _, item := range s.data.Sessions {
		if item.UserID == userID && item.ID != exceptSessionID {
			count++
			continue
		}
		filtered = append(filtered, item)
	}
	s.data.Sessions = filtered
	return count
}

func (s *Store) CreateAPIToken(ctx context.Context, userID, name string, expiresAt time.Time) (string, PublicAPIToken, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", PublicAPIToken{}, errors.New("Token-Name ist erforderlich")
	}
	if len(name) > 120 {
		return "", PublicAPIToken{}, errors.New("Token-Name ist zu lang")
	}
	nowValue := time.Now().UTC()
	if !expiresAt.After(nowValue) {
		return "", PublicAPIToken{}, errors.New("Token-Ablauf muss in der Zukunft liegen")
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return "", PublicAPIToken{}, lockErr
	}
	defer s.mu.Unlock()
	principalFound := false
	for _, user := range s.data.Users {
		if user.ID == userID && user.Enabled {
			principalFound = true
			break
		}
	}
	if !principalFound {
		return "", PublicAPIToken{}, errors.New("Identität ist nicht aktiv")
	}
	secret, err := randomCredentialSecret(32)
	if err != nil {
		return "", PublicAPIToken{}, err
	}
	id := randomID()
	raw := apiTokenPrefix + "." + id + "." + secret
	prefix := secret
	if len(prefix) > 8 {
		prefix = prefix[:8]
	}
	item := APIToken{
		ID:         id,
		UserID:     userID,
		Name:       name,
		SecretHash: credentialHash(secret),
		Prefix:     prefix,
		CreatedAt:  nowValue,
		ExpiresAt:  expiresAt.UTC(),
	}
	before := cloneState(s.data)
	s.data.APITokens = append(s.data.APITokens, item)
	if err := s.persistMutationLocked(before); err != nil {
		return "", PublicAPIToken{}, err
	}
	return raw, publicAPIToken(item), nil
}

func (s *Store) ResolveAPIToken(ctx context.Context, raw string) (PublicUser, PublicAPIToken, bool, error) {
	id, secret, ok := parseCredential(raw, apiTokenPrefix)
	if !ok {
		return PublicUser{}, PublicAPIToken{}, false, nil
	}
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return PublicUser{}, PublicAPIToken{}, false, lockErr
	}
	defer s.mu.RUnlock()
	nowValue := time.Now().UTC()
	for _, item := range s.data.APITokens {
		if item.ID != id || !secureHashEqual(item.SecretHash, credentialHash(secret)) || !nowValue.Before(item.ExpiresAt) {
			continue
		}
		for _, user := range s.data.Users {
			if user.ID == item.UserID && user.Enabled {
				return s.effectivePublicUserLocked(user), publicAPIToken(item), true, nil
			}
		}
		return PublicUser{}, PublicAPIToken{}, false, nil
	}
	return PublicUser{}, PublicAPIToken{}, false, nil
}

func (s *Store) TouchAPIToken(ctx context.Context, id string) error {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	for index := range s.data.APITokens {
		if s.data.APITokens[index].ID != id {
			continue
		}
		before := cloneState(s.data)
		s.data.APITokens[index].LastUsedAt = time.Now().UTC()
		return s.persistMutationLocked(before)
	}
	return errors.New("API-Token wurde nicht gefunden")
}

func (s *Store) ListAPITokens(ctx context.Context, userID string) ([]PublicAPIToken, error) {
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return nil, lockErr
	}
	defer s.mu.RUnlock()
	nowValue := time.Now().UTC()
	result := make([]PublicAPIToken, 0)
	for _, item := range s.data.APITokens {
		if userID != "" && item.UserID != userID {
			continue
		}
		if !nowValue.Before(item.ExpiresAt) {
			continue
		}
		result = append(result, publicAPIToken(item))
	}
	sort.Slice(result, func(i, j int) bool { return result[i].CreatedAt.After(result[j].CreatedAt) })
	return result, nil
}

func (s *Store) APITokenByID(ctx context.Context, id string) (PublicAPIToken, bool, error) {
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return PublicAPIToken{}, false, lockErr
	}
	defer s.mu.RUnlock()
	nowValue := time.Now().UTC()
	for _, item := range s.data.APITokens {
		if item.ID == id && nowValue.Before(item.ExpiresAt) {
			return publicAPIToken(item), true, nil
		}
	}
	return PublicAPIToken{}, false, nil
}

func (s *Store) RevokeAPIToken(ctx context.Context, id string) (bool, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return false, lockErr
	}
	defer s.mu.Unlock()
	for index, item := range s.data.APITokens {
		if item.ID != id {
			continue
		}
		before := cloneState(s.data)
		s.data.APITokens = append(s.data.APITokens[:index], s.data.APITokens[index+1:]...)
		if err := s.persistMutationLocked(before); err != nil {
			return false, err
		}
		return true, nil
	}
	return false, nil
}

func (s *Store) CleanupAuthArtifacts(ctx context.Context) (int, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return 0, lockErr
	}
	defer s.mu.Unlock()
	before := cloneState(s.data)
	removed := s.cleanupAuthArtifactsLocked(time.Now().UTC())
	if removed == 0 {
		return 0, nil
	}
	if err := s.persistMutationLocked(before); err != nil {
		return 0, err
	}
	return removed, nil
}

func (s *Store) cleanupAuthArtifactsLocked(nowValue time.Time) int {
	removed := 0
	if len(s.data.Sessions) > 0 {
		filtered := s.data.Sessions[:0]
		for _, item := range s.data.Sessions {
			if !nowValue.Before(item.ExpiresAt) {
				removed++
				continue
			}
			filtered = append(filtered, item)
		}
		s.data.Sessions = filtered
	}
	if len(s.data.APITokens) > 0 {
		filtered := s.data.APITokens[:0]
		for _, item := range s.data.APITokens {
			if !nowValue.Before(item.ExpiresAt) {
				removed++
				continue
			}
			filtered = append(filtered, item)
		}
		s.data.APITokens = filtered
	}
	return removed
}

func publicSession(item AuthSession) PublicSession {
	return PublicSession{
		ID: item.ID, UserID: item.UserID, OrganizationID: item.OrganizationID, ClientName: item.ClientName, ClientKind: item.ClientKind,
		ClientVersion: item.ClientVersion, ClientPlatform: item.ClientPlatform, InstallationID: item.InstallationID,
		CreatedAt: item.CreatedAt, ExpiresAt: item.ExpiresAt,
	}
}

func normalizeClientKind(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "desktop":
		return "desktop"
	case "service":
		return "service"
	default:
		return "web"
	}
}

func publicAPIToken(item APIToken) PublicAPIToken {
	return PublicAPIToken{ID: item.ID, UserID: item.UserID, Name: item.Name, Prefix: item.Prefix, CreatedAt: item.CreatedAt, ExpiresAt: item.ExpiresAt, LastUsedAt: item.LastUsedAt}
}

func parseCredential(raw, prefix string) (string, string, bool) {
	parts := strings.Split(strings.TrimSpace(raw), ".")
	if len(parts) != 3 || parts[0] != prefix || len(parts[1]) < 16 || len(parts[2]) < 32 {
		return "", "", false
	}
	return parts[1], parts[2], true
}

func credentialHash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return base64.RawStdEncoding.EncodeToString(sum[:])
}

func secureHashEqual(left, right string) bool {
	if len(left) != len(right) || left == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(left), []byte(right)) == 1
}

func randomCredentialSecret(size int) (string, error) {
	if size < 16 {
		return "", fmt.Errorf("credential secret size %d is too small", size)
	}
	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
