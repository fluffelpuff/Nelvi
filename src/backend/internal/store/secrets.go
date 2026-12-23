package store

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	SecretScopeSystem       = "system"
	SecretScopeOrganization = "organization"
	SecretScopeBundle       = "bundle"
	SecretScopeAddon        = "addon"
)

type SecretEnvelope struct {
	Algorithm  string `json:"algorithm"`
	KeyID      string `json:"keyId"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
}

type SecretRecord struct {
	ID             string         `json:"id"`
	OrganizationID string         `json:"organizationId,omitempty"`
	Name           string         `json:"name"`
	Description    string         `json:"description,omitempty"`
	Scope          string         `json:"scope"`
	ScopeID        string         `json:"scopeId,omitempty"`
	Reference      string         `json:"reference"`
	Revision       uint64         `json:"revision"`
	Envelope       SecretEnvelope `json:"envelope"`
	CreatedAt      string         `json:"createdAt"`
	UpdatedAt      string         `json:"updatedAt"`
}

type PublicSecret struct {
	ID             string `json:"id"`
	OrganizationID string `json:"organizationId,omitempty"`
	Name           string `json:"name"`
	Description    string `json:"description,omitempty"`
	Scope          string `json:"scope"`
	ScopeID        string `json:"scopeId,omitempty"`
	Reference      string `json:"reference"`
	Revision       uint64 `json:"revision"`
	Algorithm      string `json:"algorithm"`
	KeyID          string `json:"keyId"`
	CreatedAt      string `json:"createdAt"`
	UpdatedAt      string `json:"updatedAt"`
}

type SecretAuditEntry struct {
	ID             string    `json:"id"`
	OrganizationID string    `json:"organizationId,omitempty"`
	Time           time.Time `json:"time"`
	Action         string    `json:"action"`
	SecretID       string    `json:"secretId"`
	Reference      string    `json:"reference"`
	Scope          string    `json:"scope"`
	ScopeID        string    `json:"scopeId,omitempty"`
	Revision       uint64    `json:"revision,omitempty"`
	UserID         string    `json:"userId,omitempty"`
	Username       string    `json:"username,omitempty"`
	RequestID      string    `json:"requestId,omitempty"`
	ClientKind     string    `json:"clientKind,omitempty"`
	ClientName     string    `json:"clientName,omitempty"`
	ConsumerKind   string    `json:"consumerKind,omitempty"`
	ConsumerID     string    `json:"consumerId,omitempty"`
	Purpose        string    `json:"purpose,omitempty"`
}

type SecretAuditContext struct {
	OrganizationID string
	UserID         string
	Username       string
	RequestID      string
	ClientKind     string
	ClientName     string
	ConsumerKind   string
	ConsumerID     string
	Purpose        string
	Retention      int
}

func (s *Store) SecretCount(ctx context.Context) (int, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return 0, err
	}
	defer s.mu.RUnlock()
	return len(s.data.Secrets), nil
}

func (s *Store) ListSecrets(ctx context.Context) ([]PublicSecret, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	result := make([]PublicSecret, 0, len(s.data.Secrets))
	for _, item := range s.data.Secrets {
		result = append(result, publicSecret(item))
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Scope != result[j].Scope {
			return result[i].Scope < result[j].Scope
		}
		if result[i].ScopeID != result[j].ScopeID {
			return result[i].ScopeID < result[j].ScopeID
		}
		return strings.ToLower(result[i].Name) < strings.ToLower(result[j].Name)
	})
	return result, nil
}

func (s *Store) ListSecretsForOrganization(ctx context.Context, organizationID string) ([]PublicSecret, error) {
	organizationID = strings.TrimSpace(organizationID)
	items, err := s.ListSecrets(ctx)
	if err != nil {
		return nil, err
	}
	if organizationID == "" {
		return items, nil
	}
	result := make([]PublicSecret, 0, len(items))
	for _, item := range items {
		if item.OrganizationID == organizationID {
			result = append(result, item)
		}
	}
	return result, nil
}

func (s *Store) SecretByIDForOrganization(ctx context.Context, organizationID, id string) (SecretRecord, bool, error) {
	item, ok, err := s.SecretByID(ctx, id)
	if err != nil {
		return SecretRecord{}, false, err
	}
	if !ok || (strings.TrimSpace(organizationID) != "" && item.OrganizationID != strings.TrimSpace(organizationID)) {
		return SecretRecord{}, false, nil
	}
	return item, true, nil
}

func (s *Store) SecretByID(ctx context.Context, id string) (SecretRecord, bool, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return SecretRecord{}, false, err
	}
	defer s.mu.RUnlock()
	id = strings.TrimSpace(id)
	for _, item := range s.data.Secrets {
		if item.ID == id {
			return item, true, nil
		}
	}
	return SecretRecord{}, false, nil
}

func (s *Store) SecretByReference(ctx context.Context, reference string) (SecretRecord, bool, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return SecretRecord{}, false, err
	}
	defer s.mu.RUnlock()
	reference = strings.TrimSpace(reference)
	for _, item := range s.data.Secrets {
		if item.Reference == reference {
			return item, true, nil
		}
	}
	return SecretRecord{}, false, nil
}

func (s *Store) CreateSecret(ctx context.Context, id, reference, name, description, scope, scopeID string, envelope SecretEnvelope, audit SecretAuditContext) (PublicSecret, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return PublicSecret{}, lockErr
	}
	defer s.mu.Unlock()
	id = strings.TrimSpace(id)
	reference = strings.TrimSpace(reference)
	if id == "" || reference == "" {
		return PublicSecret{}, errors.New("secret id and reference are required")
	}
	for _, item := range s.data.Secrets {
		if item.ID == id || item.Reference == reference {
			return PublicSecret{}, errors.New("secret id or reference already exists")
		}
	}
	name, description, scope, scopeID, err := normalizeSecretMetadata(name, description, scope, scopeID)
	if err != nil {
		return PublicSecret{}, err
	}
	for _, item := range s.data.Secrets {
		if item.Scope == scope && item.ScopeID == scopeID && strings.EqualFold(item.Name, name) {
			return PublicSecret{}, errors.New("secret name already exists in this scope")
		}
	}
	if err := validateSecretEnvelope(envelope); err != nil {
		return PublicSecret{}, err
	}
	before := cloneState(s.data)
	timestamp := now()
	item := SecretRecord{ID: id, OrganizationID: strings.TrimSpace(audit.OrganizationID), Name: name, Description: description, Scope: scope, ScopeID: scopeID, Reference: reference, Revision: 1, Envelope: envelope, CreatedAt: timestamp, UpdatedAt: timestamp}
	s.data.Secrets = append(s.data.Secrets, item)
	s.appendSecretAuditLocked("create", item, audit)
	if err := s.persistMutationLocked(before); err != nil {
		return PublicSecret{}, err
	}
	return publicSecret(item), nil
}

func (s *Store) UpdateSecretMetadata(ctx context.Context, id, name, description string, audit SecretAuditContext) (PublicSecret, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return PublicSecret{}, lockErr
	}
	defer s.mu.Unlock()
	id = strings.TrimSpace(id)
	for index := range s.data.Secrets {
		item := &s.data.Secrets[index]
		if item.ID != id {
			continue
		}
		if audit.OrganizationID != "" && item.OrganizationID != audit.OrganizationID {
			return PublicSecret{}, errors.New("secret not found")
		}
		normalizedName, normalizedDescription, _, _, err := normalizeSecretMetadata(name, description, item.Scope, item.ScopeID)
		if err != nil {
			return PublicSecret{}, err
		}
		for _, other := range s.data.Secrets {
			if other.ID != item.ID && other.Scope == item.Scope && other.ScopeID == item.ScopeID && strings.EqualFold(other.Name, normalizedName) {
				return PublicSecret{}, errors.New("secret name already exists in this scope")
			}
		}
		before := cloneState(s.data)
		item.Name = normalizedName
		item.Description = normalizedDescription
		item.UpdatedAt = now()
		s.appendSecretAuditLocked("metadata.update", *item, audit)
		if err := s.persistMutationLocked(before); err != nil {
			return PublicSecret{}, err
		}
		return publicSecret(*item), nil
	}
	return PublicSecret{}, errors.New("secret not found")
}

func (s *Store) RotateSecret(ctx context.Context, id string, envelope SecretEnvelope, audit SecretAuditContext) (PublicSecret, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return PublicSecret{}, lockErr
	}
	defer s.mu.Unlock()
	id = strings.TrimSpace(id)
	if err := validateSecretEnvelope(envelope); err != nil {
		return PublicSecret{}, err
	}
	for index := range s.data.Secrets {
		item := &s.data.Secrets[index]
		if item.ID != id {
			continue
		}
		if audit.OrganizationID != "" && item.OrganizationID != audit.OrganizationID {
			return PublicSecret{}, errors.New("secret not found")
		}
		before := cloneState(s.data)
		item.Revision++
		item.Envelope = envelope
		item.UpdatedAt = now()
		s.appendSecretAuditLocked("rotate", *item, audit)
		if err := s.persistMutationLocked(before); err != nil {
			return PublicSecret{}, err
		}
		return publicSecret(*item), nil
	}
	return PublicSecret{}, errors.New("secret not found")
}

func (s *Store) DeleteSecret(ctx context.Context, id string, audit SecretAuditContext) error {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	id = strings.TrimSpace(id)
	for index, item := range s.data.Secrets {
		if item.ID != id {
			continue
		}
		if audit.OrganizationID != "" && item.OrganizationID != audit.OrganizationID {
			return errors.New("secret not found")
		}
		before := cloneState(s.data)
		s.appendSecretAuditLocked("delete", item, audit)
		s.data.Secrets = append(s.data.Secrets[:index], s.data.Secrets[index+1:]...)
		return s.persistMutationLocked(before)
	}
	return errors.New("secret not found")
}

func (s *Store) AppendSecretResolveAudit(ctx context.Context, item SecretRecord, audit SecretAuditContext) error {
	if audit.OrganizationID != "" && item.OrganizationID != audit.OrganizationID {
		return errors.New("secret not found")
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	before := cloneState(s.data)
	s.appendSecretAuditLocked("resolve", item, audit)
	return s.persistMutationLocked(before)
}

func (s *Store) ListSecretAudit(ctx context.Context, limit int) ([]SecretAuditEntry, error) {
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
	start := len(s.data.SecretAudit) - limit
	if start < 0 {
		start = 0
	}
	result := make([]SecretAuditEntry, 0, len(s.data.SecretAudit)-start)
	for i := len(s.data.SecretAudit) - 1; i >= start; i-- {
		result = append(result, s.data.SecretAudit[i])
	}
	return result, nil
}

func (s *Store) ListSecretAuditForOrganization(ctx context.Context, organizationID string, limit int) ([]SecretAuditEntry, error) {
	organizationID = strings.TrimSpace(organizationID)
	items, err := s.ListSecretAudit(ctx, 1000)
	if err != nil {
		return nil, err
	}
	result := make([]SecretAuditEntry, 0, len(items))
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

func (s *Store) SecretAuditCountForOrganization(ctx context.Context, organizationID string) (int, error) {
	organizationID = strings.TrimSpace(organizationID)
	if err := s.mu.AcquireRead(ctx); err != nil {
		return 0, err
	}
	defer s.mu.RUnlock()
	count := 0
	for _, item := range s.data.SecretAudit {
		if organizationID == "" || item.OrganizationID == organizationID {
			count++
		}
	}
	return count, nil
}

func (s *Store) SecretAuditCount(ctx context.Context) (int, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return 0, err
	}
	defer s.mu.RUnlock()
	return len(s.data.SecretAudit), nil
}

func (s *Store) appendSecretAuditLocked(action string, item SecretRecord, audit SecretAuditContext) {
	entry := SecretAuditEntry{ID: "sa-" + randomID(), OrganizationID: item.OrganizationID, Time: time.Now().UTC(), Action: action, SecretID: item.ID, Reference: item.Reference, Scope: item.Scope, ScopeID: item.ScopeID, Revision: item.Revision, UserID: audit.UserID, Username: audit.Username, RequestID: audit.RequestID, ClientKind: audit.ClientKind, ClientName: audit.ClientName, ConsumerKind: audit.ConsumerKind, ConsumerID: audit.ConsumerID, Purpose: audit.Purpose}
	s.data.SecretAudit = append(s.data.SecretAudit, entry)
	retention := audit.Retention
	if retention <= 0 {
		retention = 10000
	}
	if len(s.data.SecretAudit) > retention {
		s.data.SecretAudit = append([]SecretAuditEntry(nil), s.data.SecretAudit[len(s.data.SecretAudit)-retention:]...)
	}
}

func normalizeSecretMetadata(name, description, scope, scopeID string) (string, string, string, string, error) {
	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)
	scope = strings.ToLower(strings.TrimSpace(scope))
	scopeID = strings.TrimSpace(scopeID)
	if name == "" {
		return "", "", "", "", errors.New("secret name is required")
	}
	if len(name) > 120 {
		return "", "", "", "", errors.New("secret name is too long")
	}
	if len(description) > 500 {
		return "", "", "", "", errors.New("secret description is too long")
	}
	switch scope {
	case SecretScopeSystem, SecretScopeOrganization:
		if scopeID != "" {
			return "", "", "", "", fmt.Errorf("%s secret must not have scopeId", scope)
		}
	case SecretScopeBundle, SecretScopeAddon:
		if scopeID == "" {
			return "", "", "", "", fmt.Errorf("%s secret requires scopeId", scope)
		}
		if len(scopeID) > 160 {
			return "", "", "", "", errors.New("secret scopeId is too long")
		}
	default:
		return "", "", "", "", errors.New("secret scope must be system, organization, bundle or addon")
	}
	return name, description, scope, scopeID, nil
}

func validateSecretEnvelope(envelope SecretEnvelope) error {
	if strings.TrimSpace(envelope.Algorithm) == "" || strings.TrimSpace(envelope.KeyID) == "" || strings.TrimSpace(envelope.Nonce) == "" || strings.TrimSpace(envelope.Ciphertext) == "" {
		return errors.New("secret envelope is incomplete")
	}
	return nil
}

func publicSecret(item SecretRecord) PublicSecret {
	return PublicSecret{ID: item.ID, OrganizationID: item.OrganizationID, Name: item.Name, Description: item.Description, Scope: item.Scope, ScopeID: item.ScopeID, Reference: item.Reference, Revision: item.Revision, Algorithm: item.Envelope.Algorithm, KeyID: item.Envelope.KeyID, CreatedAt: item.CreatedAt, UpdatedAt: item.UpdatedAt}
}
