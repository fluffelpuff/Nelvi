package server

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"nelvi/internal/filetransfer"
	"nelvi/internal/nar"
	"nelvi/internal/serviceruntime"
	"nelvi/internal/store"
)

// serviceFileHostCall is the NService adapter for Nelvi's existing File Service.
// It is intentionally limited to service identity, bundle scoping and capability
// checks. File metadata mutations, transfer-ticket creation, version handling,
// cleanup and event publication are shared with the regular File Service API.
func (s *Server) serviceFileHostCall(ctx context.Context, instance serviceruntime.Instance, method string, params map[string]any) (any, error) {
	if s.fileTransfers == nil || s.fileBlobs == nil {
		return nil, errors.New("Nelvi File Service is unavailable")
	}
	var authority *filetransfer.WorkspaceAuthority
	if delegated, ok := serviceruntime.DelegationFromContext(ctx); ok {
		authority = serviceWorkspaceFileAuthority(delegated)
		authority.DelegatedPermissions = append([]string(nil), delegated.Permissions...)
		authority.DelegatedAccessScope = delegated.AccessScope
	}
	ctx = serviceFileContext(ctx, authority)
	root, ownerID, ownerName, err := serviceFileIdentity(instance)
	if err != nil {
		return nil, err
	}

	// Delegated files are separate from the service-owned bundle path. The
	// opaque capability must be linked to this active instance and live surface.
	if strings.HasPrefix(method, "files.delegated.") {
		return s.serviceDelegatedFileHostCall(ctx, instance, method, params)
	}
	switch method {
	case "files.roots":
		return map[string]any{"items": []map[string]any{{"scope": store.FileScopeBundle, "path": "/", "bundleId": instance.BundleID}}}, nil

	case "files.list":
		canonical, err := serviceFilePath(root, serviceString(params, "path"))
		if err != nil {
			return nil, err
		}
		items, storageReadErr1 := s.store.ListFiles(ctx, canonical)
		if storageReadErr1 != nil {
			return nil, storageReadErr1
		}

		visible := make([]FileView, 0, len(items))
		for _, item := range items {
			if serviceFileBelongsTo(instance, root, item) {
				visible = append(visible, publicFile(item))
			}
		}
		return map[string]any{"path": canonical, "directoryPath": canonical, "items": visible, "live": true}, nil

	case "files.stat":
		item, ok, err := s.serviceFileLookup(ctx, instance, root, params)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, store.ErrFileNotFound
		}
		return publicFile(item), nil

	case "files.folder.create":
		relative := serviceString(params, "path")
		if relative == "" {
			name := strings.TrimSpace(serviceString(params, "name"))
			parent := serviceString(params, "parentPath")
			if name == "" {
				return nil, errors.New("files.folder.create requires path or name")
			}
			cleanName, err := cleanRelativeFilePath(name)
			if err != nil || strings.Contains(cleanName, "/") || cleanName == "" {
				return nil, errors.New("files.folder.create name must be a single safe path segment")
			}
			cleanParent, err := cleanRelativeFilePath(parent)
			if err != nil {
				return nil, err
			}
			if cleanParent == "" {
				relative = cleanName
			} else {
				relative = cleanParent + "/" + cleanName
			}
		}
		canonical, err := serviceFilePath(root, relative)
		if err != nil || canonical == root {
			if err == nil {
				err = errors.New("cannot create the service bundle root")
			}
			return nil, err
		}
		parent := path.Dir(canonical)
		if parent == "." {
			parent = root
		}
		parentExists, parentErr := s.serviceFileParentExists(ctx, instance, root, parent)
		if parentErr != nil {
			return nil, parentErr
		}
		if !parentExists {
			return nil, errors.New("parent folder does not exist in the service bundle")
		}
		item, err := s.createFileFolder(ctx, store.FileCreateInput{
			OrganizationID: instance.OrganizationID, Kind: store.FileKindFolder,
			Name: path.Base(canonical), Path: canonical, ParentPath: parent,
			Scope: store.FileScopeBundle, OwnerID: ownerID, OwnerUsername: ownerName,
			BundleID: instance.BundleID,
		})
		if err != nil {
			return nil, err
		}
		return publicFile(item), nil

	case "files.upload.create":
		canonical, err := serviceFilePath(root, serviceString(params, "path"))
		if err != nil || canonical == root {
			if err == nil {
				err = errors.New("upload path must identify a file")
			}
			return nil, err
		}
		size, ok := serviceInt64(params["size"])
		if !ok || size < 0 || size > s.cfg.FilesMaxUploadBytes {
			return nil, errors.New("upload size is invalid or exceeds the configured file limit")
		}
		parent := path.Dir(canonical)
		if parent == "." {
			parent = root
		}
		parentExists, parentErr := s.serviceFileParentExists(ctx, instance, root, parent)
		if parentErr != nil {
			return nil, parentErr
		}
		if !parentExists {
			return nil, errors.New("parent folder does not exist in the service bundle")
		}
		overwrite, _ := params["overwrite"].(bool)
		replaceID := ""
		existing, exists, storageReadErr2 := s.store.FileByPath(ctx, canonical)
		if storageReadErr2 != nil {
			return nil, storageReadErr2
		}

		if exists {
			if !serviceFileBelongsTo(instance, root, existing) {
				return nil, errors.New("file path is outside the service bundle")
			}
			if existing.Kind != store.FileKindFile || !overwrite {
				return nil, store.ErrFileExists
			}
			replaceID = existing.ID
		}
		return s.createFileUploadTicket(ctx, fileUploadTicketInput{
			File: store.FileCreateInput{
				OrganizationID: instance.OrganizationID, Kind: store.FileKindFile,
				Name: path.Base(canonical), Path: canonical, ParentPath: parent,
				Scope: store.FileScopeBundle, OwnerID: ownerID, OwnerUsername: ownerName,
				BundleID: instance.BundleID, Size: size,
			},
			ExpectedSHA256: serviceString(params, "sha256"),
			Overwrite:      overwrite, ReplaceFileID: replaceID,
		})

	case "files.download.create":
		item, ok, err := s.serviceFileLookup(ctx, instance, root, params)
		if err != nil {
			return nil, err
		}
		if !ok || item.Kind != store.FileKindFile {
			return nil, store.ErrFileNotFound
		}
		version := 0
		if raw, exists := params["version"]; exists && raw != nil {
			parsed, valid := serviceInt64(raw)
			if !valid || parsed < 1 || parsed > int64(^uint(0)>>1) {
				return nil, errors.New("download version must be a positive integer")
			}
			version = int(parsed)
		}
		return s.createFileDownloadTicket(ctx, item, version, ownerID)

	case "files.delete":
		item, ok, err := s.serviceFileLookup(ctx, instance, root, params)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, store.ErrFileNotFound
		}
		return s.deleteFileRecord(ctx, item)

	case "files.move":
		item, ok, err := s.serviceFileLookup(ctx, instance, root, params)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, store.ErrFileNotFound
		}
		canonical, err := serviceFilePath(root, serviceString(params, "path"))
		if err != nil || canonical == root {
			if err == nil {
				err = errors.New("destination path must identify a file or folder")
			}
			return nil, err
		}
		parent := path.Dir(canonical)
		if parent == "." {
			parent = root
		}
		parentExists, parentErr := s.serviceFileParentExists(ctx, instance, root, parent)
		if parentErr != nil {
			return nil, parentErr
		}
		if !parentExists {
			return nil, errors.New("destination parent folder does not exist in the service bundle")
		}
		updated, err := s.moveFileRecord(ctx, item, canonical)
		if err != nil {
			return nil, err
		}
		return publicFile(updated), nil

	case "files.versions.list":
		item, ok, err := s.serviceFileLookup(ctx, instance, root, params)
		if err != nil {
			return nil, err
		}
		if !ok || item.Kind != store.FileKindFile {
			return nil, store.ErrFileNotFound
		}
		return s.fileVersionList(ctx, item)

	case "files.versions.restore":
		item, ok, err := s.serviceFileLookup(ctx, instance, root, params)
		if err != nil {
			return nil, err
		}
		if !ok || item.Kind != store.FileKindFile {
			return nil, store.ErrFileNotFound
		}
		version, valid := serviceInt64(params["version"])
		if !valid || version < 1 || version > int64(^uint(0)>>1) {
			return nil, errors.New("restore version must be a positive integer")
		}
		updated, err := s.restoreFileVersion(ctx, item, int(version))
		if err != nil {
			return nil, err
		}
		return publicFile(updated), nil

	default:
		return nil, fmt.Errorf("service file method %q is not supported", method)
	}
}

func serviceFileIdentity(instance serviceruntime.Instance) (root, ownerID, ownerName string, err error) {
	if strings.TrimSpace(instance.OrganizationID) == "" {
		return "", "", "", errors.New("service file access requires an organization-scoped service instance")
	}
	if !nar.ValidIdentifier(instance.OrganizationID) || !nar.ValidIdentifier(instance.BundleID) || !nar.ValidIdentifier(instance.ServiceID) || strings.TrimSpace(instance.ID) == "" {
		return "", "", "", errors.New("service file identity is invalid")
	}
	root = "/organizations/" + instance.OrganizationID + "/apps/" + instance.BundleID
	ownerID = "nar-service:" + instance.ID
	ownerName = "nservice/" + instance.ServiceID
	return root, ownerID, ownerName, nil
}

func serviceFilePath(root, relative string) (string, error) {
	clean, err := cleanRelativeFilePath(relative)
	if err != nil {
		return "", err
	}
	if clean == "" {
		return root, nil
	}
	return root + "/" + clean, nil
}

func serviceFileBelongsTo(instance serviceruntime.Instance, root string, item store.FileRecord) bool {
	return item.Scope == store.FileScopeBundle && item.OrganizationID == instance.OrganizationID && item.BundleID == instance.BundleID && (item.Path == root || strings.HasPrefix(item.Path, root+"/"))
}

func (s *Server) serviceFileParentExists(ctx context.Context, instance serviceruntime.Instance, root, parent string) (bool, error) {
	if parent == root {
		return true, nil // bundle roots are virtual roots in Nelvi's existing File Service.
	}
	item, ok, storageReadErr1 := s.store.FileByPath(ctx, parent)
	if storageReadErr1 != nil {
		return false, storageReadErr1
	}

	return ok && item.Kind == store.FileKindFolder && serviceFileBelongsTo(instance, root, item), nil
}

func (s *Server) serviceFileLookup(ctx context.Context, instance serviceruntime.Instance, root string, params map[string]any) (store.FileRecord, bool, error) {
	id := strings.TrimSpace(serviceString(params, "id"))
	if id != "" {
		item, ok, storageReadErr1 := s.store.FileByID(ctx, id)
		if storageReadErr1 != nil {
			return store.FileRecord{}, false, storageReadErr1
		}

		return item, ok && serviceFileBelongsTo(instance, root, item), nil
	}
	relative := serviceString(params, "path")
	if relative == "" {
		return store.FileRecord{}, false, errors.New("file id or relative path is required")
	}
	canonical, err := serviceFilePath(root, relative)
	if err != nil {
		return store.FileRecord{}, false, err
	}
	item, ok, storageReadErr2 := s.store.FileByPath(ctx, canonical)
	if storageReadErr2 != nil {
		return store.FileRecord{}, false, storageReadErr2
	}

	return item, ok && serviceFileBelongsTo(instance, root, item), nil
}

func serviceString(params map[string]any, key string) string {
	value, _ := params[key].(string)
	return strings.TrimSpace(value)
}

func serviceInt64(value any) (int64, bool) {
	switch number := value.(type) {
	case int:
		return int64(number), true
	case int32:
		return int64(number), true
	case int64:
		return number, true
	case uint64:
		if number > uint64(^uint64(0)>>1) {
			return 0, false
		}
		return int64(number), true
	case float64:
		if number < 0 || number >= float64(int64(^uint64(0)>>1)) || number != float64(int64(number)) {
			return 0, false
		}
		return int64(number), true
	default:
		return 0, false
	}
}
