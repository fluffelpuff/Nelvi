package store

import "context"

import (
	"encoding/json"
	"strings"
	"time"
)

type BundleAuditContext struct {
	OrganizationID string
	UserID         string
	Username       string
	Retention      int
}

type BundleAuditEntry struct {
	ID             string          `json:"id"`
	OrganizationID string          `json:"organizationId,omitempty"`
	Time           time.Time       `json:"time"`
	Action         string          `json:"action"`
	UserID         string          `json:"userId"`
	Username       string          `json:"username"`
	Details        json.RawMessage `json:"details,omitempty"`
}

func (s *Store) AppendBundleAudit(ctx context.Context, action string, details any, auditCtx BundleAuditContext) error {
	action = strings.TrimSpace(action)
	if action == "" {
		return nil
	}
	var raw json.RawMessage
	if details != nil {
		encoded, err := json.Marshal(details)
		if err != nil {
			return err
		}
		raw = encoded
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	before := cloneState(s.data)
	s.data.BundleAudit = append(s.data.BundleAudit, BundleAuditEntry{
		ID:             "bundle-audit-" + randomID(),
		OrganizationID: strings.TrimSpace(auditCtx.OrganizationID),
		Time:           time.Now().UTC(),
		Action:         action,
		UserID:         strings.TrimSpace(auditCtx.UserID),
		Username:       strings.TrimSpace(auditCtx.Username),
		Details:        append(json.RawMessage(nil), raw...),
	})
	retention := auditCtx.Retention
	if retention <= 0 {
		retention = 10000
	}
	if len(s.data.BundleAudit) > retention {
		s.data.BundleAudit = append([]BundleAuditEntry(nil), s.data.BundleAudit[len(s.data.BundleAudit)-retention:]...)
	}
	return s.persistMutationLocked(before)
}

func (s *Store) ListBundleAudit(ctx context.Context, limit int) ([]BundleAuditEntry, error) {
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
	start := len(s.data.BundleAudit) - limit
	if start < 0 {
		start = 0
	}
	result := make([]BundleAuditEntry, 0, len(s.data.BundleAudit)-start)
	for i := len(s.data.BundleAudit) - 1; i >= start; i-- {
		item := s.data.BundleAudit[i]
		item.Details = append(json.RawMessage(nil), item.Details...)
		result = append(result, item)
	}
	return result, nil
}

func (s *Store) ListBundleAuditForOrganization(ctx context.Context, organizationID string, limit int) ([]BundleAuditEntry, error) {
	organizationID = strings.TrimSpace(organizationID)
	items, err := s.ListBundleAudit(ctx, 1000)
	if err != nil {
		return nil, err
	}
	out := make([]BundleAuditEntry, 0, len(items))
	for _, item := range items {
		if organizationID == "" || item.OrganizationID == organizationID {
			out = append(out, item)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}
func (s *Store) BundleAuditCountForOrganization(ctx context.Context, organizationID string) (int, error) {
	organizationID = strings.TrimSpace(organizationID)
	if err := s.mu.AcquireRead(ctx); err != nil {
		return 0, err
	}
	defer s.mu.RUnlock()
	n := 0
	for _, item := range s.data.BundleAudit {
		if organizationID == "" || item.OrganizationID == organizationID {
			n++
		}
	}
	return n, nil
}
func (s *Store) BundleAuditCount(ctx context.Context) (int, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return 0, err
	}
	defer s.mu.RUnlock()
	return len(s.data.BundleAudit), nil
}
