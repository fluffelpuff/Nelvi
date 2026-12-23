package server

import (
	"nelvi/internal/authz"

	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

// Inbox is a *staging* surface. Files are never installed simply because they
// appear on disk. The server reads only regular direct children of a configured
// instance-specific directory. No arbitrary file paths are accepted from RPC.
func readInboxNAR(root, filename string) ([]byte, error) {
	if strings.TrimSpace(root) == "" {
		return nil, fmt.Errorf("instance NAR inbox is not configured")
	}
	if filename == "" || filename == "." || filename == ".." || filepath.Base(filename) != filename || strings.ContainsAny(filename, "/\\\x00\r\n") || !recognizedNARExtension(filename) {
		return nil, fmt.Errorf("invalid NAR inbox filename")
	}
	dir, err := os.Lstat(root)
	if err != nil || !dir.IsDir() || dir.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("instance NAR inbox directory is not available")
	}
	path := filepath.Join(root, filename)
	original, err := os.Lstat(path)
	if err != nil || !original.Mode().IsRegular() || original.Size() < 1 || original.Size() > int64(nar.MaxArtifactBytes) {
		return nil, fmt.Errorf("inbox artifact must be a regular file within NAR size limits")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(original, opened) {
		return nil, fmt.Errorf("inbox artifact changed while opening")
	}
	raw, err := io.ReadAll(io.LimitReader(f, int64(nar.MaxArtifactBytes)+1))
	if err != nil {
		return nil, err
	}
	after, err := os.Lstat(path)
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(opened, after) || opened.Size() != int64(len(raw)) || len(raw) > nar.MaxArtifactBytes {
		return nil, fmt.Errorf("inbox artifact changed during validation")
	}
	return raw, nil
}

func (s *Server) dispatchNARInbox(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	request := rc.request
	switch request.Method {
	case "nar.inbox.list", "nar.inbox.inspect", "nar.inbox.install":
	default:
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
	if !technicalAdmin(user) || !authz.DecideSnapshot(permissionAuthority1, "nelvi.bundles.manage").Allowed {
		return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
	}
	if s.cfg.NARInboxDir == "" {
		if request.Method == "nar.inbox.list" {
			return immediate(protocol.OK(request.ID, InboxListView{Configured: false, Items: []InboxPackageView{}})), true
		}
		return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "NAR_INBOX_NOT_CONFIGURED", Message: "Instance package inbox is not configured.", Category: "validation"})), true
	}
	switch request.Method {
	case "nar.inbox.list":
		dir, err := os.ReadDir(s.cfg.NARInboxDir)
		if err != nil {
			return immediate(applicationError(request.ID, "NAR_INBOX_LIST_FAILED", err)), true
		}
		result := make([]InboxPackageView, 0)
		if len(dir) > 256 {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "NAR_INBOX_TOO_MANY_FILES", Message: "Too many staged files; reduce inbox to 256 entries or fewer.", Category: "validation"})), true
		}
		for _, item := range dir {
			if !item.Type().IsRegular() || !recognizedNARExtension(item.Name()) {
				continue
			}
			raw, err := readInboxNAR(s.cfg.NARInboxDir, item.Name())
			if err != nil {
				continue
			}
			preview, err := narstore.InspectArtifact(item.Name(), raw)
			row := InboxPackageView{FileName: item.Name(), Size: len(raw)}
			if err == nil {
				row.Valid = true
				row.Name = preview.Name
				row.ID = preview.ID
				row.Version = preview.Version
				row.ArtifactKind = preview.ArtifactKind
				row.SHA256 = preview.SHA256
			} else {
				row.Valid = false
				row.Name = item.Name()
			}
			result = append(result, row)
		}
		sort.Slice(result, func(i, j int) bool { return result[i].FileName < result[j].FileName })
		return immediate(protocol.OK(request.ID, InboxListView{Configured: true, Items: result})), true
	case "nar.inbox.inspect", "nar.inbox.install":
		var input struct {
			FileName              string  `json:"fileName"`
			ExpectedSHA256        string  `json:"expectedSha256"`
			ExpectedCurrentSHA256 *string `json:"expectedCurrentSha256"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		readSource := func() ([]byte, error) {
			if rc.nativeInstall != nil {
				_, raw, err := s.narStore.ReadNativeInstallArtifact(rc.nativeInstall.StageKey, rc.nativeInstall.ArtifactSHA256)
				return raw, err
			}
			return readInboxNAR(s.cfg.NARInboxDir, input.FileName)
		}
		raw, err := readSource()
		if err != nil {
			return immediate(failureResponse(request.ID, protocol.Error{Code: "NAR_INBOX_FILE_INVALID", Message: err.Error(), Category: "validation"}, err)), true
		}
		preview, err := narstore.InspectArtifact(input.FileName, raw)
		if err != nil {
			return immediate(failureResponse(request.ID, protocol.Error{Code: "NAR_INBOX_ARTIFACT_INVALID", Message: err.Error(), Category: "validation"}, err)), true
		}
		current, exists, err := s.narStore.Get(preview.ID)
		if err != nil {
			return immediate(applicationError(request.ID, "NAR_INSTALLATION_GET_FAILED", err)), true
		}
		canInstall := !exists || current.SourceType == narstore.SourceTypeManual && current.Replaceable && current.ArtifactKind == preview.ArtifactKind
		currentSHA := ""
		if exists {
			currentSHA = current.SHA256
		}
		if request.Method == "nar.inbox.inspect" {
			return immediate(protocol.OK(request.ID, map[string]any{"artifact": preview, "fileName": input.FileName, "canInstall": canInstall, "currentSha256": currentSHA, "oauthApprovalRequired": oauthInstallNeedsApproval(preview.Components, current.Components)})), true
		}
		if !canInstall || !strings.EqualFold(input.ExpectedSHA256, preview.SHA256) || input.ExpectedSHA256 == "" || input.ExpectedCurrentSHA256 == nil || !strings.EqualFold(*input.ExpectedCurrentSHA256, currentSHA) {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "NAR_INBOX_INSTALL_REINSPECT", Message: "Inspect this exact file and installed version again before installation.", Category: "conflict"})), true
		}
		// OAuth-sensitive packages must use the existing explicit consent UI.
		if oauthInstallNeedsApproval(preview.Components, current.Components) {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "OAUTH_INTEGRATION_APPROVAL_REQUIRED", Message: "Use the existing file installation wizard to approve OAuth integration changes.", Category: "permission"})), true
		}
		guard, lockErr := s.locks.Acquire(rc.Context, "nar.component-store")
		if lockErr != nil {
			return immediate(lockFailure(request.ID, lockErr)), true
		}
		parentContext := rc.Context
		rc.Context = guard.Context()
		unlock := func() { guard.Release(); rc.Context = parentContext }
		defer unlock()
		authority, readErr := s.actorAuthority(rc.Context, user)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		if !authority.Found || !technicalAdmin(authority.User) || !authz.DecideSnapshot(authority, "nelvi.bundles.manage").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
		}
		user = authority.User
		// Re-read under the canonical installation lock and verify pinned bytes.
		locked, readErr := readSource()
		if readErr != nil {
			unlock()
			return immediate(applicationError(request.ID, "NAR_INBOX_READ_FAILED", readErr)), true
		}
		digest := sha256.Sum256(locked)
		if hex.EncodeToString(digest[:]) != preview.SHA256 {
			unlock()
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "NAR_INBOX_FILE_CHANGED", Message: "The inbox file changed; inspect again.", Category: "conflict"})), true
		}
		if err := s.queueNativeInstall(rc, user, preview, preview, locked, "", currentSHA); err != nil {
			unlock()
			return immediate(nativeImagePreparationFailed(request.ID, err)), true
		}
		if err := s.prepareNativeArtifactImages(rc, user, preview, locked, ""); err != nil {
			unlock()
			return immediate(nativeImagePreparationFailed(request.ID, err)), true
		}
		inst, installErr := s.narStore.InstallManualWithNativePublications(rc.Context, input.FileName, locked, false, input.ExpectedCurrentSHA256, func(inst narstore.Installation) error {
			if user.OrganizationID == "" {
				return nil
			}
			_, e := s.store.AssignOrganizationBundle(rc.Context, user.OrganizationID, inst.ID, inst.BundleID, true)
			return e
		}, rc.nativeAPKPublications)
		unlock()
		if installErr != nil {
			return immediate(failureResponse(request.ID, protocol.Error{Code: "NAR_INBOX_INSTALL_FAILED", Message: installErr.Error(), Category: "conflict"}, installErr)), true
		}
		s.wakeNARRuntimes()
		s.broadcastNARInstallation("installed", inst)
		s.provisionInstalledOAuth(rc, user, inst)
		return immediate(protocol.OK(request.ID, map[string]any{"installation": inst})), true
	}
	return dispatchResult{}, false
}
