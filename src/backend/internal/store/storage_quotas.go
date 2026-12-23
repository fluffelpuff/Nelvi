package store

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"
)

// A zero limit removes the explicit override. Quotas are per organization
// subtree or per owning user; shared files are charged to their owner once.
type StorageQuota struct {
	Kind       string `json:"kind"` // organization or user
	ID         string `json:"id"`
	LimitBytes int64  `json:"limitBytes"`
}

type FileReservation struct {
	ID              string    `json:"id"`
	OrganizationID  string    `json:"organizationId"`
	OwnerID         string    `json:"ownerId"`
	Path            string    `json:"path"`
	Scope           string    `json:"scope"`
	BundleID        string    `json:"bundleId,omitempty"`
	AddonID         string    `json:"addonId,omitempty"`
	Size            int64     `json:"size"`
	ReservedBytes   int64     `json:"reservedBytes"`
	Overwrite       bool      `json:"overwrite"`
	ReplaceFileID   string    `json:"replaceFileId,omitempty"`
	DelegationID    string    `json:"delegationId,omitempty"`
	ExpectedVersion int       `json:"expectedVersion,omitempty"`
	ShareWriterID   string    `json:"shareWriterId,omitempty"`
	ExpiresAt       time.Time `json:"expiresAt"`
}

var ErrStorageQuota = errors.New("storage quota exceeded")
var ErrFileReservation = errors.New("file upload reservation invalid, expired or superseded")
var ErrStorageQuotaInvalid = errors.New("invalid storage quota")

func (s *Store) StorageQuota(ctx context.Context, kind, id string) (int64, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return 0, err
	}
	defer s.mu.RUnlock()
	return s.storageQuotaLocked(kind, id), nil
}
func (s *Store) storageQuotaLocked(kind, id string) int64 {
	for _, q := range s.data.StorageQuotas {
		if q.Kind == kind && q.ID == id {
			return q.LimitBytes
		}
	}
	return 0
}

// SetStorageQuota persists an override with the same coordination and rollback
// as the existing organization state. Caller must enforce actor authorization.
func (s *Store) SetStorageQuota(ctx context.Context, kind, id string, limit int64) error {
	kind, id = strings.TrimSpace(kind), strings.TrimSpace(id)
	if (kind != "user" && kind != "organization") || id == "" || limit < 0 || limit > math.MaxInt64/2 {
		return ErrStorageQuotaInvalid
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	if kind == "organization" {
		exists := false
		for _, o := range s.data.Organizations {
			if o.ID == id && o.Enabled {
				exists = true
				break
			}
		}
		if !exists {
			return ErrStorageQuotaInvalid
		}
		if limit > 0 {
			for _, p := range s.data.Organizations {
				if p.ID == id || !s.organizationInSubtreeLocked(id, p.ID) {
					continue
				}
				if ceiling := s.storageQuotaLocked("organization", p.ID); ceiling > 0 && limit > ceiling {
					return ErrStorageQuota
				}
			}
			for _, q := range s.data.StorageQuotas {
				if q.Kind == "organization" && q.ID != id && s.organizationInSubtreeLocked(q.ID, id) && q.LimitBytes > limit {
					return ErrStorageQuota
				}
			}
		}
	} else {
		found := false
		for _, u := range s.data.Users {
			if u.ID == id && u.Enabled {
				found = true
				break
			}
		}
		if !found {
			return ErrStorageQuotaInvalid
		}
		if limit > 0 {
			for _, a := range s.data.OrganizationAssignments {
				if a.UserID == id && a.Enabled {
					for _, p := range s.data.Organizations {
						if s.organizationInSubtreeLocked(a.OrganizationID, p.ID) {
							if ceiling := s.storageQuotaLocked("organization", p.ID); ceiling > 0 && limit > ceiling {
								return ErrStorageQuota
							}
						}
					}
				}
			}
		}
	}
	before := cloneState(s.data)
	updated := false
	kept := make([]StorageQuota, 0, len(s.data.StorageQuotas)+1)
	for _, q := range s.data.StorageQuotas {
		if q.Kind == kind && q.ID == id {
			updated = true
			if limit > 0 {
				q.LimitBytes = limit
				kept = append(kept, q)
			}
		} else {
			kept = append(kept, q)
		}
	}
	if !updated && limit > 0 {
		kept = append(kept, StorageQuota{Kind: kind, ID: id, LimitBytes: limit})
	}
	s.data.StorageQuotas = kept
	return s.persistMutationLocked(before)
}

// QuotaUsage is a logical byte total, including retained versions, not the
// physical deduplicated blob-store size. Recycle-bin copies (if introduced)
// must remain represented as FileRecords to be charged.
func fileLogicalBytes(f FileRecord) int64 {
	if f.Kind != FileKindFile {
		return 0
	}
	total := f.Size
	for _, v := range f.Versions {
		total += v.Size
	}
	return total
}
func quotaUserFile(f FileRecord) bool {
	return f.BundleID == "" && f.AddonID == "" && f.Scope != FileScopeSystem
}
func (s *Store) storageUsageLocked(kind, id string) int64 {
	var total int64
	for _, f := range s.data.Files {
		if kind == "user" && (f.OwnerID != id || !quotaUserFile(f)) {
			continue
		}
		if kind == "organization" && !s.organizationInSubtreeLocked(f.OrganizationID, id) {
			continue
		}
		total += fileLogicalBytes(f)
	}
	return total
}
func (s *Store) StorageUsage(ctx context.Context, kind, id string) (int64, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return 0, err
	}
	defer s.mu.RUnlock()
	return s.storageUsageLocked(kind, id), nil
}
func (s *Store) StorageQuotas(ctx context.Context) ([]StorageQuota, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	return append([]StorageQuota(nil), s.data.StorageQuotas...), nil
}

func (s *Store) pruneFileReservationsLocked(now time.Time) {
	kept := s.data.FileReservations[:0]
	for _, r := range s.data.FileReservations {
		if r.ExpiresAt.After(now) {
			kept = append(kept, r)
		}
	}
	s.data.FileReservations = kept
}
func (s *Store) reservedUsageLocked(kind, id, except string) int64 {
	var total int64
	for _, r := range s.data.FileReservations {
		if r.ID == except || !r.ExpiresAt.After(time.Now().UTC()) {
			continue
		}
		switch kind {
		case "user":
			if r.OwnerID == id && r.BundleID == "" && r.AddonID == "" && r.Scope != FileScopeSystem {
				total += r.ReservedBytes
			}
		case "organization":
			if s.organizationInSubtreeLocked(r.OrganizationID, id) {
				total += r.ReservedBytes
			}
		case "bundle":
			if r.BundleID == id {
				total += r.ReservedBytes
			}
		case "addon":
			if r.AddonID == id {
				total += r.ReservedBytes
			}
		}
	}
	return total
}
func (s *Store) fileByPathLocked(p string) (FileRecord, bool) {
	for _, f := range s.data.Files {
		if f.Path == p {
			return f, true
		}
	}
	return FileRecord{}, false
}
func uploadDelta(existing FileRecord, exists bool, size int64, maxVersions int) int64 {
	if !exists {
		return size
	}
	// Old current remains as a retained version, until version eviction occurs.
	delta := size
	versions := append([]FileVersion(nil), existing.Versions...)
	if existing.BlobKey != "" {
		versions = append(versions, FileVersion{Size: existing.Size})
	} else {
		delta -= existing.Size
	}
	for _, v := range versions[:fileVersionRetentionCut(len(versions), maxVersions)] {
		delta -= v.Size
	}
	return delta
}
func (s *Store) quotaPermitsLocked(orgID, ownerID, scope, bundleID, addonID string, delta int64, except string, defaultUser, defaultBundle int64) bool {
	if delta <= 0 {
		return true // Non-growing mutations cannot worsen an exceeded quota.
	}
	if bundleID != "" || addonID != "" {
		kind, id := "bundle", bundleID
		if addonID != "" {
			kind, id = "addon", addonID
		}
		var usage int64
		for _, f := range s.data.Files {
			if kind == "bundle" && f.BundleID == id || kind == "addon" && f.AddonID == id {
				usage += fileLogicalBytes(f)
			}
		}
		if defaultBundle > 0 && usage+s.reservedUsageLocked(kind, id, except)+delta > defaultBundle {
			return false
		}
	} else if scope != FileScopeSystem {
		limit := s.storageQuotaLocked("user", ownerID)
		if limit == 0 {
			limit = defaultUser
		}
		if limit > 0 && s.storageUsageLocked("user", ownerID)+s.reservedUsageLocked("user", ownerID, except)+delta > limit {
			return false
		}
	}
	for _, o := range s.data.Organizations {
		if !s.organizationInSubtreeLocked(orgID, o.ID) {
			continue
		}
		limit := s.storageQuotaLocked("organization", o.ID)
		if limit > 0 && s.storageUsageLocked("organization", o.ID)+s.reservedUsageLocked("organization", o.ID, except)+delta > limit {
			return false
		}
	}
	return true
}

// ReserveFileUpload is durable and coordinated across server replicas. A
// failed/abandoned ticket expires; no bytes are held indefinitely.
func (s *Store) ReserveFileUpload(ctx context.Context, input FileCreateInput, overwrite bool, replaceFileID string, maxVersions int, expires time.Time, defaultUser, defaultBundle int64, guards ...FileUploadGuard) (string, error) {
	if input.Size < 0 || input.Size > math.MaxInt64/2 || !expires.After(time.Now().UTC()) {
		return "", ErrFileReservation
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return "", lockErr
	}
	defer s.mu.Unlock()
	before := cloneState(s.data)
	s.pruneFileReservationsLocked(time.Now().UTC())
	existing, exists := s.fileByPathLocked(input.Path)
	if exists && (!overwrite || existing.Kind != FileKindFile || existing.ID != replaceFileID) {
		s.data = before
		return "", ErrFileExists
	}
	if !exists && replaceFileID != "" {
		s.data = before
		return "", ErrFileReservation
	}
	guard := FileUploadGuard{}
	if len(guards) > 0 {
		guard = guards[0]
	}
	if guard.DelegationID != "" {
		if !exists || guard.ExpectedVersion < 1 || existing.Version != guard.ExpectedVersion ||
			existing.ID != replaceFileID || existing.OrganizationID != input.OrganizationID ||
			existing.Path != input.Path || existing.OwnerID != input.OwnerID ||
			!overwrite {
			s.data = before
			return "", ErrFileVersionConflict
		}
		if _, ok := s.fileDelegationLocked(guard.DelegationID, existing.ID, existing.OrganizationID, "", "write"); !ok {
			s.data = before
			return "", ErrFileDelegation
		}
	}
	if guard.ShareWriterID != "" {
		if !exists || guard.ExpectedVersion < 1 || existing.Version != guard.ExpectedVersion ||
			existing.ID != replaceFileID || existing.OwnerID != input.OwnerID ||
			!s.fileSharedWriterLocked(guard.ShareWriterID, existing) {
			s.data = before
			return "", ErrFileVersionConflict
		}
	}
	owner := input.OwnerID
	if exists {
		if existing.OrganizationID != input.OrganizationID {
			s.data = before
			return "", ErrFileReservation
		}
		owner = existing.OwnerID
	}
	delta := uploadDelta(existing, exists, input.Size, maxVersions)
	if !s.quotaPermitsLocked(input.OrganizationID, owner, input.Scope, input.BundleID, input.AddonID, delta, "", defaultUser, defaultBundle) {
		s.data = before
		return "", ErrStorageQuota
	}
	id := "reserve-" + randomID()
	s.data.FileReservations = append(s.data.FileReservations, FileReservation{ID: id, OrganizationID: input.OrganizationID, OwnerID: owner, Path: input.Path, Scope: input.Scope, BundleID: input.BundleID, AddonID: input.AddonID, Size: input.Size, ReservedBytes: max(0, delta), Overwrite: overwrite, ReplaceFileID: replaceFileID, DelegationID: guard.DelegationID, ExpectedVersion: guard.ExpectedVersion, ShareWriterID: guard.ShareWriterID, ExpiresAt: expires})
	if err := s.persistMutationLocked(before); err != nil {
		return "", err
	}
	return id, nil
}
func (s *Store) ReleaseFileReservation(ctx context.Context, id string) error {
	if id == "" {
		return nil
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	before := cloneState(s.data)
	kept := s.data.FileReservations[:0]
	for _, r := range s.data.FileReservations {
		if r.ID != id {
			kept = append(kept, r)
		}
	}
	if len(kept) != len(before.FileReservations) {
		s.data.FileReservations = kept
		return s.persistMutationLocked(before)
	}
	return nil
}

// CommitReservedFile atomically validates the final size, existing path,
// dynamic limits and persisted file metadata while holding the store write lock.
func (s *Store) CommitReservedFile(ctx context.Context, id string, input FileCreateInput, maxVersions int, defaultUser, defaultBundle int64) (FileRecord, []string, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return FileRecord{}, nil, lockErr
	}
	defer s.mu.Unlock()
	before := cloneState(s.data)
	var r FileReservation
	found := false
	for _, v := range s.data.FileReservations {
		if v.ID == id {
			r = v
			found = true
			break
		}
	}
	if !found || !r.ExpiresAt.After(time.Now().UTC()) || input.Size != r.Size || input.Path != r.Path || input.OrganizationID != r.OrganizationID || input.BundleID != r.BundleID || input.AddonID != r.AddonID || input.Scope != r.Scope || (r.OwnerID != input.OwnerID && r.ReplaceFileID == "") {
		return FileRecord{}, nil, ErrFileReservation
	}
	existing, exists := s.fileByPathLocked(r.Path)
	if exists && (existing.ID != r.ReplaceFileID || !r.Overwrite || existing.Kind != FileKindFile || existing.OwnerID != r.OwnerID) {
		return FileRecord{}, nil, ErrFileReservation
	}
	if !exists && r.ReplaceFileID != "" {
		return FileRecord{}, nil, ErrFileReservation
	}
	if r.DelegationID != "" {
		if !exists || r.ExpectedVersion < 1 || existing.Version != r.ExpectedVersion || existing.ID != r.ReplaceFileID {
			return FileRecord{}, nil, ErrFileVersionConflict
		}
		if _, ok := s.fileDelegationLocked(r.DelegationID, existing.ID, existing.OrganizationID, "", "write"); !ok {
			return FileRecord{}, nil, ErrFileDelegation
		}
	}
	if r.ShareWriterID != "" {
		if !exists || r.ExpectedVersion < 1 || existing.Version != r.ExpectedVersion ||
			existing.ID != r.ReplaceFileID || !s.fileSharedWriterLocked(r.ShareWriterID, existing) {
			return FileRecord{}, nil, ErrFileVersionConflict
		}
	}
	delta := uploadDelta(existing, exists, input.Size, maxVersions)
	if !s.quotaPermitsLocked(r.OrganizationID, r.OwnerID, r.Scope, r.BundleID, r.AddonID, delta, id, defaultUser, defaultBundle) {
		return FileRecord{}, nil, ErrStorageQuota
	}
	kept := make([]FileReservation, 0, len(s.data.FileReservations)-1)
	for _, other := range s.data.FileReservations {
		if other.ID != id {
			kept = append(kept, other)
		}
	}
	s.data.FileReservations = kept
	file, evicted, err := s.upsertFileContentLocked(input, r.Overwrite, maxVersions)
	if err != nil {
		s.data = before
		return FileRecord{}, nil, err
	}
	return file, evicted, nil
}

// QuotaAncestors is the canonical organization path for presenting limits.
func (s *Store) QuotaAncestors(ctx context.Context, orgID string) ([]Organization, error) {
	return s.OrganizationPath(ctx, orgID)
}
