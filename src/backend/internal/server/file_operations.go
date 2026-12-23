package server

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"nelvi/internal/filetransfer"
	"nelvi/internal/store"
)

// fileUploadTicketInput is the normalized input shared by the interactive File
// Service API and NService's capability adapter. Authorization and path/scope
// resolution remain the responsibility of those entry points; reservation,
// ticket creation and transfer metadata are implemented only here.
var (
	errFileUploadSizeInvalid   = errors.New("file size is invalid or exceeds the configured file limit")
	errFileUploadSHA256Invalid = errors.New("sha256 must contain exactly 64 hexadecimal characters")
)

type fileUploadTicketInput struct {
	File            store.FileCreateInput
	ExpectedSHA256  string
	Overwrite       bool
	ReplaceFileID   string
	DelegationID    string
	ExpectedVersion int
	ShareWriterID   string
}

// createFileFolder is the shared metadata write path for every File Service
// caller. Callers must authorize and resolve the destination before invoking it.
func (s *Server) createFileFolder(ctx context.Context, input store.FileCreateInput) (store.FileRecord, error) {
	item, err := s.store.CreateFolder(ctx, input)
	if err != nil {
		return store.FileRecord{}, err
	}
	s.flushOutbox()
	return item, nil
}

// createFileUploadTicket reserves quota and creates the existing File Service
// transfer ticket. The upload body is still handled by the existing File
// Service data plane; this method deliberately does not implement another one.
func (s *Server) createFileUploadTicket(ctx context.Context, input fileUploadTicketInput) (map[string]any, error) {
	if input.File.Size < 0 || input.File.Size > s.cfg.FilesMaxUploadBytes {
		return nil, errFileUploadSizeInvalid
	}
	digest := strings.ToLower(strings.TrimSpace(input.ExpectedSHA256))
	if digest != "" {
		decoded, err := hex.DecodeString(digest)
		if err != nil || len(decoded) != 32 {
			return nil, errFileUploadSHA256Invalid
		}
	}

	expires := time.Now().UTC().Add(s.cfg.FilesTransferTTL)
	reservationID, err := s.store.ReserveFileUpload(ctx,
		input.File,
		input.Overwrite,
		input.ReplaceFileID,
		s.cfg.FilesMaxVersions,
		expires,
		s.cfg.FilesUserQuotaBytes,
		s.cfg.FilesBundleQuotaBytes,
		store.FileUploadGuard{DelegationID: input.DelegationID, ExpectedVersion: input.ExpectedVersion, ShareWriterID: input.ShareWriterID},
	)
	if err != nil {
		return nil, err
	}
	ticket := filetransfer.Ticket{
		Kind: "upload", UserID: input.File.OwnerID,
		OrganizationID: input.File.OrganizationID, OwnerUsername: input.File.OwnerUsername,
		ExpiresAt: expires, Scope: input.File.Scope, Path: input.File.Path,
		ParentPath: input.File.ParentPath, Name: input.File.Name,
		BundleID: input.File.BundleID, AddonID: input.File.AddonID,
		Temporary: input.File.Temporary, ExpectedSize: input.File.Size,
		ExpectedSHA256: digest, Overwrite: input.Overwrite,
		ReplaceFileID: input.ReplaceFileID, ReservationID: reservationID,
		DelegationID: input.DelegationID, ExpectedVersion: input.ExpectedVersion, ShareWriterID: input.ShareWriterID,
	}
	bindFileTicket(ctx, &ticket)
	token, err := s.fileTransfers.Put(ctx, ticket)
	s.observeDependency("fileTransfers", err)
	if err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		err = errors.Join(err, s.store.ReleaseFileReservation(cleanupCtx, reservationID))
		return nil, fmt.Errorf("create File Service upload ticket: %w", err)
	}
	return map[string]any{
		"uploadUrl": fileTransferPath(ticket), "method": "PUT", "transferToken": token,
		"header": "Authorization: NelviFile <token>", "expiresAt": expires,
		"maxBytes": s.cfg.FilesMaxUploadBytes,
	}, nil
}

// createFileDownloadTicket resolves a requested version and issues the existing
// single-use/expiring File Service download capability.
func (s *Server) createFileDownloadTicket(ctx context.Context, item store.FileRecord, requestedVersion int, userID string) (map[string]any, error) {
	return s.createFileDownloadTicketWithDelegation(ctx, item, requestedVersion, userID, "")
}
func (s *Server) createFileDownloadTicketWithDelegation(ctx context.Context, item store.FileRecord, requestedVersion int, userID, delegationID string) (map[string]any, error) {
	if item.Kind != store.FileKindFile {
		return nil, store.ErrFileNotFound
	}
	blobKey, contentType, size, selectedVersion := item.BlobKey, item.MIME, item.Size, item.Version
	if requestedVersion > 0 && requestedVersion != item.Version {
		versions, err := s.store.FileVersions(ctx, item.ID)
		if err != nil {
			return nil, err
		}
		found := false
		for _, candidate := range versions {
			if candidate.Version == requestedVersion {
				blobKey, contentType, size, selectedVersion = candidate.BlobKey, candidate.MIME, candidate.Size, candidate.Version
				found = true
				break
			}
		}
		if !found {
			return nil, store.ErrFileNotFound
		}
	}
	expires := time.Now().UTC().Add(s.cfg.FilesTransferTTL)
	ticket := filetransfer.Ticket{
		Kind: "download", UserID: userID, OrganizationID: item.OrganizationID, Scope: item.Scope, DelegationID: delegationID,
		ExpiresAt: expires, FileID: item.ID, Version: selectedVersion,
		BlobKey: blobKey, MIME: contentType, Size: size, Name: item.Name,
	}
	bindFileTicket(ctx, &ticket)
	token, err := s.fileTransfers.Put(ctx, ticket)
	s.observeDependency("fileTransfers", err)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"downloadUrl": fileTransferPath(ticket), "transferToken": token,
		"header": "Authorization: NelviFile <token>", "expiresAt": expires,
		"file": publicFile(item), "version": selectedVersion,
	}, nil
}

// deleteFileRecord is the one metadata/blob cleanup and event-publication path.
// The caller must check write permission and any scope-specific protections.
func (s *Server) deleteFileRecord(ctx context.Context, item store.FileRecord) (DeleteResultView, error) {
	removed, err := s.store.DeleteFileTree(ctx, item.ID)
	if err != nil {
		return DeleteResultView{}, err
	}
	s.flushOutbox()
	return DeleteResultView{Deleted: true, ID: item.ID, Count: len(removed)}, nil
}

// moveFileRecord applies the common File Service tree move and event behavior.
// Destination scope and authorization must already have been checked.
func (s *Server) moveFileRecord(ctx context.Context, item store.FileRecord, destination string) (store.FileRecord, error) {
	parent := path.Dir(destination)
	if parent == "." {
		parent = "/"
	}
	moved, err := s.store.MoveFileTree(ctx, item.ID, destination, parent, path.Base(destination))
	if err != nil {
		return store.FileRecord{}, err
	}
	s.flushOutbox()
	return moved, nil
}

func (s *Server) fileVersionList(ctx context.Context, item store.FileRecord) (map[string]any, error) {
	versions, err := s.store.FileVersions(ctx, item.ID)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(versions))
	for _, version := range versions {
		out = append(out, map[string]any{
			"version": version.Version, "sha256": version.SHA256,
			"mime": version.MIME, "size": version.Size, "createdAt": version.CreatedAt,
		})
	}
	return map[string]any{"items": out}, nil
}

// restoreFileVersion keeps version retention, blob cleanup and live events in
// one place for both user-facing and service-facing File Service calls.
func (s *Server) restoreFileVersion(ctx context.Context, item store.FileRecord, version int) (store.FileRecord, error) {
	if item.Kind != store.FileKindFile {
		return store.FileRecord{}, store.ErrFileNotFound
	}
	updated, _, err := s.store.RestoreFileVersion(ctx, item.ID, version, s.cfg.FilesMaxVersions)
	if err != nil {
		return store.FileRecord{}, err
	}
	s.flushOutbox()
	return updated, nil
}
