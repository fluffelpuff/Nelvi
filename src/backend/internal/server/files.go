package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"nelvi/internal/authz"
	"nelvi/internal/filestore"
	"nelvi/internal/protocol"
	"nelvi/internal/statebackend"
	"nelvi/internal/store"
)

func (s *Server) dispatchFiles(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	original := rc.Context
	rc.Context = s.fileWorkspaceContext(original, rc.client, user)
	defer func() { rc.Context = original }()
	request := rc.request
	if result, handled := s.dispatchStorageQuotas(rc, user); handled {
		return result, true
	}
	if result, handled := s.dispatchExternalFiles(rc, user); handled {
		return result, true
	}
	if request.Method == "files.list" {
		var groupInput struct{ Scope, SourceID, Path string }
		if err := decode(request.Params, &groupInput); err == nil && isStorageGroupScope(groupInput.Scope) {
			permissionAuthority1, permissionAuthorityErr1 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
			if permissionAuthorityErr1 != nil {
				return immediate(stateFailure(rc.request.ID, permissionAuthorityErr1)), true
			}
			if !permissionAuthority1.Found {
				return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
			}
			user = permissionAuthority1.User
			if !authz.DecideSnapshot(permissionAuthority1, "nelvi.files.use").Allowed && !s.fileManageAllowed(rc.Context, permissionAuthority1) {
				return immediate(permissionDenied(request.ID, "nelvi.files.use")), true
			}
			if groupInput.Path != "" && groupInput.Path != "/" {
				return immediate(permissionDenied(request.ID, "nelvi.files.use")), true
			}
			children, ok, storageReadErr1 := s.storageGroupChildren(rc.Context, user, groupInput.SourceID)
			if storageReadErr1 != nil {
				return immediate(stateFailure(request.ID, storageReadErr1)), true
			}

			if !ok {
				return immediate(permissionDenied(request.ID, "nelvi.files.use")), true
			}
			return immediate(protocol.OK(request.ID, FileListView{Path: "/", DirectoryPath: "/", Scope: "storage-group", SourceID: groupInput.SourceID, Items: children, ViewerID: user.ID})), true
		}
	}
	switch request.Method {
	case "files.status":
		permissionAuthority2, permissionAuthorityErr2 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr2 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr2)), true
		}
		if !permissionAuthority2.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority2.User
		if !authz.DecideSnapshot(permissionAuthority2, "nelvi.files.use").Allowed && !s.fileManageAllowed(rc.Context, permissionAuthority2) {
			return immediate(permissionDenied(request.ID, "nelvi.files.use")), true
		}
		files, folders, bytes, storageReadErr1 := s.store.FileCountsForOrganization(rc.Context, user.OrganizationID)
		if storageReadErr1 != nil {
			return immediate(stateFailure(request.ID, storageReadErr1)), true
		}

		quota, readErr := s.personalQuotaSummary(rc.Context, user)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		return immediate(protocol.OK(request.ID, FileStatusView{Files: files, Folders: folders, Bytes: bytes, Quota: quota, MaxUploadBytes: s.cfg.FilesMaxUploadBytes, TransferTTLMs: s.cfg.FilesTransferTTL.Milliseconds(), TempTTLMs: s.cfg.FilesTempTTL.Milliseconds(), Backend: s.fileBlobs.Backend()})), true
	case "files.roots":
		permissionAuthority3, permissionAuthorityErr3 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr3 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr3)), true
		}
		if !permissionAuthority3.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority3.User
		if !authz.DecideSnapshot(permissionAuthority3, "nelvi.files.use").Allowed && !s.fileManageAllowed(rc.Context, permissionAuthority3) {
			return immediate(permissionDenied(request.ID, "nelvi.files.use")), true
		}
		roots := []map[string]any{{"scope": "user", "path": "/", "label": "Meine Dateien"}, {"scope": "temp", "path": "/", "label": "Temporär"}}
		if appBundle := s.requestAppBundle(request); appBundle != "" {
			roots = append(roots, map[string]any{"scope": "bundle", "path": "/", "label": "App-Dateien", "bundleId": appBundle})
		}
		permissionAuthority4, permissionAuthorityErr4 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr4 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr4)), true
		}
		if !permissionAuthority4.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority4.User
		if authz.DecideSnapshot(permissionAuthority4, "nelvi.files.share").Allowed || s.fileManageAllowed(rc.Context, permissionAuthority4) {
			roots = append(roots, map[string]any{"scope": "shared", "path": "/", "label": "Geteilt"})
		}
		if !s.isConsumerWorkspace(rc.Context) && technicalAdmin(user) {
			roots = append(roots, map[string]any{"scope": "system", "path": "/", "label": "System"})
		}
		groups := append(append([]string(nil), user.OrganizationGroupIDs...), user.GlobalGroupIDs...)
		groups = append(groups, user.GroupIDs...)
		storageRead2, storageReadErr2 := s.store.AccessibleStorage(rc.Context, user.OrganizationID, user.ID, groups)
		if storageReadErr2 != nil {
			return immediate(stateFailure(request.ID, storageReadErr2)), true
		}
		for _, source := range storageRead2 {
			if !supportedRemoteProvider(source.Provider) {
				continue
			}
			roots = append(roots, map[string]any{"scope": "external", "path": "/", "sourceId": source.ID, "label": source.Name})
		}
		storageRead3, storageReadErr3 := s.accessibleStorageGroups(rc.Context, user)
		if storageReadErr3 != nil {
			return immediate(stateFailure(request.ID, storageReadErr3)), true
		}
		for _, group := range storageRead3 {
			roots = append(roots, map[string]any{"scope": "storage-group", "path": "/", "sourceId": group.ID, "label": group.Name})
		}
		return immediate(protocol.OK(request.ID, map[string]any{"items": roots})), true
	case "files.list":
		var in struct{ Scope, Path, BundleID, AddonID, View string }
		if err := decode(request.Params, &in); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		if normalizedScope := strings.ToLower(strings.TrimSpace(in.Scope)); normalizedScope == "" || normalizedScope == store.FileScopeUser {
			if err := s.ensureDefaultUserFolders(rc.Context, request, user); err != nil {
				return immediate(fileError(request.ID, err)), true
			}
		}
		canonical, _, err := s.resolveFilePath(rc.Context, request, user, in.Scope, in.Path, in.BundleID, in.AddonID, false)
		if err != nil {
			return immediate(fileError(request.ID, err)), true
		}
		items, storageReadErr2 := s.store.ListFiles(rc.Context, canonical)
		if storageReadErr2 != nil {
			return immediate(stateFailure(request.ID, storageReadErr2)), true
		}

		var folderNames userFolderNames
		displayPath := strings.TrimSpace(in.Path)
		if displayPath == "" {
			displayPath = "/"
		}
		if strings.EqualFold(strings.TrimSpace(in.Scope), store.FileScopeUser) || strings.TrimSpace(in.Scope) == "" {
			root := "/organizations/" + user.OrganizationID + "/users/" + user.ID
			locale, localeErr := s.resolveLocale(rc.Context, user, requestLocale(request))
			if localeErr != nil {
				return immediate(stateFailure(request.ID, localeErr)), true
			}
			if canonical == root {
				folderNames = localizedUserFolderNames(items, locale)
			} else {
				var folderReadErr error
				folderNames, folderReadErr = s.userFolderNames(rc.Context, user, locale)
				if folderReadErr != nil {
					return immediate(stateFailure(request.ID, folderReadErr)), true
				}
			}
			displayPath = folderNames.displayPath(strings.TrimPrefix(canonical, root))
		}
		visible := make([]FileView, 0, len(items))
		sharedRoot := strings.EqualFold(strings.TrimSpace(in.Scope), store.FileScopeShared) && strings.Trim(strings.TrimSpace(in.Path), "/") == ""
		// Add explicitly granted files from personal directories to the shared
		// virtual root. Never reveal or traverse those personal directories.
		if sharedRoot {
			seen := make(map[string]bool, len(items))
			for _, item := range items {
				seen[item.ID] = true
			}
			storageRead3, storageReadErr3 := s.store.ListFileShares(rc.Context, user.OrganizationID)
			if storageReadErr3 != nil {
				return immediate(stateFailure(request.ID, storageReadErr3)), true
			}
			for _, item := range storageRead3 {
				if !seen[item.ID] {
					items = append(items, item)
				}
			}
		}
		view := strings.ToLower(strings.TrimSpace(in.View))
		for _, item := range items {
			if sharedRoot {
				switch view {
				case "by-me":
					if item.OwnerID != user.ID {
						continue
					}
				case "with-me":
					var fileCondition1 bool
					var fileReadErr1 error
					fileCondition1 = item.OwnerID == user.ID
					if !fileCondition1 {
						fileCondition1, fileReadErr1 = s.inheritedFileGrantAllows(rc.Context, user, item, "read")
						if fileReadErr1 != nil {
							return immediate(stateFailure(request.ID, fileReadErr1)), true
						}
						fileCondition1 = !fileCondition1
					}
					if fileCondition1 {
						continue
					}
				}
			}
			var fileCondition2 bool
			var fileReadErr2 error
			fileCondition2, fileReadErr2 = s.canReadFile(rc.Context, request, user, item)
			if fileReadErr2 != nil {
				return immediate(stateFailure(request.ID, fileReadErr2)), true
			}
			if fileCondition2 {
				value := publicFile(item)
				if folderNames != nil && isDefaultUserFolder(item) {
					value.DisplayName = folderNames.display(item.Name)
				}
				// A shared recipient never inherits delete/move rights from
				// mere write access to the contents.
				permissionAuthority5, permissionAuthorityErr5 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
				if permissionAuthorityErr5 != nil {
					return immediate(stateFailure(rc.request.ID, permissionAuthorityErr5)), true
				}
				if !permissionAuthority5.Found {
					return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
				}
				user = permissionAuthority5.User
				if item.OwnerID != user.ID && !(!s.isConsumerWorkspace(rc.Context) && technicalAdmin(user)) && !s.fileManageAllowed(rc.Context, permissionAuthority5) {
					value.CanMove = false
					value.CanDelete = false
				}
				visible = append(visible, value)
			}
		}
		permissionAuthority6, permissionAuthorityErr6 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr6 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr6)), true
		}
		if !permissionAuthority6.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority6.User
		sortFileViews(visible)
		return immediate(protocol.OK(request.ID, FileListView{
			Path: canonical, DirectoryPath: canonical, DisplayPath: displayPath, Items: visible, Live: true,
			ViewerID: user.ID, ViewerGroups: append([]string(nil), user.GroupIDs...),
			ViewerCanManageFiles: (!s.isConsumerWorkspace(rc.Context) && technicalAdmin(user)) || s.fileManageAllowed(rc.Context, permissionAuthority6),
			ViewerCanShareFiles:  authz.DecideSnapshot(permissionAuthority6, "nelvi.files.share").Allowed || s.fileManageAllowed(rc.Context, permissionAuthority6),
		})), true
	case "files.shared.children":
		// Browse a granted folder by immutable ID rather than exposing the owner's
		// private /users/... path in a freely client-controlled files.list scope.
		var in struct{ FolderID string }
		if err := decode(request.Params, &in); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		parent, ok, storageReadErr4 := s.store.FileByID(rc.Context, strings.TrimSpace(in.FolderID))
		if storageReadErr4 != nil {
			return immediate(stateFailure(request.ID, storageReadErr4)), true
		}

		var fileCondition3 bool
		var fileReadErr3 error
		fileCondition3 = !ok || parent.Kind != store.FileKindFolder || (parent.Scope != store.FileScopeUser && parent.Scope != store.FileScopeShared)
		if !fileCondition3 {
			fileCondition3, fileReadErr3 = s.canReadFile(rc.Context, request, user, parent)
			if fileReadErr3 != nil {
				return immediate(stateFailure(request.ID, fileReadErr3)), true
			}
			fileCondition3 = !fileCondition3
		}
		if fileCondition3 {
			return immediate(permissionDenied(request.ID, "nelvi.files.use")), true
		}
		visible := make([]FileView, 0)
		storageRead5, storageReadErr5 := s.store.ListFiles(rc.Context, parent.Path)
		if storageReadErr5 != nil {
			return immediate(stateFailure(request.ID, storageReadErr5)), true
		}
		for _, child := range storageRead5 {
			var fileCondition4 bool
			var fileReadErr4 error
			fileCondition4 = child.OrganizationID != parent.OrganizationID || child.OwnerID != parent.OwnerID || child.Scope != parent.Scope
			if !fileCondition4 {
				fileCondition4, fileReadErr4 = s.canReadFile(rc.Context, request, user, child)
				if fileReadErr4 != nil {
					return immediate(stateFailure(request.ID, fileReadErr4)), true
				}
				fileCondition4 = !fileCondition4
			}
			if fileCondition4 {
				continue
			}
			value := publicFile(child)
			permissionAuthority7, permissionAuthorityErr7 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
			if permissionAuthorityErr7 != nil {
				return immediate(stateFailure(rc.request.ID, permissionAuthorityErr7)), true
			}
			if !permissionAuthority7.Found {
				return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
			}
			user = permissionAuthority7.User
			if child.OwnerID != user.ID && !(!s.isConsumerWorkspace(rc.Context) && technicalAdmin(user)) && !s.fileManageAllowed(rc.Context, permissionAuthority7) {
				value.CanMove = false
				value.CanDelete = false
			}
			visible = append(visible, value)
		}
		permissionAuthority8, permissionAuthorityErr8 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr8 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr8)), true
		}
		if !permissionAuthority8.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority8.User
		return immediate(protocol.OK(request.ID, FileListView{Items: visible, FolderID: parent.ID, Path: parent.Path,
			ViewerID: user.ID, ViewerGroups: append([]string(nil), user.GroupIDs...),
			ViewerCanManageFiles: (!s.isConsumerWorkspace(rc.Context) && technicalAdmin(user)) || s.fileManageAllowed(rc.Context, permissionAuthority8),
			ViewerCanShareFiles:  authz.DecideSnapshot(permissionAuthority8, "nelvi.files.share").Allowed || s.fileManageAllowed(rc.Context, permissionAuthority8)})), true
	case "files.archive.list":
		var in struct{ ID string }
		if err := decode(request.Params, &in); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		item, ok, storageReadErr6 := s.store.FileByID(rc.Context, strings.TrimSpace(in.ID))
		if storageReadErr6 != nil {
			return immediate(stateFailure(request.ID, storageReadErr6)), true
		}

		if !ok || item.Kind != store.FileKindFile {
			return immediate(notFound(request.ID, "FILE_NOT_FOUND", "ZIP-Datei wurde nicht gefunden")), true
		}
		var fileCondition5 bool
		var fileReadErr5 error
		fileCondition5, fileReadErr5 = s.canReadFile(rc.Context, request, user, item)
		if fileReadErr5 != nil {
			return immediate(stateFailure(request.ID, fileReadErr5)), true
		}
		fileCondition5 = !fileCondition5
		if fileCondition5 {
			return immediate(permissionDenied(request.ID, "nelvi.files.use")), true
		}
		if !isZipFile(item.Name, item.MIME) {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "FILE_NOT_ARCHIVE", Message: "Die ausgewählte Datei ist kein unterstütztes ZIP-Archiv.", Category: "validation", Retryable: false})), true
		}
		const maxArchiveInspectBytes int64 = 64 << 20
		if item.Size <= 0 || item.Size > maxArchiveInspectBytes {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "FILE_ARCHIVE_SIZE_LIMIT", Message: "ZIP-Archive können bis zu 64 MiB groß sein, um ihren Inhalt direkt anzuzeigen.", Category: "validation", Retryable: false})), true
		}
		blob, err := s.fileBlobs.Open(item.BlobKey)
		if err != nil {
			return immediate(applicationError(request.ID, "FILE_ARCHIVE_READ_FAILED", err)), true
		}
		data, readErr := io.ReadAll(io.LimitReader(blob, maxArchiveInspectBytes+1))
		closeErr := blob.Close()
		if readErr != nil {
			return immediate(applicationError(request.ID, "FILE_ARCHIVE_READ_FAILED", readErr)), true
		}
		if closeErr != nil {
			return immediate(applicationError(request.ID, "FILE_ARCHIVE_READ_FAILED", closeErr)), true
		}
		if int64(len(data)) > maxArchiveInspectBytes {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "FILE_ARCHIVE_SIZE_LIMIT", Message: "ZIP-Archive können bis zu 64 MiB groß sein, um ihren Inhalt direkt anzuzeigen.", Category: "validation", Retryable: false})), true
		}
		archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "FILE_ARCHIVE_INVALID", Message: "Das ZIP-Archiv ist beschädigt oder ungültig.", Category: "validation", Retryable: false})), true
		}
		const maxArchiveEntries = 5000
		entries := make([]ArchiveEntryView, 0, min(len(archive.File), maxArchiveEntries))
		truncated := false
		for _, entry := range archive.File {
			if len(entries) >= maxArchiveEntries {
				truncated = true
				break
			}
			name := strings.ReplaceAll(entry.Name, "\\", "/")
			clean := path.Clean(name)
			if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
				continue
			}
			kind := store.FileKindFile
			if entry.FileInfo().IsDir() || strings.HasSuffix(name, "/") {
				kind = store.FileKindFolder
			}
			ext := strings.ToLower(path.Ext(clean))
			contentType := mime.TypeByExtension(ext)
			if ext == ".md" || ext == ".markdown" {
				contentType = "text/markdown"
			}
			if contentType == "" {
				contentType = "application/octet-stream"
			}
			size := entry.UncompressedSize64
			if size > 9007199254740991 {
				size = 9007199254740991
			}
			compressed := entry.CompressedSize64
			if compressed > 9007199254740991 {
				compressed = 9007199254740991
			}
			entries = append(entries, ArchiveEntryView{Name: clean, Kind: kind, Size: size, CompressedSize: compressed, MIME: contentType})
		}
		return immediate(protocol.OK(request.ID, ArchiveListView{ArchiveID: item.ID, ArchiveName: item.Name, Items: entries, ItemCount: len(entries), Truncated: truncated})), true
	case "files.stat":
		var in struct{ ID, Scope, Path, BundleID, AddonID string }
		if err := decode(request.Params, &in); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		item, ok, storageReadErr7 := s.lookupFile(rc.Context, request, user, in.ID, in.Scope, in.Path, in.BundleID, in.AddonID)
		if storageReadErr7 != nil {
			return immediate(stateFailure(request.ID, storageReadErr7)), true
		}

		if !ok {
			return immediate(notFound(request.ID, "FILE_NOT_FOUND", "Datei oder Ordner wurde nicht gefunden")), true
		}
		var fileCondition6 bool
		var fileReadErr6 error
		fileCondition6, fileReadErr6 = s.canReadFile(rc.Context, request, user, item)
		if fileReadErr6 != nil {
			return immediate(stateFailure(request.ID, fileReadErr6)), true
		}
		fileCondition6 = !fileCondition6
		if fileCondition6 {
			return immediate(permissionDenied(request.ID, "nelvi.files.use")), true
		}
		return immediate(protocol.OK(request.ID, publicFile(item))), true
	case "files.folder.create":
		var in struct{ Scope, Path, ParentPath, Name, BundleID, AddonID string }
		if err := decode(request.Params, &in); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		targetPath := in.Path
		if strings.TrimSpace(targetPath) == "" && strings.TrimSpace(in.Name) != "" {
			targetPath = path.Join("/", strings.Trim(in.ParentPath, "/"), strings.Trim(in.Name, "/"))
		}
		canonical, ctx, err := s.resolveFilePath(rc.Context, request, user, in.Scope, targetPath, in.BundleID, in.AddonID, true)
		if err != nil {
			return immediate(fileError(request.ID, err)), true
		}
		parent := path.Dir(canonical)
		if parent == "." {
			parent = "/"
		}
		item, err := s.createFileFolder(rc.Context, store.FileCreateInput{OrganizationID: user.OrganizationID, Kind: store.FileKindFolder, Name: path.Base(canonical), Path: canonical, ParentPath: parent, Scope: ctx.scope, OwnerID: user.ID, OwnerUsername: user.Username, BundleID: ctx.bundleID, AddonID: ctx.addonID, Temporary: ctx.temporary, ExpiresAt: ctx.expiresAt})
		if err != nil {
			return immediate(fileError(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, publicFile(item))), true
	case "files.upload.create":
		var in struct {
			ID, Scope, Path, BundleID, AddonID, SHA256 string
			Size                                       int64
			Overwrite                                  bool
			ExpectedVersion                            int
		}
		if err := decode(request.Params, &in); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		if in.Size < 0 || in.Size > s.cfg.FilesMaxUploadBytes {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "FILE_SIZE_INVALID", Message: "Dateigröße überschreitet das konfigurierte Limit.", Category: "validation", Retryable: false})), true
		}
		// An explicitly shared file may live in someone else's personal
		// directory. Its ID is the only allowed write target, never a client-
		// supplied owner path. Recheck version and access on atomic commit.
		if strings.TrimSpace(in.ID) != "" {
			item, ok, storageReadErr8 := s.store.FileByID(rc.Context, strings.TrimSpace(in.ID))
			if storageReadErr8 != nil {
				return immediate(stateFailure(request.ID, storageReadErr8)), true
			}

			if !ok || item.Kind != store.FileKindFile {
				return immediate(notFound(request.ID, "FILE_NOT_FOUND", "Datei wurde nicht gefunden")), true
			}
			if !in.Overwrite || in.ExpectedVersion < 1 || in.ExpectedVersion != item.Version {
				return immediate(fileError(request.ID, store.ErrFileVersionConflict)), true
			}
			var fileCondition7 bool
			var fileReadErr7 error
			fileCondition7, fileReadErr7 = s.canWriteFile(rc.Context, request, user, item)
			if fileReadErr7 != nil {
				return immediate(stateFailure(request.ID, fileReadErr7)), true
			}
			fileCondition7 = !fileCondition7
			if fileCondition7 {
				return immediate(permissionDenied(request.ID, "nelvi.files.use")), true
			}
			sharedWriterID := ""
			permissionAuthority9, permissionAuthorityErr9 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
			if permissionAuthorityErr9 != nil {
				return immediate(stateFailure(rc.request.ID, permissionAuthorityErr9)), true
			}
			if !permissionAuthority9.Found {
				return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
			}
			user = permissionAuthority9.User
			if item.OwnerID != user.ID && !(!s.isConsumerWorkspace(rc.Context) && technicalAdmin(user)) && !s.fileManageAllowed(rc.Context, permissionAuthority9) {
				sharedWriterID = user.ID
			}
			result, err := s.createFileUploadTicket(rc.Context, fileUploadTicketInput{
				File: store.FileCreateInput{OrganizationID: item.OrganizationID, Kind: store.FileKindFile, Name: item.Name,
					Path: item.Path, ParentPath: item.ParentPath, Scope: item.Scope, OwnerID: item.OwnerID,
					OwnerUsername: item.OwnerUsername, BundleID: item.BundleID, AddonID: item.AddonID,
					Temporary: item.Temporary, Size: in.Size},
				ExpectedSHA256: in.SHA256, Overwrite: true, ReplaceFileID: item.ID,
				ExpectedVersion: item.Version, ShareWriterID: sharedWriterID,
			})
			if err != nil {
				return immediate(fileError(request.ID, err)), true
			}
			return immediate(protocol.OK(request.ID, result)), true
		}
		canonical, ctx, err := s.resolveFilePath(rc.Context, request, user, in.Scope, in.Path, in.BundleID, in.AddonID, true)
		if err != nil {
			return immediate(fileError(request.ID, err)), true
		}
		replaceFileID := ""
		old, ok, storageReadErr9 := s.store.FileByPath(rc.Context, canonical)
		if storageReadErr9 != nil {
			return immediate(stateFailure(request.ID, storageReadErr9)), true
		}

		if ok && !in.Overwrite {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "FILE_EXISTS", Message: "Unter diesem Pfad existiert bereits eine Datei oder ein Ordner.", Category: "conflict", Retryable: false})), true
		} else if ok {
			if old.Kind != store.FileKindFile {
				return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "FILE_EXISTS", Message: "Unter diesem Pfad existiert bereits ein Ordner.", Category: "conflict", Retryable: false})), true
			}
			var fileCondition8 bool
			var fileReadErr8 error
			fileCondition8, fileReadErr8 = s.canWriteFile(rc.Context, request, user, old)
			if fileReadErr8 != nil {
				return immediate(stateFailure(request.ID, fileReadErr8)), true
			}
			fileCondition8 = !fileCondition8
			if fileCondition8 {
				return immediate(permissionDenied(request.ID, "nelvi.files.use")), true
			}
			replaceFileID = old.ID
		}
		parent := path.Dir(canonical)
		if parent == "." {
			parent = "/"
		}
		result, err := s.createFileUploadTicket(rc.Context, fileUploadTicketInput{
			File:           store.FileCreateInput{OrganizationID: user.OrganizationID, Kind: store.FileKindFile, Name: path.Base(canonical), Path: canonical, ParentPath: parent, Scope: ctx.scope, OwnerID: user.ID, OwnerUsername: user.Username, BundleID: ctx.bundleID, AddonID: ctx.addonID, Temporary: ctx.temporary, Size: in.Size},
			ExpectedSHA256: in.SHA256, Overwrite: in.Overwrite, ReplaceFileID: replaceFileID,
		})
		if err != nil {
			if errors.Is(err, errFileUploadSizeInvalid) {
				return immediate(failureResponse(request.ID, protocol.Error{Code: "FILE_SIZE_INVALID", Message: err.Error(), Category: "validation", Retryable: false}, err)), true
			}
			if errors.Is(err, errFileUploadSHA256Invalid) {
				return immediate(failureResponse(request.ID, protocol.Error{Code: "FILE_SHA256_INVALID", Message: err.Error(), Category: "validation", Retryable: false}, err)), true
			}
			if errors.Is(err, store.ErrFileInvalid) || errors.Is(err, store.ErrStorageQuota) || errors.Is(err, store.ErrFileReservation) {
				return immediate(fileError(request.ID, err)), true
			}
			return immediate(applicationError(request.ID, "FILE_TRANSFER_CREATE_FAILED", err)), true
		}
		return immediate(protocol.OK(request.ID, result)), true
	case "files.download.create":
		var in struct {
			ID      string
			Version int
		}
		if err := decode(request.Params, &in); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		item, ok, storageReadErr10 := s.store.FileByID(rc.Context, in.ID)
		if storageReadErr10 != nil {
			return immediate(stateFailure(request.ID, storageReadErr10)), true
		}

		if !ok || item.Kind != store.FileKindFile {
			return immediate(notFound(request.ID, "FILE_NOT_FOUND", "Datei wurde nicht gefunden")), true
		}
		var fileCondition9 bool
		var fileReadErr9 error
		fileCondition9, fileReadErr9 = s.canReadFile(rc.Context, request, user, item)
		if fileReadErr9 != nil {
			return immediate(stateFailure(request.ID, fileReadErr9)), true
		}
		fileCondition9 = !fileCondition9
		if fileCondition9 {
			return immediate(permissionDenied(request.ID, "nelvi.files.use")), true
		}
		result, err := s.createFileDownloadTicket(rc.Context, item, in.Version, user.ID)
		if err != nil {
			if errors.Is(err, store.ErrFileNotFound) {
				return immediate(notFound(request.ID, "FILE_VERSION_NOT_FOUND", "Dateiversion wurde nicht gefunden")), true
			}
			return immediate(applicationError(request.ID, "FILE_TRANSFER_CREATE_FAILED", err)), true
		}
		return immediate(protocol.OK(request.ID, result)), true
	case "files.delete":
		var in struct{ ID string }
		if err := decode(request.Params, &in); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		item, ok, storageReadErr11 := s.store.FileByID(rc.Context, in.ID)
		if storageReadErr11 != nil {
			return immediate(stateFailure(request.ID, storageReadErr11)), true
		}

		if !ok {
			return immediate(notFound(request.ID, "FILE_NOT_FOUND", "Datei oder Ordner wurde nicht gefunden")), true
		}
		if isDefaultUserFolder(item) {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "FILE_DEFAULT_FOLDER_PROTECTED", Message: "Standardordner können nicht gelöscht werden.", Category: "permission", Retryable: false})), true
		}
		var fileCondition10 bool
		var fileReadErr10 error
		permissionAuthority10, permissionAuthorityErr10 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr10 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr10)), true
		}
		if !permissionAuthority10.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority10.User
		fileCondition10 = (item.Scope == store.FileScopeUser && item.OwnerID != user.ID && !(!s.isConsumerWorkspace(rc.Context) && technicalAdmin(user)) && !s.fileManageAllowed(rc.Context, permissionAuthority10))
		if !fileCondition10 {
			fileCondition10, fileReadErr10 = s.canWriteFile(rc.Context, request, user, item)
			if fileReadErr10 != nil {
				return immediate(stateFailure(request.ID, fileReadErr10)), true
			}
			fileCondition10 = !fileCondition10
		}
		if fileCondition10 {
			return immediate(permissionDenied(request.ID, "nelvi.files.use")), true
		}
		result, err := s.deleteFileRecord(rc.Context, item)
		if err != nil {
			return immediate(fileError(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, result)), true
	case "files.copy":
		var in struct{ ID, Path string }
		if err := decode(request.Params, &in); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		item, ok, storageReadErr12 := s.store.FileByID(rc.Context, in.ID)
		if storageReadErr12 != nil {
			return immediate(stateFailure(request.ID, storageReadErr12)), true
		}

		var fileCondition11 bool
		var fileReadErr11 error
		fileCondition11 = !ok || item.Kind != store.FileKindFile || item.Scope != store.FileScopeUser
		if !fileCondition11 {
			fileCondition11, fileReadErr11 = s.canReadFile(rc.Context, request, user, item)
			if fileReadErr11 != nil {
				return immediate(stateFailure(request.ID, fileReadErr11)), true
			}
			fileCondition11 = !fileCondition11
		}
		if fileCondition11 {
			return immediate(permissionDenied(request.ID, "nelvi.files.use")), true
		}
		canonical, ctx, err := s.resolveFilePath(rc.Context, request, user, store.FileScopeUser, in.Path, "", "", true)
		if err != nil {
			return immediate(fileError(request.ID, err)), true
		}
		copyInput := store.FileCreateInput{
			OrganizationID: user.OrganizationID, Kind: store.FileKindFile, Name: path.Base(canonical),
			Path: canonical, ParentPath: path.Dir(canonical), Scope: ctx.scope,
			OwnerID: user.ID, OwnerUsername: user.Username, Size: item.Size,
			SHA256: item.SHA256, BlobKey: item.BlobKey, MIME: item.MIME,
		}
		// A copy references the immutable blob and goes through the same durable
		// reservation, quota accounting and publication as an ordinary upload.
		reservation, err := s.store.ReserveFileUpload(rc.Context, copyInput, false, "", s.cfg.FilesMaxVersions,
			time.Now().UTC().Add(s.cfg.FilesTransferTTL), s.cfg.FilesUserQuotaBytes, s.cfg.FilesBundleQuotaBytes)
		if err != nil {
			return immediate(fileError(request.ID, err)), true
		}
		defer func() {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := s.store.ReleaseFileReservation(cleanupCtx, reservation); err != nil {
				s.observeDependency("persistence", err)
			}
		}()
		// The original metadata may have been removed before this reservation
		// was created. Verify the immutable object while GC is fenced.
		blob, err := s.fileBlobs.Open(copyInput.BlobKey)
		if err != nil {
			return immediate(fileError(request.ID, err)), true
		}
		if err := blob.Close(); err != nil {
			return immediate(fileError(request.ID, err)), true
		}
		copied, _, err := s.store.CommitReservedFile(rc.Context, reservation, copyInput,
			s.cfg.FilesMaxVersions, s.cfg.FilesUserQuotaBytes, s.cfg.FilesBundleQuotaBytes)
		if err != nil {
			return immediate(fileError(request.ID, err)), true
		}
		s.flushOutbox()
		return immediate(protocol.OK(request.ID, publicFile(copied))), true
	case "files.move":
		var in struct{ ID, Path string }
		if err := decode(request.Params, &in); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		item, ok, storageReadErr13 := s.store.FileByID(rc.Context, in.ID)
		if storageReadErr13 != nil {
			return immediate(stateFailure(request.ID, storageReadErr13)), true
		}

		if !ok {
			return immediate(notFound(request.ID, "FILE_NOT_FOUND", "Datei oder Ordner wurde nicht gefunden")), true
		}
		if isDefaultUserFolder(item) {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "FILE_DEFAULT_FOLDER_PROTECTED", Message: "Standardordner können nicht verschoben werden.", Category: "permission", Retryable: false})), true
		}
		var fileCondition12 bool
		var fileReadErr12 error
		permissionAuthority11, permissionAuthorityErr11 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr11 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr11)), true
		}
		if !permissionAuthority11.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority11.User
		fileCondition12 = (item.Scope == store.FileScopeUser && item.OwnerID != user.ID && !(!s.isConsumerWorkspace(rc.Context) && technicalAdmin(user)) && !s.fileManageAllowed(rc.Context, permissionAuthority11))
		if !fileCondition12 {
			fileCondition12, fileReadErr12 = s.canWriteFile(rc.Context, request, user, item)
			if fileReadErr12 != nil {
				return immediate(stateFailure(request.ID, fileReadErr12)), true
			}
			fileCondition12 = !fileCondition12
		}
		if fileCondition12 {
			return immediate(permissionDenied(request.ID, "nelvi.files.use")), true
		}
		canonical, ctx, err := s.resolveFilePath(rc.Context, request, user, item.Scope, in.Path, item.BundleID, item.AddonID, true)
		if err != nil {
			return immediate(fileError(request.ID, err)), true
		}
		if ctx.scope != item.Scope || ctx.bundleID != item.BundleID || ctx.addonID != item.AddonID {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "FILE_SCOPE_CHANGE_DENIED", Message: "Verschieben zwischen Scopes ist in File Service v1 nicht erlaubt.", Category: "permission", Retryable: false})), true
		}
		moved, err := s.moveFileRecord(rc.Context, item, canonical)
		if err != nil {
			return immediate(fileError(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, publicFile(moved))), true
	case "files.shares.targets":
		permissionAuthority12, permissionAuthorityErr12 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr12 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr12)), true
		}
		if !permissionAuthority12.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority12.User
		if !authz.DecideSnapshot(permissionAuthority12, "nelvi.files.share").Allowed && !s.fileManageAllowed(rc.Context, permissionAuthority12) {
			return immediate(permissionDenied(request.ID, "nelvi.files.share")), true
		}
		targets := make([]ShareTargetView, 0)
		assignments, readErr := s.store.ListOrganizationAssignments(rc.Context, user.OrganizationID)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		for _, assignment := range assignments {
			if !assignment.Enabled || assignment.UserID == user.ID {
				continue
			}
			target, ok, identityErr := s.store.UserByID(rc.Context, assignment.UserID)
			if identityErr != nil {
				return immediate(stateFailure(request.ID, identityErr)), true
			}
			if !ok || !target.Enabled || target.Kind == store.PrincipalService || target.Kind == store.PrincipalComposeVisitor {
				continue
			}
			name := target.DisplayName
			if name == "" {
				name = target.Username
			}
			targets = append(targets, ShareTargetView{ID: "user:" + target.ID, Name: name + " (Benutzer)", Kind: "user"})
		}
		groups, readErr := s.store.ListOrganizationGroups(rc.Context, user.OrganizationID)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		for _, group := range groups {
			if group.ID == "nelvi-users" || group.ID == "nelvi-administrators" {
				continue
			}
			targets = append(targets, ShareTargetView{ID: "group:" + group.ID, Name: group.Name + " (Gruppe)", Kind: "group"})
		}
		return immediate(protocol.OK(request.ID, ShareTargetListView{Items: targets})), true
	case "files.shares.set":
		var in struct{ ID, Recipient, Mode string }
		if err := decode(request.Params, &in); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		item, ok, storageReadErr14 := s.store.FileByID(rc.Context, strings.TrimSpace(in.ID))
		if storageReadErr14 != nil {
			return immediate(stateFailure(request.ID, storageReadErr14)), true
		}

		if !ok {
			return immediate(notFound(request.ID, "FILE_NOT_FOUND", "Datei wurde nicht gefunden")), true
		}
		if (item.Kind != store.FileKindFile && item.Kind != store.FileKindFolder) || (item.Scope != store.FileScopeUser && item.Scope != store.FileScopeShared) {
			return immediate(fileError(request.ID, store.ErrFileInvalid)), true
		}
		canShare, shareErr := s.canShareFile(rc.Context, user, item)
		if shareErr != nil {
			return immediate(stateFailure(request.ID, shareErr)), true
		}
		if !canShare {
			return immediate(permissionDenied(request.ID, "nelvi.files.share")), true
		}
		mode := strings.ToLower(strings.TrimSpace(in.Mode))
		if mode != "read" && mode != "write" && mode != "remove" {
			return immediate(invalidParams(request.ID, errors.New("mode must be read, write or remove"))), true
		}
		parts := strings.SplitN(strings.TrimSpace(in.Recipient), ":", 2)
		if len(parts) != 2 || (parts[0] != "user" && parts[0] != "group") || parts[1] == "" {
			return immediate(invalidParams(request.ID, errors.New("recipient must identify a user or organization group"))), true
		}
		if mode != "remove" {
			valid, err := s.validFileSharePrincipal(rc.Context, user.OrganizationID, parts[0], parts[1])
			if err != nil {
				return immediate(stateFailure(request.ID, err)), true
			}
			if (parts[0] == "user" && parts[1] == item.OwnerID) || !valid {
				return immediate(permissionDenied(request.ID, "nelvi.files.share")), true
			}
		}
		perms := []string{}
		if mode == "read" {
			perms = []string{"read"}
		}
		if mode == "write" {
			perms = []string{"read", "write"}
		}
		updated, err := s.store.ChangeFileGrant(rc.Context, item.ID, parts[0], parts[1], perms)
		if err != nil {
			return immediate(fileError(request.ID, err)), true
		}
		s.flushOutbox()
		return immediate(protocol.OK(request.ID, publicFile(updated))), true
	case "files.grants.set":
		var in struct {
			ID     string
			Grants []store.FileGrant `json:"grants"`
		}
		if err := decode(request.Params, &in); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		item, ok, storageReadErr15 := s.store.FileByID(rc.Context, in.ID)
		if storageReadErr15 != nil {
			return immediate(stateFailure(request.ID, storageReadErr15)), true
		}

		if !ok {
			return immediate(notFound(request.ID, "FILE_NOT_FOUND", "Datei oder Ordner wurde nicht gefunden")), true
		}
		canShare, shareErr := s.canShareFile(rc.Context, user, item)
		if shareErr != nil {
			return immediate(stateFailure(request.ID, shareErr)), true
		}
		if !canShare {
			return immediate(permissionDenied(request.ID, "nelvi.files.share")), true
		}
		for _, grant := range in.Grants {
			valid, err := s.validFileSharePrincipal(rc.Context, user.OrganizationID, grant.PrincipalType, grant.PrincipalID)
			if err != nil {
				return immediate(stateFailure(request.ID, err)), true
			}
			if !valid ||
				(grant.PrincipalType == "user" && grant.PrincipalID == item.OwnerID) {
				return immediate(permissionDenied(request.ID, "nelvi.files.share")), true
			}
			if len(grant.Permissions) == 0 {
				return immediate(fileError(request.ID, store.ErrFileInvalid)), true
			}
			for _, perm := range grant.Permissions {
				if perm != "read" && perm != "write" {
					return immediate(fileError(request.ID, store.ErrFileInvalid)), true
				}
			}
		}
		updated, err := s.store.SetFileGrants(rc.Context, item.ID, in.Grants)
		if err != nil {
			return immediate(fileError(request.ID, err)), true
		}
		s.flushOutbox()
		return immediate(protocol.OK(request.ID, publicFile(updated))), true
	case "files.versions.list":
		var in struct{ ID string }
		if err := decode(request.Params, &in); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		item, ok, storageReadErr16 := s.store.FileByID(rc.Context, in.ID)
		if storageReadErr16 != nil {
			return immediate(stateFailure(request.ID, storageReadErr16)), true
		}

		if !ok {
			return immediate(notFound(request.ID, "FILE_NOT_FOUND", "Datei wurde nicht gefunden")), true
		}
		var fileCondition13 bool
		var fileReadErr13 error
		fileCondition13, fileReadErr13 = s.canReadFile(rc.Context, request, user, item)
		if fileReadErr13 != nil {
			return immediate(stateFailure(request.ID, fileReadErr13)), true
		}
		fileCondition13 = !fileCondition13
		if fileCondition13 {
			return immediate(permissionDenied(request.ID, "nelvi.files.use")), true
		}
		result, err := s.fileVersionList(rc.Context, item)
		if err != nil {
			return immediate(fileError(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, result)), true
	case "files.versions.restore":
		var in struct {
			ID      string
			Version int
		}
		if err := decode(request.Params, &in); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		item, ok, storageReadErr17 := s.store.FileByID(rc.Context, in.ID)
		if storageReadErr17 != nil {
			return immediate(stateFailure(request.ID, storageReadErr17)), true
		}

		if !ok {
			return immediate(notFound(request.ID, "FILE_NOT_FOUND", "Datei wurde nicht gefunden")), true
		}
		var fileCondition14 bool
		var fileReadErr14 error
		fileCondition14, fileReadErr14 = s.canWriteFile(rc.Context, request, user, item)
		if fileReadErr14 != nil {
			return immediate(stateFailure(request.ID, fileReadErr14)), true
		}
		fileCondition14 = !fileCondition14
		if fileCondition14 {
			return immediate(permissionDenied(request.ID, "nelvi.files.use")), true
		}
		updated, err := s.restoreFileVersion(rc.Context, item, in.Version)
		if err != nil {
			return immediate(fileError(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, publicFile(updated))), true
	default:
		return dispatchResult{}, false
	}
}

func (s *Server) ensureDefaultUserFolders(readCtx context.Context, request protocol.Request, user store.PublicUser) error {
	root, ctx, err := s.resolveFilePath(readCtx, request, user, store.FileScopeUser, "/", "", "", false)
	if err != nil {
		return err
	}
	for _, folder := range standardUserFolders {
		name := folder.storage
		target := root + "/" + name
		_, ok, readErr := s.store.FileByPath(readCtx, target)
		if readErr != nil {
			return readErr
		}
		if ok {
			continue
		}
		_, err := s.store.CreateFolder(readCtx, store.FileCreateInput{OrganizationID: user.OrganizationID, Kind: store.FileKindFolder, Name: name, Path: target, ParentPath: root, Scope: ctx.scope, OwnerID: user.ID, OwnerUsername: user.Username})
		if err != nil && !errors.Is(err, store.ErrFileExists) {
			return err
		}
	}
	return nil
}

type resolvedFileContext struct {
	scope, bundleID, addonID string
	temporary                bool
	expiresAt                *time.Time
}

func (s *Server) resolveFilePath(readCtx context.Context, request protocol.Request, user store.PublicUser, scope, relative, bundleID, addonID string, write bool) (string, resolvedFileContext, error) {
	authority, authorityErr := s.store.AuthorizationSnapshot(readCtx, user.ID, user.OrganizationID, "")
	if authorityErr != nil {
		return "", resolvedFileContext{}, authorityErr
	}
	if !authority.Found {
		return "", resolvedFileContext{}, errors.New("file permission denied")
	}
	user = authority.User
	scope = strings.ToLower(strings.TrimSpace(scope))
	if scope == "" {
		scope = store.FileScopeUser
	}
	rel, err := cleanRelativeFilePath(relative)
	if err != nil {
		return "", resolvedFileContext{}, err
	}
	ctx := resolvedFileContext{scope: scope}
	if user.OrganizationID == "" && scope != store.FileScopeSystem {
		return "", ctx, errors.New("organization context is required")
	}
	orgPrefix := "/organizations/" + user.OrganizationID
	prefix := ""
	switch scope {
	case store.FileScopeUser:
		if !authz.DecideSnapshot(authority, "nelvi.files.use").Allowed && !s.fileManageAllowed(readCtx, authority) {
			return "", ctx, errors.New("file permission denied")
		}
		prefix = orgPrefix + "/users/" + user.ID
	case store.FileScopeTemp:
		if !authz.DecideSnapshot(authority, "nelvi.files.use").Allowed && !s.fileManageAllowed(readCtx, authority) {
			return "", ctx, errors.New("file permission denied")
		}
		prefix = orgPrefix + "/temp/" + user.ID
		ctx.temporary = true
		t := time.Now().UTC().Add(s.cfg.FilesTempTTL)
		ctx.expiresAt = &t
	case store.FileScopeBundle:
		appBundle := s.requestAppBundle(request)
		if appBundle != "" {
			bundleID = appBundle
		} else if !s.fileManageAllowed(readCtx, authority) {
			return "", ctx, errors.New("bundle file access requires app context")
		}
		bundleID = strings.TrimSpace(bundleID)
		if bundleID == "" {
			return "", ctx, errors.New("bundleId is required")
		}
		ctx.bundleID = bundleID
		prefix = orgPrefix + "/apps/" + bundleID
	case store.FileScopeAddon:
		if !s.fileManageAllowed(readCtx, authority) {
			return "", ctx, errors.New("addon file access is reserved for the core/addon runtime")
		}
		addonID = strings.TrimSpace(addonID)
		if addonID == "" {
			return "", ctx, errors.New("addonId is required")
		}
		ctx.addonID = addonID
		prefix = orgPrefix + "/addons/" + addonID
	case store.FileScopeShared:
		if write && !authz.DecideSnapshot(authority, "nelvi.files.share").Allowed && !s.fileManageAllowed(readCtx, authority) {
			return "", ctx, errors.New("shared file write requires nelvi.files.share")
		}
		prefix = orgPrefix + "/shared"
	case store.FileScopeSystem:
		if s.isConsumerWorkspace(readCtx) || !technicalAdmin(user) {
			return "", ctx, errors.New("system file access requires nelvi.files.manage")
		}
		prefix = "/system"
	default:
		return "", ctx, errors.New("unknown file scope")
	}
	if rel == "" {
		return prefix, ctx, nil
	}
	return prefix + "/" + rel, ctx, nil
}

func cleanRelativeFilePath(value string) (string, error) {
	value = strings.TrimSpace(strings.ReplaceAll(value, "\\", "/"))
	value = strings.Trim(value, "/")
	if value == "" {
		return "", nil
	}
	if len(value) > 1024 {
		return "", errors.New("file path is too long")
	}
	for _, part := range strings.Split(value, "/") {
		if part == "" || part == "." || part == ".." {
			return "", errors.New("invalid file path")
		}
		if len(part) > 255 {
			return "", errors.New("file name is too long")
		}
		for _, r := range part {
			if r < 32 || r == 127 {
				return "", errors.New("file path contains control characters")
			}
		}
	}
	cleaned := path.Clean(value)
	if cleaned == "." || strings.HasPrefix(cleaned, "../") {
		return "", errors.New("invalid file path")
	}
	return cleaned, nil
}

func (s *Server) requestAppBundle(request protocol.Request) string {
	if request.Context == nil || strings.TrimSpace(request.Context.AppID) == "" {
		return ""
	}
	appID := strings.TrimSpace(request.Context.AppID)
	if resolved, err := s.narStore.AppComponent(appID, true); err == nil {
		return resolved.BundleID
	}
	return ""
}
func (s *Server) lookupFile(readCtx context.Context, request protocol.Request, user store.PublicUser, id, scope, rel, bundleID, addonID string) (store.FileRecord, bool, error) {
	if strings.TrimSpace(id) != "" {
		return s.store.FileByID(readCtx, strings.TrimSpace(id))
	}
	canonical, _, err := s.resolveFilePath(readCtx, request, user, scope, rel, bundleID, addonID, false)
	if err != nil {
		if errors.Is(err, statebackend.ErrUnavailable) {
			return store.FileRecord{}, false, err
		}
		return store.FileRecord{}, false, nil
	}
	return s.store.FileByPath(readCtx, canonical)
}

func (s *Server) canReadFile(ctx context.Context, request protocol.Request, user store.PublicUser, item store.FileRecord) (bool, error) {
	return s.canFile(ctx, request, user, item, "read", false)
}
func (s *Server) canWriteFile(ctx context.Context, request protocol.Request, user store.PublicUser, item store.FileRecord) (bool, error) {
	return s.canFile(ctx, request, user, item, "write", false)
}
func (s *Server) canFile(ctx context.Context, request protocol.Request, user store.PublicUser, item store.FileRecord, action string, historical bool) (bool, error) {
	snapshot, chain, err := s.store.FileAuthorizationSnapshot(ctx, user.ID, user.OrganizationID, item, historical)
	if err != nil || !snapshot.Found || len(chain) == 0 {
		return false, err
	}
	user = snapshot.User
	item = chain[0]
	if item.Scope == store.FileScopeSystem {
		return !s.isConsumerWorkspace(ctx) && technicalAdmin(user), nil
	}
	if item.OrganizationID != "" && item.OrganizationID != user.OrganizationID {
		return false, nil
	}
	if !s.isConsumerWorkspace(ctx) && (technicalAdmin(user) || s.fileManageAllowed(ctx, snapshot)) {
		return true, nil
	}
	if !authz.DecideSnapshot(snapshot, "nelvi.files.use").Allowed {
		return false, nil
	}
	switch item.Scope {
	case store.FileScopeUser, store.FileScopeShared:
		if item.OwnerID == user.ID {
			return true, nil
		}
		return fileChainGrantAllows(user, chain, action), nil
	case store.FileScopeTemp:
		return item.OwnerID == user.ID, nil
	case store.FileScopeBundle:
		return s.requestAppBundle(request) == item.BundleID, nil
	default:
		return false, nil
	}
}

// canShareFile is independent from content-write permission: recipients may
// edit content without being able to delegate it onward.
func (s *Server) canShareFile(ctx context.Context, user store.PublicUser, file store.FileRecord) (bool, error) {
	authority, authorityErr := s.store.AuthorizationSnapshot(ctx, user.ID, user.OrganizationID, "")
	if authorityErr != nil {
		return false, authorityErr
	}
	if !authority.Found {
		return false, nil
	}
	user = authority.User
	if (file.Kind != store.FileKindFile && file.Kind != store.FileKindFolder) || (file.Scope != store.FileScopeUser && file.Scope != store.FileScopeShared) || file.OrganizationID != user.OrganizationID {
		return false, nil
	}
	if !authz.DecideSnapshot(authority, "nelvi.files.share").Allowed && !s.fileManageAllowed(ctx, authority) {
		return false, nil
	}
	return file.OwnerID == user.ID || (!s.isConsumerWorkspace(ctx) && technicalAdmin(user)) || s.fileManageAllowed(ctx, authority), nil
}

func (s *Server) validFileSharePrincipal(ctx context.Context, organizationID, principalType, principalID string) (bool, error) {
	switch principalType {
	case "user":
		target, ok, err := s.store.UserByID(ctx, principalID)
		if err != nil {
			return false, err
		}
		if !ok || !target.Enabled || target.Kind == store.PrincipalService || target.Kind == store.PrincipalComposeVisitor {
			return false, nil
		}
		assignments, err := s.store.ListOrganizationAssignments(ctx, organizationID)
		if err != nil {
			return false, err
		}
		for _, assignment := range assignments {
			if assignment.UserID == principalID && assignment.Enabled {
				return true, nil
			}
		}
	case "group":
		groups, err := s.store.ListOrganizationGroups(ctx, organizationID)
		if err != nil {
			return false, err
		}
		for _, group := range groups {
			if group.ID == principalID && group.ID != "nelvi-users" && group.ID != "nelvi-administrators" {
				return true, nil
			}
		}
	}
	return false, nil
}

// Parent grants are inherited dynamically, including files created after the
// folder was shared. Resolve parents server-side and stay inside the same owner,
// organization and scope: a path string alone never grants access.
func (s *Server) inheritedFileGrantAllows(ctx context.Context, user store.PublicUser, item store.FileRecord, action string) (bool, error) {
	authority, chain, err := s.store.FileAuthorizationSnapshot(ctx, user.ID, user.OrganizationID, item, false)
	if err != nil || !authority.Found {
		return false, err
	}
	return fileChainGrantAllows(authority.User, chain, action), nil
}
func fileChainGrantAllows(user store.PublicUser, chain []store.FileRecord, action string) bool {
	for _, item := range chain {
		if fileGrantAllowsUser(user, item, action) {
			return true
		}
	}
	return false
}

func fileGrantAllowsUser(user store.PublicUser, item store.FileRecord, action string) bool {
	groups := map[string]bool{}
	for _, id := range user.GroupIDs {
		groups[id] = true
	}
	for _, grant := range item.Grants {
		match := grant.PrincipalType == "user" && grant.PrincipalID == user.ID || grant.PrincipalType == "group" && groups[grant.PrincipalID]
		if !match {
			continue
		}
		for _, permission := range grant.Permissions {
			if permission == action || (action == "write" && permission == "delete") {
				return true
			}
		}
	}
	return false
}

func detectFileMIME(name string, prefix []byte) string {
	detected := http.DetectContentType(prefix)
	// Plain-text and unknown binary signatures are refined using a small,
	// explicit file-type registry. HTML and other recognized active content
	// keep their detected MIME type and are never relabeled by extension.
	if strings.HasPrefix(detected, "text/plain") || detected == "application/octet-stream" {
		extension := strings.ToLower(path.Ext(strings.TrimSpace(name)))
		known := map[string]string{
			".md": "text/markdown", ".markdown": "text/markdown", ".pdf": "application/pdf",
			".mp3": "audio/mpeg", ".wav": "audio/wav", ".ogg": "audio/ogg", ".oga": "audio/ogg", ".opus": "audio/opus", ".m4a": "audio/mp4", ".aac": "audio/aac", ".flac": "audio/flac", ".wma": "audio/x-ms-wma",
			".mp4": "video/mp4", ".webm": "video/webm", ".ogv": "video/ogg", ".mov": "video/quicktime", ".m4v": "video/x-m4v", ".mkv": "video/x-matroska", ".avi": "video/x-msvideo",
		}
		if value := known[extension]; value != "" {
			return value
		}
		if value := mime.TypeByExtension(extension); value != "" && value != "application/octet-stream" {
			return value
		}
	}
	return detected
}

func isZipFile(name, contentType string) bool {
	return strings.EqualFold(path.Ext(strings.TrimSpace(name)), ".zip") || strings.EqualFold(strings.TrimSpace(contentType), "application/zip") || strings.EqualFold(strings.TrimSpace(contentType), "application/x-zip-compressed")
}

func defaultUserFolderKey(item store.FileRecord) string {
	if item.Kind != store.FileKindFolder || item.Scope != store.FileScopeUser || item.OrganizationID == "" || item.OwnerID == "" {
		return ""
	}
	key := ""
	for _, folder := range standardUserFolders {
		name := folder.storage
		if item.Name == name {
			key = folder.key
			break
		}
	}
	if key == "" {
		return ""
	}
	expectedParent := "/organizations/" + item.OrganizationID + "/users/" + item.OwnerID
	if item.ParentPath == expectedParent && path.Dir(item.Path) == expectedParent && path.Base(item.Path) == item.Name {
		return key
	}
	return ""
}

func isDefaultUserFolder(item store.FileRecord) bool { return defaultUserFolderKey(item) != "" }

func publicFile(item store.FileRecord) FileView {
	protected := isDefaultUserFolder(item)
	return FileView{ID: item.ID, OrganizationID: item.OrganizationID, Kind: item.Kind, Name: item.Name, DisplayName: item.Name, Path: item.Path, ParentPath: item.ParentPath, Scope: item.Scope, OwnerID: item.OwnerID, OwnerUsername: item.OwnerUsername, BundleID: item.BundleID, AddonID: item.AddonID, MIME: item.MIME, Size: item.Size, SHA256: item.SHA256, Version: item.Version, Grants: item.Grants, Temporary: item.Temporary, ExpiresAt: item.ExpiresAt, StandardFolderKey: defaultUserFolderKey(item), ProtectedDefaultFolder: protected, CanMove: !protected, CanDelete: !protected, CreatedAt: item.CreatedAt.Format(time.RFC3339Nano), UpdatedAt: item.UpdatedAt.Format(time.RFC3339Nano)}
}

func fileEventRecord(value any) (store.FileRecord, bool) {
	if value == nil {
		return store.FileRecord{}, false
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return store.FileRecord{}, false
	}
	var record store.FileRecord
	if err := json.Unmarshal(raw, &record); err != nil || strings.TrimSpace(record.ID) == "" {
		return store.FileRecord{}, false
	}
	return record, true
}

func (s *Server) fileEventAllowed(ctx context.Context, user store.PublicUser, data any) (bool, error) {
	request := protocol.Request{}
	if envelope, ok := data.(map[string]any); ok {
		for _, key := range []string{"item", "before"} {
			if record, found := fileEventRecord(envelope[key]); found {
				allowed, err := s.canFile(ctx, request, user, record, "read", true)
				if err != nil {
					s.observeDependency("persistence", err)
					return false, err
				}
				if allowed {
					return true, nil
				}
			}
		}
	}
	// Compatibility with events emitted before RC6.35, where the public file
	// record itself was used as the event payload.
	if record, ok := fileEventRecord(data); ok {
		allowed, err := s.canFile(ctx, request, user, record, "read", true)
		if err != nil {
			s.observeDependency("persistence", err)
			return false, err
		}
		return allowed, nil
	}
	return false, nil
}

func fileError(id string, err error) protocol.Response {
	if response, ok := persistenceResponse(id, err); ok {
		return response
	}
	code, category := "FILE_ERROR", "application"
	switch {
	case errors.Is(err, store.ErrFileNotFound):
		code, category = "FILE_NOT_FOUND", "not_found"
	case errors.Is(err, store.ErrFileExists):
		code, category = "FILE_EXISTS", "conflict"
	case errors.Is(err, store.ErrFileInvalid):
		code, category = "FILE_INVALID", "validation"
	case errors.Is(err, store.ErrStorageQuota):
		code, category = "STORAGE_QUOTA_EXCEEDED", "validation"
	case errors.Is(err, store.ErrFileReservation):
		code, category = "FILE_RESERVATION_INVALID", "conflict"
	case errors.Is(err, store.ErrFileVersionConflict):
		code, category = "FILE_VERSION_CONFLICT", "conflict"
	case strings.Contains(strings.ToLower(err.Error()), "permission") || strings.Contains(strings.ToLower(err.Error()), "requires"):
		code, category = "FILE_PERMISSION_DENIED", "permission"
	}
	return failureResponse(id, protocol.Error{Code: code, Message: err.Error(), Category: category, Retryable: false}, err)
}

func (s *Server) fileDataHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := fileTransferToken(r)
		switch r.URL.Path {
		case publicFileTransferPrefix + "upload", serviceFileTransferPrefix + "upload":
			s.handleFileUpload(w, r, token)
		case publicFileTransferPrefix + "download", serviceFileTransferPrefix + "download":
			s.handleFileDownload(w, r, token)
		default:
			http.NotFound(w, r)
		}
	})
}

func fileTransferToken(r *http.Request) string {
	value := strings.TrimSpace(r.Header.Get("Authorization"))
	const prefix = "NelviFile "
	if len(value) > len(prefix) && strings.EqualFold(value[:len(prefix)], prefix) {
		return strings.TrimSpace(value[len(prefix):])
	}
	return ""
}

func (s *Server) handleFileUpload(w http.ResponseWriter, r *http.Request, token string) {
	if r.Method != http.MethodPut {
		w.Header().Set("Allow", "PUT")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ticket, ok, err := s.fileTransfers.TakeUpload(r.Context(), strings.TrimSpace(token))
	s.observeDependency("fileTransfers", err)
	if err != nil {
		http.Error(w, "upload ticket backend unavailable", http.StatusServiceUnavailable)
		return
	}
	if !ok {
		http.Error(w, "upload ticket invalid or expired", http.StatusUnauthorized)
		return
	}
	if ticket.ReservationID != "" {
		defer func() {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := s.store.ReleaseFileReservation(cleanupCtx, ticket.ReservationID); err != nil {
				s.observeDependency("persistence", err)
			}
		}()
	}
	if !s.admitFileTicket(w, r, ticket) {
		return
	}
	r = r.WithContext(adminWorkspaceContext(r.Context(), ticket.Workspace != nil && ticket.Workspace.Kind == "admin"))
	if ticket.ExternalSourceID != "" {
		s.handleRemoteUpload(w, r, ticket)
		return
	}
	if ticket.ReservationID == "" {
		http.Error(w, "upload reservation required", http.StatusUnauthorized)
		return
	}
	if ticket.DelegationID != "" {
		if ticket.ExpectedVersion < 1 || ticket.ReplaceFileID == "" {
			http.Error(w, "invalid delegated upload", http.StatusUnauthorized)
			return
		}
		_, valid, storageReadErr1 := s.store.ValidFileDelegation(r.Context(), ticket.DelegationID, ticket.ReplaceFileID, ticket.OrganizationID, "", "write")
		if storageReadErr1 != nil {
			http.Error(w, "state unavailable", http.StatusServiceUnavailable)
			return
		}

		if !valid {
			http.Error(w, "file delegation revoked or expired", http.StatusForbidden)
			return
		}
	}
	if ticket.ShareWriterID != "" {
		valid, readErr := s.store.ValidFileSharedWriter(r.Context(), ticket.ShareWriterID, ticket.ReplaceFileID, ticket.OrganizationID)
		if readErr != nil {
			http.Error(w, "state unavailable", http.StatusServiceUnavailable)
			return
		}
		if !valid {
			http.Error(w, "file share revoked or expired", http.StatusForbidden)
			return
		}
	}
	if r.ContentLength > s.cfg.FilesMaxUploadBytes {
		http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
		return
	}
	result, err := s.fileBlobs.Put(r.Body, s.cfg.FilesMaxUploadBytes)
	s.observeDependency("blobStore", err)
	if err != nil {
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
		return
	}
	if ticket.ExpectedSize != result.Size {
		http.Error(w, "uploaded size does not match declared size", http.StatusBadRequest)
		return
	}
	if ticket.ExpectedSHA256 != "" && ticket.ExpectedSHA256 != result.SHA256 {
		http.Error(w, "uploaded sha256 does not match declared digest", http.StatusBadRequest)
		return
	}
	if !s.admitFileTicket(w, r, ticket) {
		return
	}
	mimeType := detectFileMIME(ticket.Name, result.Prefix)
	current, exists, storageReadErr2 := s.store.FileByPath(r.Context(), ticket.Path)
	if storageReadErr2 != nil {
		http.Error(w, "state unavailable", http.StatusServiceUnavailable)
		return
	}

	if exists {
		if current.Kind != store.FileKindFile || !ticket.Overwrite || ticket.ReplaceFileID == "" || current.ID != ticket.ReplaceFileID {
			http.Error(w, "file path changed after upload ticket was issued", http.StatusConflict)
			return
		}
	} else if ticket.ReplaceFileID != "" {
		http.Error(w, "file path changed after upload ticket was issued", http.StatusConflict)
		return
	}
	var expires *time.Time
	if ticket.Temporary {
		t := time.Now().UTC().Add(s.cfg.FilesTempTTL)
		expires = &t
	}
	item, _, err := s.store.CommitReservedFile(r.Context(), ticket.ReservationID, store.FileCreateInput{OrganizationID: ticket.OrganizationID, Kind: store.FileKindFile, Name: ticket.Name, Path: ticket.Path, ParentPath: ticket.ParentPath, Scope: ticket.Scope, OwnerID: ticket.UserID, OwnerUsername: ticket.OwnerUsername, BundleID: ticket.BundleID, AddonID: ticket.AddonID, MIME: mimeType, Size: result.Size, SHA256: result.SHA256, BlobKey: result.BlobKey, Temporary: ticket.Temporary, ExpiresAt: expires}, s.cfg.FilesMaxVersions, s.cfg.FilesUserQuotaBytes, s.cfg.FilesBundleQuotaBytes)
	if err != nil {
		status := http.StatusConflict
		if writePersistenceFailure(w, err) {
			return
		}
		if errors.Is(err, store.ErrStorageQuota) {
			status = http.StatusRequestEntityTooLarge
		}
		http.Error(w, err.Error(), status)
		return
	}
	s.flushOutbox()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(publicFile(item))
}

func (s *Server) handleFileDownload(w http.ResponseWriter, r *http.Request, token string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ticket, ok, err := s.fileTransfers.GetDownload(r.Context(), strings.TrimSpace(token))
	s.observeDependency("fileTransfers", err)
	if err != nil {
		http.Error(w, "download ticket backend unavailable", http.StatusServiceUnavailable)
		return
	}
	if !ok {
		http.Error(w, "download ticket invalid or expired", http.StatusUnauthorized)
		return
	}
	if !s.admitFileTicket(w, r, ticket) {
		return
	}
	r = r.WithContext(adminWorkspaceContext(r.Context(), ticket.Workspace != nil && ticket.Workspace.Kind == "admin"))
	if ticket.ExternalSourceID != "" {
		s.handleRemoteDownload(w, r, ticket)
		return
	}
	if ticket.DelegationID != "" {
		grant, valid, storageReadErr1 := s.store.ValidFileDelegation(r.Context(), ticket.DelegationID, ticket.FileID, ticket.OrganizationID, "", "read")
		if storageReadErr1 != nil {
			http.Error(w, "state unavailable", http.StatusServiceUnavailable)
			return
		}

		if !valid || grant.UserID != ticket.UserID {
			http.Error(w, "file delegation revoked or expired", http.StatusForbidden)
			return
		}
	}
	// Ordinary download tickets also lose their authority when the file is
	// unshared or the recipient loses organizational membership. Keep the
	// check at the data plane, not just at ticket issuance.
	if ticket.DelegationID == "" && ticket.FileID != "" {
		record, found, storageReadErr2 := s.store.FileByID(r.Context(), ticket.FileID)
		if storageReadErr2 != nil {
			http.Error(w, "state unavailable", http.StatusServiceUnavailable)
			return
		}

		if !found || record.OrganizationID != ticket.OrganizationID {
			http.Error(w, "file no longer available", http.StatusForbidden)
			return
		}
		if record.Scope == store.FileScopeUser || record.Scope == store.FileScopeShared {
			viewer, valid, readErr := s.store.ContextualUser(r.Context(), ticket.UserID, ticket.OrganizationID)
			if readErr != nil {
				http.Error(w, "state unavailable", http.StatusServiceUnavailable)
				return
			}
			var fileCondition15 bool
			var fileReadErr15 error
			fileCondition15 = !valid
			if !fileCondition15 {
				fileCondition15, fileReadErr15 = s.canReadFile(r.Context(), protocol.Request{}, viewer, record)
				if fileReadErr15 != nil {
					http.Error(w, "state unavailable", http.StatusServiceUnavailable)
					return
				}
				fileCondition15 = !fileCondition15
			}
			if fileCondition15 {
				http.Error(w, "file access revoked", http.StatusForbidden)
				return
			}
		}
	}
	file, err := s.fileBlobs.Open(ticket.BlobKey)
	s.observeDependency("blobStore", err)
	if err != nil {
		http.Error(w, "blob unavailable", http.StatusNotFound)
		return
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		http.Error(w, "blob unavailable", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", ticket.MIME)
	if disposition := mime.FormatMediaType("attachment", map[string]string{"filename": ticket.Name}); disposition != "" {
		w.Header().Set("Content-Disposition", disposition)
	}
	w.Header().Set("ETag", `"sha256-`+ticket.BlobKey+`"`)
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, ticket.Name, stat.ModTime(), file)
}

func (s *Server) cleanupExpiredFiles() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	removed, err := s.store.CleanupExpiredFiles(ctx, time.Now().UTC())
	if err != nil {
		s.observeDependency("persistence", err)
		return
	}
	if len(removed) > 0 {
		s.flushOutbox()
	}
}

func (s *Server) cleanupOrphanBlobs() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	result, err := s.fileBlobs.GarbageCollect(ctx, func(key string, remove func() error) (bool, error) { return s.deleteUnreferencedBlob(ctx, key, remove) }, filestore.GCOptions{Before: time.Now().UTC().Add(-s.cfg.BlobGCGrace), Limit: s.cfg.BlobGCMaxPerRun})
	s.observeDependency("blobStore", err)
	if err != nil {
		s.logger.Error("blob.gc_failed", map[string]any{"backend": s.fileBlobs.Backend(), "error": err.Error()})
		return
	}
	if result.Deleted > 0 {
		s.logger.Info("blob.gc", map[string]any{"backend": s.fileBlobs.Backend(), "scanned": result.Scanned, "deleted": result.Deleted, "more": result.HasMore})
	}
}

func (s *Server) deleteUnreferencedBlob(ctx context.Context, key string, remove func() error) (bool, error) {
	return s.store.DeleteUnreferencedFileBlob(ctx, key, func() (bool, error) {
		if s.installer == nil {
			return false, errors.New("bundle reference authority unavailable")
		}
		if s.installer.BlobReferenced(key) {
			return false, nil
		}
		if err := remove(); err != nil {
			return false, err
		}
		return true, nil
	})
}

// sortFileViews puts folders first and orders each group by the name the user sees.
func sortFileViews(items []FileView) {
	shown := func(item FileView) string {
		if item.DisplayName != "" {
			return strings.ToLower(item.DisplayName)
		}
		return strings.ToLower(item.Name)
	}
	slices.SortStableFunc(items, func(a, b FileView) int {
		if folder := a.Kind == store.FileKindFolder; folder != (b.Kind == store.FileKindFolder) {
			if folder {
				return -1
			}
			return 1
		}
		return strings.Compare(shown(a), shown(b))
	})
}
