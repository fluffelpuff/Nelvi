package store

import (
	"context"
	"errors"
	"strings"
	"time"
)

// FileDelegation is an ephemeral, revocable capability on precisely one existing
// file. It is stored in the canonical File Store so Core and the separate File
// Service data plane observe the same revocation without a new ticket backend.
// The opaque ID is disclosed only to the authorized SystemSurface and its NService.
type FileDelegation struct {
	ID             string    `json:"id"`
	SurfaceRouteID string    `json:"surfaceRouteId"`
	FileID         string    `json:"fileId"`
	OrganizationID string    `json:"organizationId"`
	UserID         string    `json:"userId"`
	InstanceID     string    `json:"instanceId"`
	Mode           string    `json:"mode"`
	ExpiresAt      time.Time `json:"expiresAt"`
}

type FileUploadGuard struct {
	DelegationID    string
	ExpectedVersion int
	ShareWriterID   string
}

var ErrFileDelegation = errors.New("file delegation invalid, expired or revoked")
var ErrFileVersionConflict = errors.New("file version changed since upload was authorized")

func (s *Store) fileDelegationLocked(id, fileID, organizationID, instanceID, mode string) (FileDelegation, bool) {
	if id == "" {
		return FileDelegation{}, false
	}
	for _, grant := range s.data.FileDelegations {
		if grant.ID != id || grant.FileID != fileID || grant.OrganizationID != organizationID ||
			(instanceID != "" && grant.InstanceID != instanceID) || !grant.ExpiresAt.After(time.Now().UTC()) ||
			(mode == "write" && grant.Mode != "write") {
			continue
		}
		for _, file := range s.data.Files {
			if file.ID == fileID && file.Kind == FileKindFile && file.OrganizationID == organizationID &&
				(file.Scope == FileScopeUser || file.Scope == FileScopeShared) {
				return grant, true
			}
		}
	}
	return FileDelegation{}, false
}

func (s *Store) ValidFileDelegation(ctx context.Context, id, fileID, organizationID, instanceID, mode string) (FileDelegation, bool, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return FileDelegation{}, false, err
	}
	defer s.mu.RUnlock()
	grant, ok := s.fileDelegationLocked(id, fileID, organizationID, instanceID, mode)
	return grant, ok, nil
}

func (s *Store) FileDelegationByID(ctx context.Context, id string) (FileDelegation, FileRecord, bool, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return FileDelegation{}, FileRecord{}, false, err
	}
	defer s.mu.RUnlock()
	for _, grant := range s.data.FileDelegations {
		if grant.ID != strings.TrimSpace(id) {
			continue
		}
		if _, ok := s.fileDelegationLocked(grant.ID, grant.FileID, grant.OrganizationID, grant.InstanceID, "read"); !ok {
			return FileDelegation{}, FileRecord{}, false, nil
		}
		for _, file := range s.data.Files {
			if file.ID == grant.FileID {
				return grant, cloneFileRecord(file), true, nil
			}
		}
	}
	return FileDelegation{}, FileRecord{}, false, nil
}

func (s *Store) GrantFileDelegation(ctx context.Context, grant FileDelegation) error {
	now := time.Now().UTC()
	if len(grant.ID) != 64 || len(grant.SurfaceRouteID) != 64 || grant.FileID == "" || grant.OrganizationID == "" || grant.UserID == "" || grant.InstanceID == "" ||
		(grant.Mode != "read" && grant.Mode != "write") || !grant.ExpiresAt.After(now) || grant.ExpiresAt.After(now.Add(2*time.Minute)) {
		return ErrFileDelegation
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	validFile := false
	for _, file := range s.data.Files {
		if file.ID == grant.FileID && file.OrganizationID == grant.OrganizationID && file.Kind == FileKindFile &&
			(file.Scope == FileScopeUser || file.Scope == FileScopeShared) {
			validFile = true
			break
		}
	}
	if !validFile {
		return ErrFileDelegation
	}
	for _, existing := range s.data.FileDelegations {
		if existing.ID == grant.ID {
			return ErrFileDelegation
		}
	}
	before := cloneState(s.data)
	kept := make([]FileDelegation, 0, len(s.data.FileDelegations)+1)
	for _, old := range s.data.FileDelegations {
		if old.ExpiresAt.After(now) {
			kept = append(kept, old)
		}
	}
	if len(kept) >= 4096 {
		return ErrFileDelegation
	}
	s.data.FileDelegations = append(kept, grant)
	return s.persistMutationLocked(before)
}

func (s *Store) revokeFileDelegations(ctx context.Context, match func(FileDelegation) bool) error {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	before := cloneState(s.data)
	kept := make([]FileDelegation, 0, len(s.data.FileDelegations))
	for _, grant := range s.data.FileDelegations {
		if !match(grant) {
			kept = append(kept, grant)
		}
	}
	if len(kept) == len(s.data.FileDelegations) {
		return nil
	}
	s.data.FileDelegations = kept
	return s.persistMutationLocked(before)
}
func (s *Store) RevokeFileDelegation(ctx context.Context, id string) error {
	if id != "" {
		return s.revokeFileDelegations(ctx, func(g FileDelegation) bool { return g.ID == id })
	}
	return nil
}
func (s *Store) RevokeFileDelegationsForRoute(ctx context.Context, routeID string) error {
	if routeID != "" {
		return s.revokeFileDelegations(ctx, func(g FileDelegation) bool { return g.SurfaceRouteID == routeID })
	}
	return nil
}
func (s *Store) RevokeFileDelegationsForFile(ctx context.Context, fileID string) error {
	if fileID != "" {
		return s.revokeFileDelegations(ctx, func(g FileDelegation) bool { return g.FileID == fileID })
	}
	return nil
}

// A Core restart loses its ephemeral surface sessions, so their persisted
// delegated capabilities must be dropped at startup (not by File Service).
func (s *Store) RevokeAllFileDelegations(ctx context.Context) error {
	return s.revokeFileDelegations(ctx, func(FileDelegation) bool { return true })
}
