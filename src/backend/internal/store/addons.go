package store

import (
	"context"
	"strings"
	"time"
)

type AddonAuditEntry struct {
	ID             string    `json:"id"`
	OrganizationID string    `json:"organizationId,omitempty"`
	Time           time.Time `json:"time"`
	UserID         string    `json:"userId,omitempty"`
	Username       string    `json:"username,omitempty"`
	RequestID      string    `json:"requestId,omitempty"`
	CommandID      string    `json:"commandId"`
	AddonID        string    `json:"addonId"`
	BundleID       string    `json:"bundleId"`
	Outcome        string    `json:"outcome"`
	DurationMs     int64     `json:"durationMs"`
	ErrorCode      string    `json:"errorCode,omitempty"`
}

type AddonAuditContext struct {
	OrganizationID string
	UserID         string
	Username       string
	RequestID      string
	CommandID      string
	AddonID        string
	BundleID       string
	Retention      int
}

func (s *Store) AppendAddonAudit(parent context.Context, outcome string, durationMs int64, errorCode string, ctx AddonAuditContext) error {
	if lockErr := s.mu.AcquireWrite(parent); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	before := cloneState(s.data)
	entry := AddonAuditEntry{
		ID: "addon-audit-" + randomID(), OrganizationID: strings.TrimSpace(ctx.OrganizationID), Time: time.Now().UTC(), UserID: strings.TrimSpace(ctx.UserID), Username: strings.TrimSpace(ctx.Username), RequestID: strings.TrimSpace(ctx.RequestID),
		CommandID: strings.TrimSpace(ctx.CommandID), AddonID: strings.TrimSpace(ctx.AddonID), BundleID: strings.TrimSpace(ctx.BundleID), Outcome: strings.TrimSpace(outcome), DurationMs: durationMs, ErrorCode: strings.TrimSpace(errorCode),
	}
	s.data.AddonAudit = append(s.data.AddonAudit, entry)
	retention := ctx.Retention
	if retention <= 0 {
		retention = 10000
	}
	if len(s.data.AddonAudit) > retention {
		s.data.AddonAudit = append([]AddonAuditEntry(nil), s.data.AddonAudit[len(s.data.AddonAudit)-retention:]...)
	}
	if err := s.enqueueOutboxScopedLocked(entry.OrganizationID, "nelvi.addon.audit.created", entry); err != nil {
		s.data = before
		return err
	}
	return s.persistMutationLocked(before)
}

func (s *Store) ListAddonAudit(ctx context.Context, limit int) ([]AddonAuditEntry, error) {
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
	start := len(s.data.AddonAudit) - limit
	if start < 0 {
		start = 0
	}
	result := make([]AddonAuditEntry, 0, len(s.data.AddonAudit)-start)
	for i := len(s.data.AddonAudit) - 1; i >= start; i-- {
		result = append(result, s.data.AddonAudit[i])
	}
	return result, nil
}
func (s *Store) ListAddonAuditForOrganization(ctx context.Context, organizationID string, limit int) ([]AddonAuditEntry, error) {
	organizationID = strings.TrimSpace(organizationID)
	items, err := s.ListAddonAudit(ctx, 1000)
	if err != nil {
		return nil, err
	}
	out := make([]AddonAuditEntry, 0, len(items))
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
func (s *Store) AddonAuditCountForOrganization(ctx context.Context, organizationID string) (int, error) {
	organizationID = strings.TrimSpace(organizationID)
	if err := s.mu.AcquireRead(ctx); err != nil {
		return 0, err
	}
	defer s.mu.RUnlock()
	n := 0
	for _, item := range s.data.AddonAudit {
		if organizationID == "" || item.OrganizationID == organizationID {
			n++
		}
	}
	return n, nil
}
func (s *Store) AddonAuditCount(ctx context.Context) (int, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return 0, err
	}
	defer s.mu.RUnlock()
	return len(s.data.AddonAudit), nil
}

// IdempotencyReplay exposes the existing idempotency contract for runtimes that
// must avoid external side effects before entering the final state commit.
func (s *Store) IdempotencyReplay(ctx context.Context, meta MutationMeta) ([]byte, bool, error) {
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return nil, false, lockErr
	}
	defer s.mu.RUnlock()
	raw, replay, err := s.idempotencyReplayLocked(meta)
	return append([]byte(nil), raw...), replay, err
}
