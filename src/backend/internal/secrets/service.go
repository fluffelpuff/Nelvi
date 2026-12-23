package secrets

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"nelvi/internal/persistence"
	"nelvi/internal/store"
)

var ErrLocked = errors.New("Nelvi Secrets Service is locked: configure a master key")

type Service struct {
	store          persistence.SecretStore
	protector      Protector
	maxValueBytes  int
	auditRetention int
}

type Status struct {
	Configured    bool   `json:"configured"`
	Locked        bool   `json:"locked"`
	Provider      string `json:"provider,omitempty"`
	KeyID         string `json:"keyId,omitempty"`
	Secrets       int    `json:"secrets"`
	AuditRecords  int    `json:"auditRecords"`
	MaxValueBytes int    `json:"maxValueBytes"`
}

type CreateInput struct {
	Name        string
	Description string
	Scope       string
	ScopeID     string
	Value       string
}

type ResolveContext struct {
	ConsumerKind string
	ConsumerID   string
	Purpose      string
}

func NewService(dataStore persistence.SecretStore, protector Protector, maxValueBytes, auditRetention int) *Service {
	if maxValueBytes <= 0 {
		maxValueBytes = 64 * 1024
	}
	if auditRetention <= 0 {
		auditRetention = 10000
	}
	return &Service{store: dataStore, protector: protector, maxValueBytes: maxValueBytes, auditRetention: auditRetention}
}

func (s *Service) Status(ctx context.Context) (Status, error) {
	count, err := s.store.SecretCount(ctx)
	if err != nil {
		return Status{}, err
	}
	auditCount, err := s.store.SecretAuditCount(ctx)
	if err != nil {
		return Status{}, err
	}
	status := Status{Configured: s.protector != nil, Locked: s.protector == nil, Secrets: count, AuditRecords: auditCount, MaxValueBytes: s.maxValueBytes}
	if s.protector != nil {
		status.Provider = s.protector.Provider()
		status.KeyID = s.protector.KeyID()
	}
	return status, nil
}

func (s *Service) ValidateExisting(ctx context.Context) error {
	items, err := s.store.ListSecrets(ctx)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return nil
	}
	if s.protector == nil {
		return fmt.Errorf("%w; %d encrypted secret(s) already exist", ErrLocked, len(items))
	}
	for _, meta := range items {
		item, ok, err := s.store.SecretByID(ctx, meta.ID)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("secret %s disappeared during validation", meta.ID)
		}
		plain, err := s.open(item)
		if err != nil {
			return fmt.Errorf("validate secret %s: %w", item.Reference, err)
		}
		clear(plain)
	}
	return nil
}

func (s *Service) List(ctx context.Context) ([]store.PublicSecret, error) {
	return s.store.ListSecrets(ctx)
}
func (s *Service) ListForOrganization(ctx context.Context, organizationID string) ([]store.PublicSecret, error) {
	return s.store.ListSecretsForOrganization(ctx, organizationID)
}
func (s *Service) Audit(ctx context.Context, limit int) ([]store.SecretAuditEntry, error) {
	return s.store.ListSecretAudit(ctx, limit)
}
func (s *Service) AuditForOrganization(ctx context.Context, organizationID string, limit int) ([]store.SecretAuditEntry, error) {
	return s.store.ListSecretAuditForOrganization(ctx, organizationID, limit)
}
func (s *Service) MetadataByReference(ctx context.Context, reference string) (store.PublicSecret, bool, error) {
	item, ok, err := s.store.SecretByReference(ctx, strings.TrimSpace(reference))
	if err != nil {
		return store.PublicSecret{}, false, err
	}
	if !ok {
		return store.PublicSecret{}, false, nil
	}
	return store.PublicSecret{ID: item.ID, OrganizationID: item.OrganizationID, Name: item.Name, Description: item.Description, Scope: item.Scope, ScopeID: item.ScopeID, Reference: item.Reference, Revision: item.Revision, Algorithm: item.Envelope.Algorithm, KeyID: item.Envelope.KeyID, CreatedAt: item.CreatedAt, UpdatedAt: item.UpdatedAt}, true, nil
}

func (s *Service) Create(ctx context.Context, input CreateInput, audit store.SecretAuditContext) (store.PublicSecret, error) {
	if s.protector == nil {
		return store.PublicSecret{}, ErrLocked
	}
	value := []byte(input.Value)
	defer clear(value)
	if err := s.validateValue(value); err != nil {
		return store.PublicSecret{}, err
	}
	id, err := newSecretID()
	if err != nil {
		return store.PublicSecret{}, err
	}
	reference := "secret://" + id
	envelope, err := s.protector.Seal(value, associatedData(id, input.Scope, input.ScopeID, 1))
	if err != nil {
		return store.PublicSecret{}, err
	}
	return s.store.CreateSecret(ctx, id, reference, input.Name, input.Description, input.Scope, input.ScopeID, toStoreEnvelope(envelope), withRetention(audit, s.auditRetention))
}

func (s *Service) UpdateMetadata(ctx context.Context, id, name, description string, audit store.SecretAuditContext) (store.PublicSecret, error) {
	return s.store.UpdateSecretMetadata(ctx, id, name, description, withRetention(audit, s.auditRetention))
}

func (s *Service) Rotate(ctx context.Context, id, valueText string, audit store.SecretAuditContext) (store.PublicSecret, error) {
	if s.protector == nil {
		return store.PublicSecret{}, ErrLocked
	}
	item, ok, err := s.store.SecretByIDForOrganization(ctx, audit.OrganizationID, strings.TrimSpace(id))
	if err != nil {
		return store.PublicSecret{}, err
	}
	if !ok {
		return store.PublicSecret{}, errors.New("secret not found")
	}
	value := []byte(valueText)
	defer clear(value)
	if err := s.validateValue(value); err != nil {
		return store.PublicSecret{}, err
	}
	nextRevision := item.Revision + 1
	envelope, err := s.protector.Seal(value, associatedData(item.ID, item.Scope, item.ScopeID, nextRevision))
	if err != nil {
		return store.PublicSecret{}, err
	}
	return s.store.RotateSecret(ctx, item.ID, toStoreEnvelope(envelope), withRetention(audit, s.auditRetention))
}

func (s *Service) Delete(ctx context.Context, id string, audit store.SecretAuditContext) error {
	return s.store.DeleteSecret(ctx, strings.TrimSpace(id), withRetention(audit, s.auditRetention))
}

// Resolve is intentionally an internal API. There is no WebSocket RPC that
// returns plaintext. Network Gateway and future addon/provider runtimes call
// this method server-side and receive a short-lived byte slice for immediate use.
func (s *Service) Resolve(ctx context.Context, reference string, consumer ResolveContext, audit store.SecretAuditContext) ([]byte, error) {
	if s.protector == nil {
		return nil, ErrLocked
	}
	item, ok, err := s.store.SecretByReference(ctx, strings.TrimSpace(reference))
	if err != nil {
		return nil, err
	}
	if !ok || (audit.OrganizationID != "" && item.OrganizationID != audit.OrganizationID) {
		return nil, errors.New("secret not found")
	}
	plain, err := s.open(item)
	if err != nil {
		return nil, err
	}
	audit.ConsumerKind = strings.TrimSpace(consumer.ConsumerKind)
	audit.ConsumerID = strings.TrimSpace(consumer.ConsumerID)
	audit.Purpose = strings.TrimSpace(consumer.Purpose)
	if err := s.store.AppendSecretResolveAudit(ctx, item, withRetention(audit, s.auditRetention)); err != nil {
		clear(plain)
		return nil, err
	}
	return plain, nil
}

func (s *Service) open(item store.SecretRecord) ([]byte, error) {
	envelope := Envelope{Algorithm: item.Envelope.Algorithm, KeyID: item.Envelope.KeyID, Nonce: item.Envelope.Nonce, Ciphertext: item.Envelope.Ciphertext}
	return s.protector.Open(envelope, associatedData(item.ID, item.Scope, item.ScopeID, item.Revision))
}

func (s *Service) validateValue(value []byte) error {
	if len(value) == 0 {
		return errors.New("secret value must not be empty")
	}
	if len(value) > s.maxValueBytes {
		return fmt.Errorf("secret value exceeds %d bytes", s.maxValueBytes)
	}
	return nil
}

func associatedData(id, scope, scopeID string, revision uint64) []byte {
	return []byte(fmt.Sprintf("nelvi-secret-v1|%s|%s|%s|%d", strings.TrimSpace(id), strings.ToLower(strings.TrimSpace(scope)), strings.TrimSpace(scopeID), revision))
}

func toStoreEnvelope(value Envelope) store.SecretEnvelope {
	return store.SecretEnvelope{Algorithm: value.Algorithm, KeyID: value.KeyID, Nonce: value.Nonce, Ciphertext: value.Ciphertext}
}
func withRetention(value store.SecretAuditContext, retention int) store.SecretAuditContext {
	value.Retention = retention
	return value
}
func newSecretID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "sec-" + hex.EncodeToString(buf), nil
}
