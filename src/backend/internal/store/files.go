package store

import (
	"context"
	"errors"
	"fmt"
	"nelvi/internal/lockservice"
	"nelvi/internal/statebackend"
	"path"
	"sort"
	"strings"
	"time"
)

const (
	FileKindFile   = "file"
	FileKindFolder = "folder"

	FileScopeSystem = "system"
	FileScopeUser   = "user"
	FileScopeBundle = "bundle"
	FileScopeAddon  = "addon"
	FileScopeShared = "shared"
	FileScopeTemp   = "temp"
)

type FileGrant struct {
	PrincipalType string   `json:"principalType"`
	PrincipalID   string   `json:"principalId"`
	Permissions   []string `json:"permissions"`
}

type FileVersion struct {
	Version   int       `json:"version"`
	SHA256    string    `json:"sha256"`
	BlobKey   string    `json:"blobKey"`
	MIME      string    `json:"mime"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"createdAt"`
}

// fileVersionRetentionCut is shared by version mutation and quota estimation.
// Non-positive maxVersions retains the complete history.
func fileVersionRetentionCut(versionCount, maxVersions int) int {
	if maxVersions <= 0 {
		return 0
	}
	return max(0, versionCount-(maxVersions-1))
}

type FileRecord struct {
	ID             string        `json:"id"`
	OrganizationID string        `json:"organizationId,omitempty"`
	Kind           string        `json:"kind"`
	Name           string        `json:"name"`
	Path           string        `json:"path"`
	ParentPath     string        `json:"parentPath"`
	Scope          string        `json:"scope"`
	OwnerID        string        `json:"ownerId,omitempty"`
	OwnerUsername  string        `json:"ownerUsername,omitempty"`
	BundleID       string        `json:"bundleId,omitempty"`
	AddonID        string        `json:"addonId,omitempty"`
	MIME           string        `json:"mime,omitempty"`
	Size           int64         `json:"size,omitempty"`
	SHA256         string        `json:"sha256,omitempty"`
	BlobKey        string        `json:"blobKey,omitempty"`
	Version        int           `json:"version"`
	Versions       []FileVersion `json:"versions,omitempty"`
	Grants         []FileGrant   `json:"grants,omitempty"`
	Temporary      bool          `json:"temporary,omitempty"`
	ExpiresAt      *time.Time    `json:"expiresAt,omitempty"`
	CreatedAt      time.Time     `json:"createdAt"`
	UpdatedAt      time.Time     `json:"updatedAt"`
}

type FileCreateInput struct {
	OrganizationID string
	Kind           string
	Name           string
	Path           string
	ParentPath     string
	Scope          string
	OwnerID        string
	OwnerUsername  string
	BundleID       string
	AddonID        string
	MIME           string
	Size           int64
	SHA256         string
	BlobKey        string
	Temporary      bool
	ExpiresAt      *time.Time
}

var ErrFileNotFound = errors.New("file not found")
var ErrFileExists = errors.New("file path already exists")
var ErrFileInvalid = errors.New("invalid file metadata")

func (s *Store) CreateFolder(ctx context.Context, input FileCreateInput) (FileRecord, error) {
	input.Kind = FileKindFolder
	input.MIME, input.SHA256, input.BlobKey = "", "", ""
	input.Size = 0
	return s.createFileRecord(ctx, input)
}

func (s *Store) CreateFile(ctx context.Context, input FileCreateInput) (FileRecord, error) {
	input.Kind = FileKindFile
	return s.createFileRecord(ctx, input)
}

func (s *Store) createFileRecord(ctx context.Context, input FileCreateInput) (FileRecord, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return FileRecord{}, lockErr
	}
	defer s.mu.Unlock()
	input.Path = normalizeStoredFilePath(input.Path)
	input.ParentPath = normalizeStoredFilePath(input.ParentPath)
	input.Name = strings.TrimSpace(input.Name)
	if input.Path == "" || input.Path == "/" || input.Name == "" || path.Base(input.Path) != input.Name {
		return FileRecord{}, ErrFileInvalid
	}
	if input.Kind != FileKindFile && input.Kind != FileKindFolder {
		return FileRecord{}, ErrFileInvalid
	}
	for _, item := range s.data.Files {
		if item.Path == input.Path {
			return FileRecord{}, ErrFileExists
		}
	}
	if input.ParentPath != "/" && !s.folderExistsLocked(input.ParentPath) {
		return FileRecord{}, errors.New("parent folder does not exist")
	}
	nowValue := time.Now().UTC()
	idPrefix := "file-"
	if input.Kind == FileKindFolder {
		idPrefix = "dir-"
	}
	item := FileRecord{
		OrganizationID: strings.TrimSpace(input.OrganizationID),
		ID:             idPrefix + randomID(), Kind: input.Kind, Name: input.Name, Path: input.Path, ParentPath: input.ParentPath,
		Scope: input.Scope, OwnerID: strings.TrimSpace(input.OwnerID), OwnerUsername: strings.TrimSpace(input.OwnerUsername),
		BundleID: strings.TrimSpace(input.BundleID), AddonID: strings.TrimSpace(input.AddonID), MIME: strings.TrimSpace(input.MIME),
		Size: input.Size, SHA256: strings.TrimSpace(input.SHA256), BlobKey: strings.TrimSpace(input.BlobKey), Version: 1,
		Temporary: input.Temporary, ExpiresAt: input.ExpiresAt, CreatedAt: nowValue, UpdatedAt: nowValue,
	}
	before := cloneState(s.data)
	s.data.Files = append(s.data.Files, item)
	if err := s.enqueueFileChangeLocked("created", &item, nil); err != nil {
		s.data = before
		return FileRecord{}, err
	}
	if err := s.persistMutationLocked(before); err != nil {
		return FileRecord{}, err
	}
	return cloneFileRecord(item), nil
}

func (s *Store) UpsertFileContent(ctx context.Context, input FileCreateInput, overwrite bool, maxVersions int) (FileRecord, []string, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return FileRecord{}, nil, lockErr
	}
	defer s.mu.Unlock()
	return s.upsertFileContentLocked(input, overwrite, maxVersions)
}

// upsertFileContentLocked requires the coordinated Store write lock.
func (s *Store) upsertFileContentLocked(input FileCreateInput, overwrite bool, maxVersions int) (FileRecord, []string, error) {
	input.Path = normalizeStoredFilePath(input.Path)
	input.ParentPath = normalizeStoredFilePath(input.ParentPath)
	input.Name = strings.TrimSpace(input.Name)
	if input.Path == "" || input.Path == "/" || input.Name == "" || path.Base(input.Path) != input.Name || strings.TrimSpace(input.BlobKey) == "" || strings.TrimSpace(input.SHA256) == "" {
		return FileRecord{}, nil, ErrFileInvalid
	}
	if input.ParentPath != "/" && !s.folderExistsLocked(input.ParentPath) {
		return FileRecord{}, nil, errors.New("parent folder does not exist")
	}
	for i := range s.data.Files {
		existing := &s.data.Files[i]
		if existing.Path != input.Path {
			continue
		}
		if existing.Kind != FileKindFile {
			return FileRecord{}, nil, ErrFileExists
		}
		if !overwrite {
			return FileRecord{}, nil, ErrFileExists
		}
		before := cloneState(s.data)
		nowValue := time.Now().UTC()
		if existing.BlobKey != "" {
			existing.Versions = append(existing.Versions, FileVersion{Version: existing.Version, SHA256: existing.SHA256, BlobKey: existing.BlobKey, MIME: existing.MIME, Size: existing.Size, CreatedAt: existing.UpdatedAt})
		}
		evicted := []string{}
		if cut := fileVersionRetentionCut(len(existing.Versions), maxVersions); cut > 0 {
			for _, old := range existing.Versions[:cut] {
				if old.BlobKey != "" {
					evicted = append(evicted, old.BlobKey)
				}
			}
			existing.Versions = append([]FileVersion(nil), existing.Versions[cut:]...)
		}
		existing.MIME, existing.Size, existing.SHA256, existing.BlobKey = strings.TrimSpace(input.MIME), input.Size, strings.TrimSpace(input.SHA256), strings.TrimSpace(input.BlobKey)
		existing.Version++
		existing.UpdatedAt = nowValue
		existing.Temporary, existing.ExpiresAt = input.Temporary, input.ExpiresAt
		if err := s.enqueueFileChangeLocked("content", existing, &before.Files[i]); err != nil {
			s.data = before
			return FileRecord{}, nil, err
		}
		if err := s.persistMutationLocked(before); err != nil {
			return FileRecord{}, nil, err
		}
		return cloneFileRecord(*existing), evicted, nil
	}
	nowValue := time.Now().UTC()
	item := FileRecord{ID: "file-" + randomID(), OrganizationID: strings.TrimSpace(input.OrganizationID), Kind: FileKindFile, Name: input.Name, Path: input.Path, ParentPath: input.ParentPath, Scope: input.Scope, OwnerID: strings.TrimSpace(input.OwnerID), OwnerUsername: strings.TrimSpace(input.OwnerUsername), BundleID: strings.TrimSpace(input.BundleID), AddonID: strings.TrimSpace(input.AddonID), MIME: strings.TrimSpace(input.MIME), Size: input.Size, SHA256: strings.TrimSpace(input.SHA256), BlobKey: strings.TrimSpace(input.BlobKey), Version: 1, Temporary: input.Temporary, ExpiresAt: input.ExpiresAt, CreatedAt: nowValue, UpdatedAt: nowValue}
	before := cloneState(s.data)
	s.data.Files = append(s.data.Files, item)
	if err := s.enqueueFileChangeLocked("created", &item, nil); err != nil {
		s.data = before
		return FileRecord{}, nil, err
	}
	if err := s.persistMutationLocked(before); err != nil {
		return FileRecord{}, nil, err
	}
	return cloneFileRecord(item), nil, nil
}

func (s *Store) FileByID(ctx context.Context, id string) (FileRecord, bool, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return FileRecord{}, false, err
	}
	defer s.mu.RUnlock()
	for _, item := range s.data.Files {
		if item.ID == strings.TrimSpace(id) {
			return cloneFileRecord(item), true, nil
		}
	}
	return FileRecord{}, false, nil
}

func (s *Store) FileByPath(ctx context.Context, filePath string) (FileRecord, bool, error) {
	filePath = normalizeStoredFilePath(filePath)
	if err := s.mu.AcquireRead(ctx); err != nil {
		return FileRecord{}, false, err
	}
	defer s.mu.RUnlock()
	for _, item := range s.data.Files {
		if item.Path == filePath {
			return cloneFileRecord(item), true, nil
		}
	}
	return FileRecord{}, false, nil
}

func (s *Store) ListFiles(ctx context.Context, parentPath string) ([]FileRecord, error) {
	parentPath = normalizeStoredFilePath(parentPath)
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	result := []FileRecord{}
	for _, item := range s.data.Files {
		if item.ParentPath == parentPath {
			result = append(result, cloneFileRecord(item))
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Kind != result[j].Kind {
			return result[i].Kind == FileKindFolder
		}
		return strings.ToLower(result[i].Name) < strings.ToLower(result[j].Name)
	})
	return result, nil
}

// ACL changes to a folder invalidate delegations to every descendant.
// Existing file shares and revisions remain in the canonical Store.
func (s *Store) revokeFileDelegationsBelowLocked(file FileRecord) {
	impacted := map[string]bool{file.ID: true}
	if file.Kind == FileKindFolder {
		prefix := file.Path + "/"
		for _, child := range s.data.Files {
			if child.OrganizationID == file.OrganizationID && child.OwnerID == file.OwnerID && child.Scope == file.Scope && strings.HasPrefix(child.Path, prefix) {
				impacted[child.ID] = true
			}
		}
	}
	kept := s.data.FileDelegations[:0]
	for _, delegation := range s.data.FileDelegations {
		if !impacted[delegation.FileID] {
			kept = append(kept, delegation)
		}
	}
	s.data.FileDelegations = kept
}

func (s *Store) SetFileGrants(ctx context.Context, id string, grants []FileGrant) (FileRecord, error) {
	normalized := normalizeFileGrants(grants)
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return FileRecord{}, lockErr
	}
	defer s.mu.Unlock()
	for i := range s.data.Files {
		if s.data.Files[i].ID != id {
			continue
		}
		before := cloneState(s.data)
		s.data.Files[i].Grants = normalized
		s.data.Files[i].UpdatedAt = time.Now().UTC()
		// ACL changes invalidate all outstanding single-file delegations,
		// including already issued transfer tickets, under the same store lock.
		s.revokeFileDelegationsBelowLocked(s.data.Files[i])
		if err := s.enqueueFileChangeLocked("permissions", &s.data.Files[i], &before.Files[i]); err != nil {
			s.data = before
			return FileRecord{}, err
		}
		if err := s.persistMutationLocked(before); err != nil {
			return FileRecord{}, err
		}
		return cloneFileRecord(s.data.Files[i]), nil
	}
	return FileRecord{}, ErrFileNotFound
}

// ChangeFileGrant updates exactly one existing ACL entry atomically; it uses
// the canonical FileRecord.Grants store rather than creating a second sharing store.
func (s *Store) ChangeFileGrant(ctx context.Context, fileID string, principalType string, principalID string, permissions []string) (FileRecord, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return FileRecord{}, lockErr
	}
	defer s.mu.Unlock()
	for i := range s.data.Files {
		file := &s.data.Files[i]
		if file.ID != fileID {
			continue
		}
		if (file.Kind != FileKindFile && file.Kind != FileKindFolder) || (file.Scope != FileScopeUser && file.Scope != FileScopeShared) {
			return FileRecord{}, ErrFileInvalid
		}
		next := make([]FileGrant, 0, len(file.Grants)+1)
		for _, existing := range file.Grants {
			if existing.PrincipalType != principalType || existing.PrincipalID != principalID {
				next = append(next, existing)
			}
		}
		if len(permissions) != 0 {
			next = append(next, FileGrant{PrincipalType: principalType, PrincipalID: principalID, Permissions: permissions})
		}
		next = normalizeFileGrants(next)
		before := cloneState(s.data)
		file.Grants = next
		file.UpdatedAt = time.Now().UTC()
		// Revoke any previously issued service delegations on ACL changes.
		s.revokeFileDelegationsBelowLocked(*file)
		if err := s.enqueueFileChangeLocked("permissions", file, &before.Files[i]); err != nil {
			s.data = before
			return FileRecord{}, err
		}
		if err := s.persistMutationLocked(before); err != nil {
			return FileRecord{}, err
		}
		return cloneFileRecord(*file), nil
	}
	return FileRecord{}, ErrFileNotFound
}

// fileSharedWriterLocked checks current direct organizational membership and
// the current ACL while the same durable store lock protects the upload commit.
func (s *Store) fileSharedWriterLocked(userID string, file FileRecord) bool {
	if userID == "" || file.OwnerID == userID || (file.Scope != FileScopeUser && file.Scope != FileScopeShared) {
		return false
	}
	enabled := false
	for _, account := range s.data.Users {
		if account.ID == userID && account.Enabled && principalKind(account) == PrincipalHuman {
			enabled = true
			break
		}
	}
	if !enabled {
		return false
	}
	groups := map[string]bool{}
	member := false
	for _, assignment := range s.data.OrganizationAssignments {
		if assignment.UserID == userID && assignment.OrganizationID == file.OrganizationID && assignment.Enabled {
			member = true
			for _, g := range EffectiveGroupIDs(s.data.Groups, assignment.GroupIDs, assignment.OrganizationID, false) {
				groups[g] = true
			}
			break
		}
	}
	if !member {
		return false
	}
	candidates := []FileRecord{file}
	cursor := file.ParentPath
	for depth := 0; depth < 128 && cursor != ""; depth++ {
		found := false
		for _, parent := range s.data.Files {
			if parent.Path != cursor {
				continue
			}
			if parent.Kind != FileKindFolder || parent.OrganizationID != file.OrganizationID || parent.OwnerID != file.OwnerID || parent.Scope != file.Scope {
				break
			}
			candidates = append(candidates, parent)
			if parent.ParentPath != cursor {
				cursor = parent.ParentPath
			} else {
				cursor = ""
			}
			found = true
			break
		}
		if !found {
			break
		}
	}
	for _, candidate := range candidates {
		for _, grant := range candidate.Grants {
			if !((grant.PrincipalType == "user" && grant.PrincipalID == userID) || (grant.PrincipalType == "group" && groups[grant.PrincipalID])) {
				continue
			}
			for _, permission := range grant.Permissions {
				if permission == "write" {
					return true
				}
			}
		}
	}
	return false
}
func (s *Store) ValidFileSharedWriter(ctx context.Context, userID, fileID, organizationID string) (bool, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return false, err
	}
	defer s.mu.RUnlock()
	for _, item := range s.data.Files {
		if item.ID == fileID && item.OrganizationID == organizationID {
			return s.fileSharedWriterLocked(userID, item), nil
		}
	}
	return false, nil
}

// ListFileShares is the virtual 'with me / by me' index. The source of truth
// remains the file ACL and no private user directory becomes browsable.
func (s *Store) ListFileShares(ctx context.Context, organizationID string) ([]FileRecord, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	result := []FileRecord{}
	for _, item := range s.data.Files {
		if item.OrganizationID != organizationID || len(item.Grants) == 0 {
			continue
		}
		if item.Scope != FileScopeShared && item.Scope != FileScopeUser {
			continue
		}
		result = append(result, cloneFileRecord(item))
	}
	sort.Slice(result, func(i, j int) bool { return strings.ToLower(result[i].Name) < strings.ToLower(result[j].Name) })
	return result, nil
}

func (s *Store) DeleteFileTree(ctx context.Context, id string) ([]FileRecord, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return nil, lockErr
	}
	defer s.mu.Unlock()
	var root FileRecord
	found := false
	for _, item := range s.data.Files {
		if item.ID == id {
			root = item
			found = true
			break
		}
	}
	if !found {
		return nil, ErrFileNotFound
	}
	prefix := root.Path + "/"
	removed := []FileRecord{}
	kept := make([]FileRecord, 0, len(s.data.Files))
	for _, item := range s.data.Files {
		if item.ID == id || strings.HasPrefix(item.Path, prefix) {
			removed = append(removed, cloneFileRecord(item))
			continue
		}
		kept = append(kept, item)
	}
	before := cloneState(s.data)
	s.data.Files = kept
	// A deleted file must never remain usable through a delegated ticket.
	removedIDs := make(map[string]bool, len(removed))
	for _, item := range removed {
		removedIDs[item.ID] = true
	}
	active := s.data.FileDelegations[:0]
	for _, grant := range s.data.FileDelegations {
		if !removedIDs[grant.FileID] {
			active = append(active, grant)
		}
	}
	s.data.FileDelegations = active
	for i := range removed {
		if err := s.enqueueFileChangeLocked("deleted", nil, &removed[i]); err != nil {
			s.data = before
			return nil, err
		}
	}
	if err := s.persistMutationLocked(before); err != nil {
		return nil, err
	}
	return removed, nil
}

func (s *Store) MoveFileTree(ctx context.Context, id, newPath, newParentPath, newName string) (FileRecord, error) {
	newPath, newParentPath, newName = normalizeStoredFilePath(newPath), normalizeStoredFilePath(newParentPath), strings.TrimSpace(newName)
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return FileRecord{}, lockErr
	}
	defer s.mu.Unlock()
	index := -1
	for i := range s.data.Files {
		if s.data.Files[i].ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return FileRecord{}, ErrFileNotFound
	}
	if newPath == "" || newPath == "/" || path.Base(newPath) != newName {
		return FileRecord{}, ErrFileInvalid
	}
	if newParentPath != "/" && !s.folderExistsLocked(newParentPath) {
		return FileRecord{}, errors.New("parent folder does not exist")
	}
	oldPath := s.data.Files[index].Path
	if newPath == oldPath {
		return cloneFileRecord(s.data.Files[index]), nil
	}
	if strings.HasPrefix(newPath, oldPath+"/") {
		return FileRecord{}, errors.New("folder cannot be moved into itself")
	}
	movingIDs := map[string]bool{}
	destinationPaths := map[string]bool{}
	for _, item := range s.data.Files {
		if item.Path == oldPath || strings.HasPrefix(item.Path, oldPath+"/") {
			movingIDs[item.ID] = true
			destination := newPath
			if item.Path != oldPath {
				destination = normalizeStoredFilePath(newPath + strings.TrimPrefix(item.Path, oldPath))
			}
			if destinationPaths[destination] {
				return FileRecord{}, ErrFileExists
			}
			destinationPaths[destination] = true
		}
	}
	for _, item := range s.data.Files {
		if !movingIDs[item.ID] && destinationPaths[item.Path] {
			return FileRecord{}, ErrFileExists
		}
	}
	before := cloneState(s.data)
	nowValue := time.Now().UTC()
	rootNewPath := newPath
	for i := range s.data.Files {
		item := &s.data.Files[i]
		if item.Path == oldPath {
			item.Path = rootNewPath
			item.ParentPath = newParentPath
			item.Name = newName
			item.UpdatedAt = nowValue
		} else if strings.HasPrefix(item.Path, oldPath+"/") {
			suffix := strings.TrimPrefix(item.Path, oldPath)
			item.Path = normalizeStoredFilePath(rootNewPath + suffix)
			item.ParentPath = path.Dir(item.Path)
			if item.ParentPath == "." {
				item.ParentPath = "/"
			}
			item.UpdatedAt = nowValue
		}
	}
	if err := s.enqueueFileChangeLocked("moved", &s.data.Files[index], &before.Files[index]); err != nil {
		s.data = before
		return FileRecord{}, err
	}
	if err := s.persistMutationLocked(before); err != nil {
		return FileRecord{}, err
	}
	for _, item := range s.data.Files {
		if item.ID == id {
			return cloneFileRecord(item), nil
		}
	}
	return FileRecord{}, ErrFileNotFound
}

func (s *Store) FileVersions(ctx context.Context, id string) ([]FileVersion, error) {
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return nil, lockErr
	}
	defer s.mu.RUnlock()
	for _, item := range s.data.Files {
		if item.ID != id {
			continue
		}
		if item.Kind != FileKindFile {
			return nil, errors.New("not a file")
		}
		result := append([]FileVersion(nil), item.Versions...)
		if item.BlobKey != "" {
			result = append(result, FileVersion{Version: item.Version, SHA256: item.SHA256, BlobKey: item.BlobKey, MIME: item.MIME, Size: item.Size, CreatedAt: item.UpdatedAt})
		}
		sort.Slice(result, func(i, j int) bool { return result[i].Version > result[j].Version })
		return result, nil
	}
	return nil, ErrFileNotFound
}

func (s *Store) RestoreFileVersion(ctx context.Context, id string, version int, maxVersions int) (FileRecord, []string, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return FileRecord{}, nil, lockErr
	}
	defer s.mu.Unlock()
	for i := range s.data.Files {
		item := &s.data.Files[i]
		if item.ID != id {
			continue
		}
		if item.Kind != FileKindFile {
			return FileRecord{}, nil, errors.New("not a file")
		}
		target := -1
		for j, v := range item.Versions {
			if v.Version == version {
				target = j
				break
			}
		}
		if target < 0 {
			return FileRecord{}, nil, ErrFileNotFound
		}
		before := cloneState(s.data)
		chosen := item.Versions[target]
		item.Versions = append(item.Versions[:target], item.Versions[target+1:]...)
		item.Versions = append(item.Versions, FileVersion{Version: item.Version, SHA256: item.SHA256, BlobKey: item.BlobKey, MIME: item.MIME, Size: item.Size, CreatedAt: item.UpdatedAt})
		item.Version++
		item.SHA256, item.BlobKey, item.MIME, item.Size = chosen.SHA256, chosen.BlobKey, chosen.MIME, chosen.Size
		item.UpdatedAt = time.Now().UTC()
		evicted := []string{}
		if cut := fileVersionRetentionCut(len(item.Versions), maxVersions); cut > 0 {
			for _, old := range item.Versions[:cut] {
				if old.BlobKey != "" {
					evicted = append(evicted, old.BlobKey)
				}
			}
			item.Versions = append([]FileVersion(nil), item.Versions[cut:]...)
		}
		if err := s.enqueueFileChangeLocked("restored", item, &before.Files[i]); err != nil {
			s.data = before
			return FileRecord{}, nil, err
		}
		if err := s.persistMutationLocked(before); err != nil {
			return FileRecord{}, nil, err
		}
		return cloneFileRecord(*item), evicted, nil
	}
	return FileRecord{}, nil, ErrFileNotFound
}

func (s *Store) FileCounts(ctx context.Context) (files, folders int, bytes int64, err error) {
	return s.fileCountsForOrganization(ctx, "")
}

func (s *Store) FileCountsForOrganization(ctx context.Context, organizationID string) (files, folders int, bytes int64, err error) {
	return s.fileCountsForOrganization(ctx, strings.TrimSpace(organizationID))
}

func (s *Store) fileCountsForOrganization(ctx context.Context, organizationID string) (files, folders int, bytes int64, err error) {
	if err = s.mu.AcquireRead(ctx); err != nil {
		return
	}
	defer s.mu.RUnlock()
	for _, item := range s.data.Files {
		if organizationID != "" && item.OrganizationID != organizationID {
			continue
		}
		if item.Kind == FileKindFolder {
			folders++
		} else if item.Kind == FileKindFile {
			files++
			bytes += item.Size
		}
	}
	return
}

// DeleteUnreferencedFileBlob holds the coordinated write lock across the
// reference decision and physical deletion. Upload reservations fence GC
// before any writer can publish a newly uploaded (or deduplicated) blob.
func (s *Store) DeleteUnreferencedFileBlob(ctx context.Context, blobKey string, remove func() (bool, error)) (bool, error) {
	var deleted bool
	err := s.WithFileBlobAuthority(ctx, func() error {
		for _, reservation := range s.data.FileReservations {
			if reservation.ExpiresAt.After(time.Now().UTC()) {
				return nil
			}
		}
		for _, item := range s.data.Files {
			if item.BlobKey == blobKey {
				return nil
			}
			for _, v := range item.Versions {
				if v.BlobKey == blobKey {
					return nil
				}
			}
		}
		var err error
		deleted, err = remove()
		return err
	})
	return deleted, err
}

// WithFileBlobAuthority serializes external bundle reference transitions with
// GC on the same durable state lock. Callbacks must not re-enter Store.
func (s *Store) WithFileBlobAuthority(ctx context.Context, fn func() error) error {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return fmt.Errorf("%w: %w", statebackend.ErrUnavailable, lockErr)
	}
	defer s.mu.Unlock()
	if s.syncErr != nil {
		return s.syncErr
	}
	if err := lockservice.Validate(ctx); err != nil {
		return fmt.Errorf("%w: %w", statebackend.ErrUnavailable, err)
	}
	return fn()
}

func (s *Store) CleanupExpiredFiles(ctx context.Context, nowValue time.Time) ([]FileRecord, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return nil, lockErr
	}
	defer s.mu.Unlock()
	expiredRoots := []string{}
	for _, item := range s.data.Files {
		if item.Temporary && item.ExpiresAt != nil && !item.ExpiresAt.After(nowValue) {
			expiredRoots = append(expiredRoots, item.Path)
		}
	}
	if len(expiredRoots) == 0 {
		return nil, nil
	}
	shouldRemove := func(item FileRecord) bool {
		if !item.Temporary {
			return false
		}
		for _, root := range expiredRoots {
			if item.Path == root || strings.HasPrefix(item.Path, root+"/") {
				return true
			}
		}
		return false
	}
	removed := []FileRecord{}
	kept := make([]FileRecord, 0, len(s.data.Files))
	for _, item := range s.data.Files {
		if shouldRemove(item) {
			removed = append(removed, cloneFileRecord(item))
			continue
		}
		kept = append(kept, item)
	}
	if len(removed) == 0 {
		return nil, nil
	}
	before := cloneState(s.data)
	s.data.Files = kept
	// A deleted file must never remain usable through a delegated ticket.
	removedIDs := make(map[string]bool, len(removed))
	for _, item := range removed {
		removedIDs[item.ID] = true
	}
	active := s.data.FileDelegations[:0]
	for _, grant := range s.data.FileDelegations {
		if !removedIDs[grant.FileID] {
			active = append(active, grant)
		}
	}
	s.data.FileDelegations = active
	for i := range removed {
		if err := s.enqueueFileChangeLocked("expired", nil, &removed[i]); err != nil {
			s.data = before
			return nil, err
		}
	}
	if err := s.persistMutationLocked(before); err != nil {
		return nil, err
	}
	return removed, nil
}

func (s *Store) folderExistsLocked(folderPath string) bool {
	folderPath = normalizeStoredFilePath(folderPath)
	if folderPath == "/" || isVirtualFileRoot(folderPath) {
		return true
	}
	for _, item := range s.data.Files {
		if item.Kind == FileKindFolder && item.Path == folderPath {
			return true
		}
	}
	return false
}

func isVirtualFileRoot(value string) bool {
	parts := strings.Split(strings.Trim(value, "/"), "/")
	if len(parts) == 1 && (parts[0] == "shared" || parts[0] == "system") {
		return true
	}
	if len(parts) == 2 && (parts[0] == "users" || parts[0] == "temp" || parts[0] == "apps" || parts[0] == "addons") && parts[1] != "" {
		return true
	}
	if len(parts) >= 2 && parts[0] == "organizations" && parts[1] != "" {
		if len(parts) == 2 {
			return true
		}
		if len(parts) == 3 && parts[2] == "shared" {
			return true
		}
		if len(parts) == 4 && (parts[2] == "users" || parts[2] == "temp" || parts[2] == "apps" || parts[2] == "addons") && parts[3] != "" {
			return true
		}
	}
	return false
}

func normalizeStoredFilePath(value string) string {
	value = strings.TrimSpace(strings.ReplaceAll(value, "\\", "/"))
	if value == "" {
		return "/"
	}
	if !strings.HasPrefix(value, "/") {
		value = "/" + value
	}
	cleaned := path.Clean(value)
	if cleaned == "." {
		return "/"
	}
	return cleaned
}

func normalizeFileGrants(values []FileGrant) []FileGrant {
	result := []FileGrant{}
	seen := map[string]bool{}
	for _, g := range values {
		g.PrincipalType = strings.ToLower(strings.TrimSpace(g.PrincipalType))
		g.PrincipalID = strings.TrimSpace(g.PrincipalID)
		if g.PrincipalID == "" || (g.PrincipalType != "user" && g.PrincipalType != "group") {
			continue
		}
		perms := []string{}
		ps := map[string]bool{}
		for _, p := range g.Permissions {
			p = strings.ToLower(strings.TrimSpace(p))
			if (p == "read" || p == "write" || p == "delete") && !ps[p] {
				ps[p] = true
				perms = append(perms, p)
			}
		}
		if len(perms) == 0 {
			continue
		}
		sort.Strings(perms)
		key := g.PrincipalType + ":" + g.PrincipalID
		if seen[key] {
			continue
		}
		seen[key] = true
		g.Permissions = perms
		result = append(result, g)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].PrincipalType != result[j].PrincipalType {
			return result[i].PrincipalType < result[j].PrincipalType
		}
		return result[i].PrincipalID < result[j].PrincipalID
	})
	return result
}

func cloneFileRecord(item FileRecord) FileRecord {
	item.Versions = append([]FileVersion(nil), item.Versions...)
	originalGrants := item.Grants
	item.Grants = make([]FileGrant, len(originalGrants))
	copy(item.Grants, originalGrants)
	for i := range item.Grants {
		item.Grants[i].Permissions = append([]string(nil), originalGrants[i].Permissions...)
	}
	if item.ExpiresAt != nil {
		v := *item.ExpiresAt
		item.ExpiresAt = &v
	}
	return item
}

// PromoteFile turns an uploaded temporary file into a durable core-managed file.
// Its opaque path intentionally stays unchanged: callers keep the file hidden
// behind a higher-level resource reference instead of exposing it in a VFS root.
func (s *Store) PromoteFile(ctx context.Context, id, scope string) (FileRecord, error) {
	id = strings.TrimSpace(id)
	scope = strings.TrimSpace(scope)
	if id == "" || (scope != FileScopeShared && scope != FileScopeSystem) {
		return FileRecord{}, ErrFileInvalid
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return FileRecord{}, lockErr
	}
	defer s.mu.Unlock()
	for i := range s.data.Files {
		item := &s.data.Files[i]
		if item.ID != id || item.Kind != FileKindFile {
			continue
		}
		before := cloneState(s.data)
		item.Scope = scope
		item.Temporary = false
		item.ExpiresAt = nil
		item.UpdatedAt = time.Now().UTC()
		if err := s.enqueueFileChangeLocked("scope", item, &before.Files[i]); err != nil {
			s.data = before
			return FileRecord{}, err
		}
		if err := s.persistMutationLocked(before); err != nil {
			return FileRecord{}, err
		}
		return cloneFileRecord(*item), nil
	}
	return FileRecord{}, ErrFileNotFound
}
