package store

import "context"

import (
	"strings"
	"time"
)

type NetworkAuditEntry struct {
	ID             string    `json:"id"`
	OrganizationID string    `json:"organizationId,omitempty"`
	Time           time.Time `json:"time"`
	Outcome        string    `json:"outcome"`
	ErrorCode      string    `json:"errorCode,omitempty"`
	UserID         string    `json:"userId,omitempty"`
	Username       string    `json:"username,omitempty"`
	RequestID      string    `json:"requestId,omitempty"`
	ClientKind     string    `json:"clientKind,omitempty"`
	ClientName     string    `json:"clientName,omitempty"`
	ConsumerKind   string    `json:"consumerKind"`
	ConsumerID     string    `json:"consumerId"`
	BundleID       string    `json:"bundleId,omitempty"`
	Method         string    `json:"method"`
	Scheme         string    `json:"scheme,omitempty"`
	Host           string    `json:"host,omitempty"`
	Port           int       `json:"port,omitempty"`
	Path           string    `json:"path,omitempty"`
	StatusCode     int       `json:"statusCode,omitempty"`
	DurationMs     int64     `json:"durationMs,omitempty"`
	ResponseBytes  int       `json:"responseBytes,omitempty"`
	SecretCount    int       `json:"secretCount,omitempty"`
}

type NetworkAuditContext struct {
	OrganizationID string
	UserID         string
	Username       string
	RequestID      string
	ClientKind     string
	ClientName     string
	ConsumerKind   string
	ConsumerID     string
	BundleID       string
	Retention      int
}

func (s *Store) AppendNetworkAudit(parent context.Context, entry NetworkAuditEntry, auditCtx NetworkAuditContext) error {
	if lockErr := s.mu.AcquireWrite(parent); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	before := cloneState(s.data)
	entry.ID = "na-" + randomID()
	entry.OrganizationID = strings.TrimSpace(auditCtx.OrganizationID)
	entry.Time = time.Now().UTC()
	entry.UserID = auditCtx.UserID
	entry.Username = auditCtx.Username
	entry.RequestID = auditCtx.RequestID
	entry.ClientKind = auditCtx.ClientKind
	entry.ClientName = auditCtx.ClientName
	entry.ConsumerKind = strings.TrimSpace(auditCtx.ConsumerKind)
	entry.ConsumerID = strings.TrimSpace(auditCtx.ConsumerID)
	entry.BundleID = strings.TrimSpace(auditCtx.BundleID)
	s.data.NetworkAudit = append(s.data.NetworkAudit, entry)
	retention := auditCtx.Retention
	if retention <= 0 {
		retention = 10000
	}
	if len(s.data.NetworkAudit) > retention {
		s.data.NetworkAudit = append([]NetworkAuditEntry(nil), s.data.NetworkAudit[len(s.data.NetworkAudit)-retention:]...)
	}
	if err := s.enqueueOutboxScopedLocked(entry.OrganizationID, "nelvi.network.audit.created", entry); err != nil {
		s.data = before
		return err
	}
	return s.persistMutationLocked(before)
}

func (s *Store) ListNetworkAudit(ctx context.Context, limit int) ([]NetworkAuditEntry, error) {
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
	start := len(s.data.NetworkAudit) - limit
	if start < 0 {
		start = 0
	}
	result := make([]NetworkAuditEntry, 0, len(s.data.NetworkAudit)-start)
	for i := len(s.data.NetworkAudit) - 1; i >= start; i-- {
		result = append(result, s.data.NetworkAudit[i])
	}
	return result, nil
}
func (s *Store) ListNetworkAuditForOrganization(ctx context.Context, organizationID string, limit int) ([]NetworkAuditEntry, error) {
	organizationID = strings.TrimSpace(organizationID)
	items, err := s.ListNetworkAudit(ctx, 1000)
	if err != nil {
		return nil, err
	}
	out := make([]NetworkAuditEntry, 0, len(items))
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
func (s *Store) NetworkAuditCountForOrganization(ctx context.Context, organizationID string) (int, error) {
	organizationID = strings.TrimSpace(organizationID)
	if err := s.mu.AcquireRead(ctx); err != nil {
		return 0, err
	}
	defer s.mu.RUnlock()
	n := 0
	for _, item := range s.data.NetworkAudit {
		if organizationID == "" || item.OrganizationID == organizationID {
			n++
		}
	}
	return n, nil
}
func (s *Store) NetworkAuditCount(ctx context.Context) (int, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return 0, err
	}
	defer s.mu.RUnlock()
	return len(s.data.NetworkAudit), nil
}
