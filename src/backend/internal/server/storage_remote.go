package server

import (
	"nelvi/internal/authz"

	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"nelvi/internal/filestore"
	"nelvi/internal/filetransfer"
	"nelvi/internal/protocol"
	secretservice "nelvi/internal/secrets"
	"nelvi/internal/statebackend"
	"nelvi/internal/store"
)

// External files use the canonical files.* API and its established transfer
// registry, but never become content-addressed FileRecords. External sources
// remain owned by their providers and are always reauthorized at transfer time.
const remoteFilePrefix = "external:"

func remoteFileID(sourceID, p string) string {
	return remoteFilePrefix + base64.RawURLEncoding.EncodeToString([]byte(sourceID+"\x00"+p))
}
func parseRemoteFileID(id string) (string, string, error) {
	if !strings.HasPrefix(id, remoteFilePrefix) {
		return "", "", errors.New("not an external file")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(id, remoteFilePrefix))
	if err != nil || len(raw) > 4096 {
		return "", "", errors.New("invalid external file ID")
	}
	split := strings.SplitN(string(raw), "\x00", 2)
	if len(split) != 2 || split[0] == "" {
		return "", "", errors.New("invalid external file ID")
	}
	clean, err := filestore.CleanRemotePath(split[1])
	if err != nil || clean != split[1] {
		return "", "", errors.New("invalid external file path")
	}
	return split[0], clean, nil
}
func (s *Server) userExternalSource(ctx context.Context, user store.PublicUser, sourceID string, write bool) (store.StorageSource, error) {
	if user.ID == "" || user.OrganizationID == "" || !user.Enabled {
		return store.StorageSource{}, errors.New("storage access denied")
	}
	groups := append(append([]string{}, user.OrganizationGroupIDs...), user.GlobalGroupIDs...)
	groups = append(groups, user.GroupIDs...)
	permitted := false
	effectiveReadOnly := true
	storageRead1, storageReadErr1 := s.store.AccessibleStorage(ctx, user.OrganizationID, user.ID, groups)
	if storageReadErr1 != nil {
		return store.StorageSource{}, storageReadErr1
	}
	for _, item := range storageRead1 {
		if item.ID == sourceID {
			if write && item.ReadOnly {
				return store.StorageSource{}, errors.New("storage is read only")
			}
			permitted = true
			effectiveReadOnly = item.ReadOnly
			break
		}
	}
	if !permitted {
		return store.StorageSource{}, errors.New("storage access denied")
	}
	var source store.StorageSource
	ok := false
	storageRead2, storageReadErr2 := s.store.StorageSources(ctx, user.OrganizationID)
	if storageReadErr2 != nil {
		return store.StorageSource{}, storageReadErr2
	}
	for _, candidate := range storageRead2 {
		if candidate.ID == sourceID {
			source, ok = candidate, true
			break
		}
	}
	if !ok || !source.Enabled {
		return store.StorageSource{}, errors.New("storage source unavailable")
	}
	source.ReadOnly = effectiveReadOnly
	return source, nil
}

// supportedRemoteProvider is shared by the storage-management status, Files
// roots and group directory views. A declared provider is not necessarily a
// working adapter.
func supportedRemoteProvider(provider string) bool { return provider == "webdav" || provider == "s3" }

func (s *Server) remoteAdapter(ctx context.Context, source store.StorageSource, userID string) (filestore.RemoteFilesystem, error) {
	if !supportedRemoteProvider(source.Provider) {
		return nil, fmt.Errorf("provider %s has no installed direct file adapter", source.Provider)
	}
	var credential struct {
		Username     string `json:"username"`
		Password     string `json:"password"`
		Token        string `json:"token"`
		AccessKey    string `json:"accessKey"`
		SecretKey    string `json:"secretKey"`
		Region       string `json:"region"`
		SessionToken string `json:"sessionToken"`
	}
	if source.CredentialSecretID != "" {
		if s.secrets == nil {
			return nil, errors.New("encrypted secret service unavailable")
		}
		meta, ok, readErr := s.store.SecretByIDForOrganization(ctx, source.OrganizationID, source.CredentialSecretID)
		if readErr != nil {
			return nil, readErr
		}
		if !ok || meta.Scope != store.SecretScopeOrganization {
			return nil, errors.New("storage secret is unavailable")
		}
		raw, err := s.secrets.Resolve(ctx, meta.Reference, secretservice.ResolveContext{ConsumerKind: "storage", ConsumerID: source.ID, Purpose: "storage.file.access"}, store.SecretAuditContext{
			OrganizationID: source.OrganizationID, UserID: userID, ClientKind: "file-service", ClientName: "nelvi-storage", ConsumerKind: "storage", ConsumerID: source.ID, Purpose: "storage.file.access", Retention: s.cfg.SecretsAuditRetention,
		})
		if err != nil {
			return nil, err
		}
		err = json.Unmarshal(raw, &credential)
		clear(raw)
		if err != nil {
			return nil, errors.New("storage credential must be valid JSON")
		}
	}
	switch source.Provider {
	case "webdav":
		if credential.Token != "" && (credential.Username != "" || credential.Password != "") {
			return nil, errors.New("WebDAV credential mixes token and basic authentication")
		}
		return filestore.NewWebDAV(source.Endpoint, source.Root, credential.Username, credential.Password, credential.Token)
	case "s3":
		return filestore.NewRemoteS3(source.Endpoint, source.Root, credential.AccessKey, credential.SecretKey, credential.Region, credential.SessionToken)
	default:
		return nil, errors.New("unsupported remote storage")
	}
}
func (s *Server) authorizedRemote(ctx context.Context, user store.PublicUser, id string, write bool) (filestore.RemoteFilesystem, store.StorageSource, error) {
	src, err := s.userExternalSource(ctx, user, id, write)
	if err != nil {
		return nil, store.StorageSource{}, err
	}
	adapter, err := s.remoteAdapter(ctx, src, user.ID)
	return adapter, src, err
}
func remotePublicFile(sourceID string, e filestore.RemoteEntry, readOnly bool) FileView {
	if e.Name == "" {
		e.Name = "/"
	}
	mimeType := mime.TypeByExtension(path.Ext(e.Name))
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	canShare := false
	return FileView{ID: remoteFileID(sourceID, e.Path), SourceID: sourceID, Scope: "external", Path: e.Path, ParentPath: path.Dir(e.Path), Name: e.Name, Kind: e.Kind, MIME: mimeType, Size: e.Size, CreatedAt: e.UpdatedAt, UpdatedAt: e.UpdatedAt, Version: 1, Grants: []store.FileGrant{}, CanDelete: !readOnly, CanMove: !readOnly, CanShare: &canShare}
}
func remoteFailure(id string, err error) protocol.Response {
	if response, ok := persistenceResponse(id, err); ok {
		return response
	}
	code := "FILE_REMOTE_UNAVAILABLE"
	category := "unavailable"
	if errors.Is(err, filestore.ErrRemoteNotFound) {
		code = "FILE_NOT_FOUND"
		category = "not_found"
	}
	if errors.Is(err, filestore.ErrRemoteConflict) {
		code = "FILE_EXISTS"
		category = "conflict"
	}
	// Do not leak configured endpoints, usernames, request URLs or credentials.
	msg := "Externer Speicher ist nicht erreichbar oder hat die Operation abgelehnt."
	if category == "not_found" {
		msg = "Datei oder Ordner nicht gefunden."
	}
	if category == "conflict" {
		msg = "Eine Datei oder ein Ordner mit diesem Namen existiert bereits."
	}
	return protocol.FailWith(id, protocol.Error{Code: code, Message: msg, Category: category, Retryable: category == "unavailable"})
}
func (s *Server) dispatchExternalFiles(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	r := rc.request
	if !strings.HasPrefix(r.Method, "files.") || r.Method == "files.roots" {
		return dispatchResult{}, false
	}
	var input struct {
		ID, Scope, SourceID, Path, ParentPath, Name, SHA256 string
		Size                                                int64
		Overwrite                                           bool
		Version                                             int
	}
	if err := decode(r.Params, &input); err != nil {
		return dispatchResult{}, false
	}
	external := strings.EqualFold(input.Scope, "external") || strings.HasPrefix(input.ID, remoteFilePrefix)
	if !external {
		return dispatchResult{}, false
	}
	if r.Method != "files.list" && r.Method != "files.stat" && r.Method != "files.folder.create" && r.Method != "files.upload.create" && r.Method != "files.download.create" && r.Method != "files.delete" && r.Method != "files.move" {
		return dispatchResult{}, false
	}
	permissionAuthority1, permissionAuthorityErr1 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
	if permissionAuthorityErr1 != nil {
		return immediate(stateFailure(rc.request.ID, permissionAuthorityErr1)), true
	}
	if !permissionAuthority1.Found {
		return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
	}
	user = permissionAuthority1.User
	if !authz.DecideSnapshot(permissionAuthority1, "nelvi.files.use").Allowed && !s.fileManageAllowed(rc.Context, permissionAuthority1) {
		return immediate(permissionDenied(r.ID, "nelvi.files.use")), true
	}
	sourceID := input.SourceID
	p := input.Path
	if strings.HasPrefix(input.ID, remoteFilePrefix) {
		var err error
		sourceID, p, err = parseRemoteFileID(input.ID)
		if err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
	}
	if r.Method == "files.folder.create" && input.ID == "" && input.Path == "" {
		p = path.Join(input.ParentPath, input.Name)
	}
	if sourceID == "" {
		return immediate(invalidParams(r.ID, errors.New("storage source is required"))), true
	}
	targetPath, err := filestore.CleanRemotePath(p)
	if err != nil {
		return immediate(invalidParams(r.ID, err)), true
	}
	write := r.Method == "files.folder.create" || r.Method == "files.upload.create" || r.Method == "files.delete" || r.Method == "files.move"
	remote, src, err := s.authorizedRemote(rc.Context, user, sourceID, write)
	if err != nil {
		return immediate(remoteFailure(r.ID, err)), true
	}
	switch r.Method {
	case "files.list":
		entries, err := remote.List(rc.Context, targetPath)
		if err != nil {
			return immediate(remoteFailure(r.ID, err)), true
		}
		if len(entries) > 2000 {
			return immediate(remoteFailure(r.ID, errors.New("directory exceeds 2000 entries"))), true
		}
		items := make([]FileView, 0, len(entries))
		for _, e := range entries {
			items = append(items, remotePublicFile(sourceID, e, src.ReadOnly))
		}
		sortFileViews(items)
		return immediate(protocol.OK(r.ID, FileListView{Path: targetPath, DirectoryPath: targetPath, Scope: "external", SourceID: sourceID, Items: items, Live: false, ViewerID: user.ID, ViewerGroups: user.GroupIDs})), true
	case "files.stat":
		entry, err := remote.Stat(rc.Context, targetPath)
		if err != nil {
			return immediate(remoteFailure(r.ID, err)), true
		}
		return immediate(protocol.OK(r.ID, remotePublicFile(sourceID, entry, src.ReadOnly))), true
	case "files.folder.create":
		if input.Name != "" && (input.Name == "." || input.Name == ".." || strings.ContainsAny(input.Name, "/\\\r\n")) {
			return immediate(invalidParams(r.ID, errors.New("invalid folder name"))), true
		}
		if err := remote.Mkdir(rc.Context, targetPath); err != nil {
			return immediate(remoteFailure(r.ID, err)), true
		}
		return immediate(protocol.OK(r.ID, remotePublicFile(sourceID, filestore.RemoteEntry{Path: targetPath, Name: path.Base(targetPath), Kind: "folder"}, src.ReadOnly))), true
	case "files.delete":
		if targetPath == "/" {
			return immediate(invalidParams(r.ID, errors.New("storage root is protected"))), true
		}
		if err := remote.Remove(rc.Context, targetPath); err != nil {
			return immediate(remoteFailure(r.ID, err)), true
		}
		return immediate(protocol.OK(r.ID, map[string]any{"deleted": true, "id": input.ID})), true
	case "files.move":
		// Destination comes from input.Path, while source is an opaque external ID.
		to, err := filestore.CleanRemotePath(input.Path)
		if err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		if targetPath == "/" || to == "/" || (strings.HasPrefix(to, targetPath+"/")) {
			return immediate(invalidParams(r.ID, errors.New("invalid destination"))), true
		}
		if err := remote.Move(rc.Context, targetPath, to); err != nil {
			return immediate(remoteFailure(r.ID, err)), true
		}
		entry, err := remote.Stat(rc.Context, to)
		if err != nil {
			return immediate(remoteFailure(r.ID, err)), true
		}
		return immediate(protocol.OK(r.ID, remotePublicFile(sourceID, entry, src.ReadOnly))), true
	case "files.download.create":
		entry, err := remote.Stat(rc.Context, targetPath)
		if err != nil {
			return immediate(remoteFailure(r.ID, err)), true
		}
		if entry.Kind != "file" {
			return immediate(invalidParams(r.ID, errors.New("not a file"))), true
		}
		ticket := filetransfer.Ticket{Kind: "download", UserID: user.ID, OrganizationID: user.OrganizationID, ExpiresAt: time.Now().UTC().Add(s.cfg.FilesTransferTTL), ExternalSourceID: sourceID, ExternalPath: targetPath, Name: entry.Name, Size: entry.Size, MIME: mime.TypeByExtension(path.Ext(entry.Name))}
		bindFileTicket(rc.Context, &ticket)
		token, err := s.fileTransfers.Put(rc.Context, ticket)
		if err != nil {
			return immediate(remoteFailure(r.ID, err)), true
		}
		return immediate(protocol.OK(r.ID, map[string]any{"downloadUrl": "/_nelvi/files/download", "transferToken": token, "header": "Authorization: NelviFile <token>", "expiresAt": ticket.ExpiresAt, "file": remotePublicFile(sourceID, entry, src.ReadOnly), "version": 1})), true
	case "files.upload.create":
		if targetPath == "/" || input.Size < 0 || input.Size > s.cfg.FilesMaxUploadBytes {
			return immediate(invalidParams(r.ID, errors.New("invalid file size or path"))), true
		}
		digest := strings.ToLower(strings.TrimSpace(input.SHA256))
		if digest != "" {
			b, err := hex.DecodeString(digest)
			if err != nil || len(b) != sha256.Size {
				return immediate(invalidParams(r.ID, errors.New("invalid SHA-256"))), true
			}
		}
		ticket := filetransfer.Ticket{Kind: "upload", UserID: user.ID, OrganizationID: user.OrganizationID, ExpiresAt: time.Now().UTC().Add(s.cfg.FilesTransferTTL), ExternalSourceID: sourceID, ExternalPath: targetPath, Name: path.Base(targetPath), ExpectedSize: input.Size, ExpectedSHA256: digest, Overwrite: input.Overwrite}
		bindFileTicket(rc.Context, &ticket)
		token, err := s.fileTransfers.Put(rc.Context, ticket)
		if err != nil {
			return immediate(remoteFailure(r.ID, err)), true
		}
		return immediate(protocol.OK(r.ID, map[string]any{"uploadUrl": "/_nelvi/files/upload", "transferToken": token, "method": "PUT", "header": "Authorization: NelviFile <token>", "expiresAt": ticket.ExpiresAt, "maxBytes": s.cfg.FilesMaxUploadBytes})), true
	}
	return dispatchResult{}, false
}

// Both HTTP handlers use the existing transfer registry and re-evaluate
// organization membership, group grants, provider write permissions and source
// status. Revoking a grant invalidates an already-issued ticket.
func (s *Server) remoteTicketAdapter(ctx context.Context, ticket filetransfer.Ticket, write bool) (filestore.RemoteFilesystem, int, error) {
	viewer, ok, err := s.store.ContextualUser(ctx, ticket.UserID, ticket.OrganizationID)
	if err != nil {
		return nil, http.StatusServiceUnavailable, err
	}
	if !ok {
		return nil, http.StatusForbidden, errors.New("user no longer in organization")
	}
	remote, _, err := s.authorizedRemote(ctx, viewer, ticket.ExternalSourceID, write)
	if errors.Is(err, statebackend.ErrUnavailable) {
		return nil, http.StatusServiceUnavailable, err
	}
	return remote, http.StatusForbidden, err
}
func (s *Server) handleRemoteUpload(w http.ResponseWriter, r *http.Request, ticket filetransfer.Ticket) {
	remote, status, err := s.remoteTicketAdapter(r.Context(), ticket, true)
	if err != nil {
		http.Error(w, http.StatusText(status), status)
		return
	}
	if _, err = filestore.CleanRemotePath(ticket.ExternalPath); err != nil || ticket.ExternalPath == "/" {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	if ticket.ExpectedSize < 0 || ticket.ExpectedSize > s.cfg.FilesMaxUploadBytes || (r.ContentLength >= 0 && r.ContentLength != ticket.ExpectedSize) {
		http.Error(w, "invalid upload size", http.StatusRequestEntityTooLarge)
		return
	}
	tmp, err := os.CreateTemp("", "nelvi-remote-upload-*")
	if err != nil {
		http.Error(w, "upload unavailable", http.StatusServiceUnavailable)
		return
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, hash), io.LimitReader(r.Body, s.cfg.FilesMaxUploadBytes+1))
	if err != nil || n != ticket.ExpectedSize || n > s.cfg.FilesMaxUploadBytes {
		http.Error(w, "uploaded size differs from ticket", http.StatusBadRequest)
		return
	}
	if ticket.ExpectedSHA256 != "" && hex.EncodeToString(hash.Sum(nil)) != ticket.ExpectedSHA256 {
		http.Error(w, "uploaded checksum differs from ticket", http.StatusBadRequest)
		return
	}
	if _, err = tmp.Seek(0, io.SeekStart); err != nil {
		http.Error(w, "upload unavailable", http.StatusServiceUnavailable)
		return
	}
	if !s.admitFileTicket(w, r, ticket) {
		return
	}
	remote, status, err = s.remoteTicketAdapter(r.Context(), ticket, true)
	if err != nil {
		http.Error(w, http.StatusText(status), status)
		return
	}
	// Provider operations are bounded by the request; the file is never cached
	// in Nelvi's content-addressed store or counted as personal home storage.
	if err = remote.Write(r.Context(), ticket.ExternalPath, tmp, n, ticket.Overwrite); err != nil {
		http.Error(w, "remote storage rejected upload", http.StatusBadGateway)
		return
	}
	item := remotePublicFile(ticket.ExternalSourceID, filestore.RemoteEntry{Path: ticket.ExternalPath, Name: ticket.Name, Kind: "file", Size: n}, false)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(item)
}
func (s *Server) handleRemoteDownload(w http.ResponseWriter, r *http.Request, ticket filetransfer.Ticket) {
	remote, status, err := s.remoteTicketAdapter(r.Context(), ticket, false)
	if err != nil {
		http.Error(w, http.StatusText(status), status)
		return
	}
	if _, err = filestore.CleanRemotePath(ticket.ExternalPath); err != nil {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	body, err := remote.Open(r.Context(), ticket.ExternalPath)
	if err != nil {
		http.Error(w, "remote file unavailable", http.StatusBadGateway)
		return
	}
	defer body.Close()
	contentType := ticket.MIME
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	if disposition := mime.FormatMediaType("attachment", map[string]string{"filename": ticket.Name}); disposition != "" {
		w.Header().Set("Content-Disposition", disposition)
	}
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, body)
	}
}
