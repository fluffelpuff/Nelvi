package server

import (
	"nelvi/internal/authz"
	"nelvi/internal/lockservice"

	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

func (s *Server) readUploadedNARArtifact(ctx context.Context, request protocol.Request, user store.PublicUser, fileID string) (store.FileRecord, []byte, *protocol.Response) {
	item, ok, storageReadErr1 := s.store.FileByID(ctx, strings.TrimSpace(fileID))
	if storageReadErr1 != nil {
		response := stateFailure(request.ID, storageReadErr1)
		return store.FileRecord{}, nil, &response
	}

	if !ok || item.Kind != store.FileKindFile {
		response := notFound(request.ID, "FILE_NOT_FOUND", "NAR-Artefakt wurde nicht gefunden.")
		return store.FileRecord{}, nil, &response
	}
	var fileCondition1 bool
	var fileReadErr1 error
	fileCondition1, fileReadErr1 = s.canReadFile(ctx, request, user, item)
	if fileReadErr1 != nil {
		response := stateFailure(request.ID, fileReadErr1)
		return store.FileRecord{}, nil, &response
	}
	fileCondition1 = !fileCondition1
	if fileCondition1 {
		response := permissionDenied(request.ID, "nelvi.files.use")
		return store.FileRecord{}, nil, &response
	}
	if item.Size <= 0 || item.Size > int64(nar.MaxArtifactBytes) {
		response := protocol.FailWith(request.ID, protocol.Error{Code: "NAR_ARTIFACT_SIZE_INVALID", Message: fmt.Sprintf("NAR artifact must be between 1 and %d bytes", nar.MaxArtifactBytes), Category: "validation", Retryable: false})
		return store.FileRecord{}, nil, &response
	}
	blob, err := s.fileBlobs.Open(item.BlobKey)
	if err != nil {
		response := applicationError(request.ID, "NAR_ARTIFACT_FILE_OPEN_FAILED", err)
		return store.FileRecord{}, nil, &response
	}
	raw, readErr := io.ReadAll(io.LimitReader(blob, int64(nar.MaxArtifactBytes)+1))
	closeErr := blob.Close()
	if readErr != nil {
		response := applicationError(request.ID, "NAR_ARTIFACT_FILE_READ_FAILED", readErr)
		return store.FileRecord{}, nil, &response
	}
	if closeErr != nil {
		response := applicationError(request.ID, "NAR_ARTIFACT_FILE_CLOSE_FAILED", closeErr)
		return store.FileRecord{}, nil, &response
	}
	if len(raw) > nar.MaxArtifactBytes {
		response := protocol.FailWith(request.ID, protocol.Error{Code: "NAR_ARTIFACT_TOO_LARGE", Message: "NAR artifact exceeds the maximum artifact size.", Category: "validation", Retryable: false})
		return store.FileRecord{}, nil, &response
	}
	return item, raw, nil
}

func (s *Server) wakeRuntimeScopes() {
	if s.services != nil {
		s.services.Wake()
	}
	s.signalNARScheduler()
}

func (s *Server) wakeNARRuntimes() {
	if err := s.refreshNARScheduleIndex(); err != nil {
		s.logger.Error("nar.scheduler.index_refresh_failed", map[string]any{"error": err.Error()})
	}
	s.wakeRuntimeScopes()
}

func (s *Server) broadcastNARInstallation(action string, inst narstore.Installation) {
	payload := map[string]any{"installation": inst, "originNode": s.node.ID}
	s.broadcast("nelvi.nar.artifact."+action, payload)
	if inst.ArtifactKind != "bundle" {
		return
	}
	switch action {
	case "installed":
		s.broadcast("nelvi.nar.bundle.installed", payload)
	case "state":
		s.broadcast("nelvi.nar.bundle.state", payload)
	case "uninstalled":
		s.broadcast("nelvi.nar.bundle.uninstalled", payload)
	}
}

func (s *Server) dispatchNAR(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	request := rc.request
	require := func(permission string) (dispatchResult, bool) {
		permissionAuthority1, permissionAuthorityErr1 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr1 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr1)), true
		}
		if !permissionAuthority1.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority1.User
		if authz.DecideSnapshot(permissionAuthority1, permission).Allowed {
			return dispatchResult{}, false
		}
		return immediate(permissionDenied(request.ID, permission)), true
	}

	if result, handled := s.dispatchNARInbox(rc, user); handled {
		return result, true
	}

	switch request.Method {
	case "nar.native-install-jobs.list":
		if result, denied := require("nelvi.bundles.manage"); denied {
			return result, true
		}
		if !technicalAdmin(user) {
			return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
		}
		jobs, err := s.store.WorkerJobsSnapshot(rc.Context)
		if err != nil {
			return immediate(applicationError(request.ID, "NATIVE_INSTALL_JOBS_FAILED", err)), true
		}
		sort.Slice(jobs, func(i, j int) bool { return jobs[i].UpdatedAt.After(jobs[j].UpdatedAt) })
		items := make([]JobView, 0)
		for _, job := range jobs {
			if job.OrganizationID != user.OrganizationID || job.OwnerID != user.ID || job.Type != nativeInstallJobType {
				continue
			}
			items = append(items, jobView(job, false))
			if len(items) == 100 {
				break
			}
		}
		return immediate(protocol.OK(request.ID, JobItemsView{Items: items})), true
	case "nar.native-images.list":
		if result, denied := require("nelvi.bundles.manage"); denied {
			return result, true
		}
		if !technicalAdmin(user) {
			return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
		}
		records, refs, err := s.narStore.NativeImageInventory()
		if err != nil {
			return immediate(applicationError(request.ID, "NATIVE_IMAGE_INVENTORY_FAILED", err)), true
		}
		if s.runtime == nil {
			return immediate(applicationError(request.ID, "NATIVE_IMAGE_INVENTORY_FAILED", errors.New("runtime registry unavailable"))), true
		}
		sessions, err := s.runtime.ListSessions(rc.Context, "", "")
		if err != nil {
			return immediate(applicationError(request.ID, "NATIVE_IMAGE_INVENTORY_FAILED", err)), true
		}
		active := map[string]uint64{}
		for _, item := range sessions {
			if item.Native != nil && item.State != "terminated" && item.Native.RevisionSHA256 == "" {
				active[item.Native.Spec.Image]++
			}
		}
		groups, unresolved, err := narstore.GroupNativeImageReferences(records, refs, active)
		if err != nil {
			return immediate(applicationError(request.ID, "NATIVE_IMAGE_INVENTORY_FAILED", err)), true
		}
		counts, observed := s.observeNativeImageContainerReferences(rc, groups)
		return immediate(protocol.OK(request.ID, map[string]any{"images": records, "packageReferences": refs, "sessionReferences": active, "imageGroups": groups, "unresolvedReferences": unresolved, "referenceScope": "local-installation", "daemonContainerReferences": counts, "daemonContainerReferencesObserved": observed, "deletionEligible": false})), true
	case "nar.installations.list", "nar.bundles.list":
		if result, denied := require("nelvi.bundles.read"); denied {
			return result, true
		}
		items, err := s.narStore.List()
		if err != nil {
			return immediate(applicationError(request.ID, "NAR_INSTALLATION_LIST_FAILED", err)), true
		}
		if request.Method == "nar.bundles.list" {
			bundles := make([]narstore.Installation, 0, len(items))
			for _, item := range items {
				if item.ArtifactKind == "bundle" {
					bundles = append(bundles, item)
				}
			}
			return immediate(protocol.OK(request.ID, map[string]any{"installations": bundles, "format": "nelvi.bundle", "extension": nar.ExtensionBundle})), true
		}
		// An .nbundle is the canonical installation owner of its embedded
		// NServices. Keep lifecycle actions on that installation, rather than
		// inventing one installation record per service component.
		serviceInstallations := make([]narstore.Installation, 0)
		for _, item := range items {
			if item.ServiceCount > 0 {
				serviceInstallations = append(serviceInstallations, item)
			}
		}
		return immediate(protocol.OK(request.ID, map[string]any{
			"installations":        items,
			"serviceInstallations": serviceInstallations,
			"formats":              []string{nar.FormatApp, nar.FormatService, nar.FormatAddon, nar.FormatBundle},
			"extensions":           []string{nar.ExtensionApp, nar.ExtensionService, nar.ExtensionAddon, nar.ExtensionBundle},
		})), true

	case "nar.installations.diagnose":
		if result, denied := require("nelvi.bundles.read"); denied {
			return result, true
		}
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		if strings.TrimSpace(input.ID) == "" {
			return immediate(invalidParams(request.ID, fmt.Errorf("installation id is required"))), true
		}
		report, exists, err := s.diagnoseNARInstallation(rc.Context, user, input.ID)
		if err != nil {
			if response, ok := persistenceResponse(request.ID, err); ok {
				return immediate(response), true
			}
			return immediate(applicationError(request.ID, "NAR_DIAGNOSTICS_FAILED", err)), true
		}
		if !exists {
			return immediate(notFound(request.ID, "NAR_INSTALLATION_NOT_FOUND", "NAR-Installation wurde nicht gefunden.")), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"diagnostics": report})), true

	case "nar.installations.get":
		if result, denied := require("nelvi.bundles.read"); denied {
			return result, true
		}
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		inst, ok, err := s.narStore.Get(strings.TrimSpace(input.ID))
		if err != nil {
			return immediate(applicationError(request.ID, "NAR_INSTALLATION_GET_FAILED", err)), true
		}
		if !ok {
			return immediate(notFound(request.ID, "NAR_INSTALLATION_NOT_FOUND", "NAR-Installation wurde nicht gefunden.")), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"installation": inst, "components": inst.Components})), true

	case "nar.components.list":
		if result, denied := require("nelvi.bundles.read"); denied {
			return result, true
		}
		var input struct {
			EnabledOnly bool `json:"enabledOnly"`
		}
		if len(request.Params) > 0 {
			if err := decode(request.Params, &input); err != nil {
				return immediate(invalidParams(request.ID, err)), true
			}
		}
		items, err := s.narStore.Components(input.EnabledOnly)
		if err != nil {
			return immediate(applicationError(request.ID, "NAR_COMPONENT_LIST_FAILED", err)), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"components": items})), true

	case "nar.artifacts.capabilities":
		if result, denied := require("nelvi.bundles.read"); denied {
			return result, true
		}
		// Global NAR installations affect all tenants: only technical platform
		// administrators with both file and bundle permissions may install.
		permissionAuthority2, permissionAuthorityErr2 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr2 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr2)), true
		}
		if !permissionAuthority2.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority2.User
		return immediate(protocol.OK(request.ID, map[string]any{
			"canInstallFromFile": technicalAdmin(user) && authz.DecideSnapshot(permissionAuthority2, "nelvi.bundles.manage").Allowed && authz.DecideSnapshot(permissionAuthority2, "nelvi.files.use").Allowed,
		})), true

	case "nar.artifacts.inspect":
		if result, denied := require("nelvi.bundles.manage"); denied {
			return result, true
		}
		if !technicalAdmin(user) {
			return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
		}
		var input struct {
			FileID string `json:"fileId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		item, raw, failure := s.readUploadedNARArtifact(rc.Context, request, user, input.FileID)
		if failure != nil {
			return immediate(*failure), true
		}
		preview, err := narstore.InspectArtifact(item.Name, raw)
		if err != nil {
			return immediate(failureResponse(request.ID, protocol.Error{Code: "NAR_ARTIFACT_INVALID", Message: err.Error(), Category: "validation", Retryable: false}, err)), true
		}
		current, exists, err := s.narStore.Get(preview.ID)
		if err != nil {
			return immediate(applicationError(request.ID, "NAR_INSTALLATION_GET_FAILED", err)), true
		}
		operation, canInstall, currentSHA, currentVersion := "install", true, "", ""
		if exists {
			currentSHA, currentVersion = current.SHA256, current.Version
			switch {
			case current.ArtifactKind != preview.ArtifactKind || current.SourceType != narstore.SourceTypeManual || !current.Replaceable:
				operation, canInstall = "blocked", false
			case current.SHA256 == preview.SHA256 && current.Status == "broken":
				operation = "repair"
			case current.SHA256 == preview.SHA256:
				operation = "reinstall"
			default:
				operation = "update"
			}
		}
		publisherTrust, permissionErr := s.previewLocalPublisher(rc.Context, user, preview, raw)
		if permissionErr != nil {
			return immediate(stateFailure(request.ID, permissionErr)), true
		}
		if publisherTrust != nil && publisherTrust.Status == "blocked" {
			canInstall = false
		}
		return immediate(protocol.OK(request.ID, map[string]any{
			"fileId": item.ID, "fileName": item.Name, "artifact": preview, "components": preview.Components,
			"operation": operation, "canInstall": canInstall, "currentSha256": currentSHA, "currentVersion": currentVersion,
			"oauthApprovalRequired": oauthInstallNeedsApproval(preview.Components, current.Components),
			"publisherTrust":        publisherTrust,
		})), true

	case "nar.artifacts.install", "nar.bundles.install":
		if result, denied := require("nelvi.bundles.manage"); denied {
			return result, true
		}
		if !technicalAdmin(user) {
			return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
		}
		s.repositoryInstallMu.Lock()
		defer s.repositoryInstallMu.Unlock()
		var input struct {
			FileID                      string  `json:"fileId"`
			ExpectedSHA256              string  `json:"expectedSha256"`
			ExpectedCurrentSHA256       *string `json:"expectedCurrentSha256"`
			ApproveOAuth                bool    `json:"approveOAuth"`
			ApprovePublisherFingerprint string  `json:"approvePublisherFingerprint"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		var item store.FileRecord
		var raw []byte
		if rc.nativeInstall != nil {
			name, bytes, err := s.narStore.ReadNativeInstallArtifact(rc.nativeInstall.StageKey, rc.nativeInstall.ArtifactSHA256)
			if err != nil {
				return immediate(applicationError(request.ID, "NATIVE_INSTALL_STAGE_FAILED", err)), true
			}
			item.Name = name
			raw = bytes
		} else {
			var failure *protocol.Response
			item, raw, failure = s.readUploadedNARArtifact(rc.Context, request, user, input.FileID)
			if failure != nil {
				return immediate(*failure), true
			}
		}
		// Pin inspected bytes, not just a mutable FileID. Legacy form-based
		// clients without a preview can still install without the optional pin.
		if expected := strings.ToLower(strings.TrimSpace(input.ExpectedSHA256)); expected != "" {
			digest := sha256.Sum256(raw)
			if expected != hex.EncodeToString(digest[:]) {
				return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "NAR_ARTIFACT_CHANGED", Message: "Das NAR-Artefakt hat sich seit der Vorschau geändert. Bitte erneut prüfen.", Category: "conflict", Retryable: false})), true
			}
		}
		preview, inspectErr := narstore.InspectArtifact(item.Name, raw)
		if inspectErr != nil {
			return immediate(failureResponse(request.ID, protocol.Error{Code: "NAR_ARTIFACT_INVALID", Message: inspectErr.Error(), Category: "validation", Retryable: false}, inspectErr)), true
		}
		guard, lockErr := s.locks.Acquire(rc.Context, "nar.component-store")
		if lockErr != nil {
			return immediate(lockFailure(request.ID, lockErr)), true
		}
		parentContext := rc.Context
		rc.Context = guard.Context()
		unlock := func() { guard.Release(); rc.Context = parentContext }
		defer unlock()
		if result, denied := require("nelvi.bundles.manage"); denied {
			return result, true
		}
		if !technicalAdmin(user) {
			return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
		}
		current, exists, getErr := s.narStore.Get(preview.ID)
		if getErr != nil {
			unlock()
			return immediate(applicationError(request.ID, "NAR_INSTALLATION_GET_FAILED", getErr)), true
		}
		if exists && (current.SourceType != narstore.SourceTypeManual || current.ArtifactKind != preview.ArtifactKind || !current.Replaceable) {
			unlock()
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "NAR_INSTALLATION_CONFLICT", Message: "Existing package is managed, not replaceable, or has a different artifact kind.", Category: "conflict", Retryable: false})), true
		}
		if oauthInstallNeedsApproval(preview.Components, current.Components) &&
			(!input.ApproveOAuth || input.ExpectedCurrentSHA256 == nil || !strings.EqualFold(input.ExpectedSHA256, preview.SHA256)) {
			unlock()
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "OAUTH_INTEGRATION_APPROVAL_REQUIRED", Message: "OAuth-Integrationen im Installationsdialog prüfen und bestätigen.", Category: "permission"})), true
		}
		if failure := s.confirmLocalPublisher(rc, user, preview, raw, input.ExpectedSHA256, input.ExpectedCurrentSHA256, current.SHA256, input.ApprovePublisherFingerprint); failure != nil {
			unlock()
			return immediate(*failure), true
		}
		if err := s.queueNativeInstall(rc, user, preview, preview, raw, "", current.SHA256); err != nil {
			unlock()
			return immediate(nativeImagePreparationFailed(request.ID, err)), true
		}
		if err := s.prepareNativeArtifactImages(rc, user, preview, raw, ""); err != nil {
			unlock()
			return immediate(nativeImagePreparationFailed(request.ID, err)), true
		}
		if err := lockservice.ContextError(guard.Context()); err != nil {
			return immediate(guardFailure(request.ID, err)), true
		}
		var inst narstore.Installation
		var err error
		if user.OrganizationID != "" {
			// Keep the package commit and organization grant in one compensated
			// operation. A failed grant restores the previous NAR state, including
			// upgrades and their prior rollback slot.
			inst, err = s.narStore.InstallManualWithNativePublications(rc.Context, item.Name, raw, request.Method == "nar.bundles.install", input.ExpectedCurrentSHA256, func(inst narstore.Installation) error {
				_, assignErr := s.store.AssignOrganizationBundle(rc.Context, user.OrganizationID, inst.ID, inst.BundleID, true)
				return assignErr
			}, rc.nativeAPKPublications)
		} else {
			inst, err = s.narStore.InstallManualWithNativePublications(rc.Context, item.Name, raw, request.Method == "nar.bundles.install", input.ExpectedCurrentSHA256, nil, rc.nativeAPKPublications)
		}
		unlock()
		if errors.Is(err, narstore.ErrInstallationChanged) {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "NAR_INSTALLATION_CHANGED", Message: "The installed package changed since inspection. Inspect it again before installing.", Category: "conflict", Retryable: false})), true
		}
		if err != nil {
			return immediate(failureResponse(request.ID, protocol.Error{Code: "NAR_ARTIFACT_INSTALL_FAILED", Message: err.Error(), Category: "conflict", Retryable: false}, err)), true
		}
		s.wakeNARRuntimes()
		s.broadcastNARInstallation("installed", inst)
		s.provisionInstalledOAuth(rc, user, inst)
		return immediate(protocol.OK(request.ID, map[string]any{"installation": inst, "components": inst.Components})), true

	case "nar.installations.rollback":
		if result, denied := require("nelvi.bundles.manage"); denied {
			return result, true
		}
		if !technicalAdmin(user) {
			return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
		}
		var input struct {
			ID                    string `json:"id"`
			ExpectedSHA256        string `json:"expectedSha256,omitempty"`
			ExpectedCurrentSHA256 string `json:"expectedCurrentSha256,omitempty"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		// All package-changing calls on this node share the same lock, including
		// repository upgrades. Rollback cannot interleave with installation.
		guard, lockErr := s.locks.Acquire(rc.Context, "nar.component-store")
		if lockErr != nil {
			return immediate(lockFailure(request.ID, lockErr)), true
		}
		parentContext := rc.Context
		rc.Context = guard.Context()
		unlock := func() { guard.Release(); rc.Context = parentContext }
		defer unlock()
		if result, denied := require("nelvi.bundles.manage"); denied {
			return result, true
		}
		if !technicalAdmin(user) {
			return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
		}
		id := strings.TrimSpace(input.ID)
		current, preview, raw, err := s.narStore.RollbackArtifact(id)
		if err == nil && ((input.ExpectedSHA256 != "" && input.ExpectedSHA256 != preview.SHA256) || (input.ExpectedCurrentSHA256 != "" && input.ExpectedCurrentSHA256 != current.SHA256)) {
			err = narstore.ErrInstallationChanged
		}
		if err == nil {
			if err = s.queueNativeInstall(rc, user, preview, preview, raw, "", current.SHA256); err != nil {
				unlock()
				return immediate(nativeImagePreparationFailed(request.ID, err)), true
			}
			if err = s.prepareNativeArtifactImages(rc, user, preview, raw, ""); err != nil {
				unlock()
				return immediate(nativeImagePreparationFailed(request.ID, err)), true
			}
		}
		if err := lockservice.ContextError(guard.Context()); err != nil {
			return immediate(guardFailure(request.ID, err)), true
		}
		var inst narstore.Installation
		if err == nil {
			inst, err = s.narStore.RollbackWithPrecondition(rc.Context, id, current.SHA256, preview.SHA256)
		}
		unlock()
		if err != nil {
			return immediate(failureResponse(request.ID, protocol.Error{Code: "NAR_ROLLBACK_FAILED", Message: err.Error(), Category: "conflict", Retryable: false}, err)), true
		}
		s.wakeNARRuntimes()
		s.broadcastNARInstallation("installed", inst)
		s.provisionInstalledOAuth(rc, user, inst)
		return immediate(protocol.OK(request.ID, map[string]any{"installation": inst, "components": inst.Components})), true

	case "nar.installations.enable", "nar.installations.disable", "nar.bundles.enable", "nar.bundles.disable":
		if result, denied := require("nelvi.bundles.manage"); denied {
			return result, true
		}
		if !technicalAdmin(user) {
			return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
		}
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		enabled := request.Method == "nar.installations.enable" || request.Method == "nar.bundles.enable"
		guard, lockErr := s.locks.Acquire(rc.Context, "nar.component-store")
		if lockErr != nil {
			return immediate(lockFailure(request.ID, lockErr)), true
		}
		parentContext := rc.Context
		rc.Context = guard.Context()
		unlock := func() { guard.Release(); rc.Context = parentContext }
		defer unlock()
		if result, denied := require("nelvi.bundles.manage"); denied {
			return result, true
		}
		if !technicalAdmin(user) {
			return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
		}
		if err := lockservice.ContextError(guard.Context()); err != nil {
			return immediate(guardFailure(request.ID, err)), true
		}
		inst, err := s.narStore.SetEnabled(rc.Context, strings.TrimSpace(input.ID), enabled)
		unlock()
		if err != nil {
			return immediate(failureResponse(request.ID, protocol.Error{Code: "NAR_ARTIFACT_STATE_FAILED", Message: err.Error(), Category: "conflict", Retryable: false}, err)), true
		}
		s.wakeNARRuntimes()
		s.broadcastNARInstallation("state", inst)
		if enabled {
			s.provisionInstalledOAuth(rc, user, inst)
		}
		return immediate(protocol.OK(request.ID, map[string]any{"installation": inst})), true

	case "nar.installations.uninstall", "nar.bundles.uninstall":
		if result, denied := require("nelvi.bundles.manage"); denied {
			return result, true
		}
		if !technicalAdmin(user) {
			return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
		}
		var input struct {
			ID              string `json:"id"`
			DeleteArtifacts bool   `json:"deleteArtifacts"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		guard, lockErr := s.locks.Acquire(rc.Context, "nar.component-store")
		if lockErr != nil {
			return immediate(lockFailure(request.ID, lockErr)), true
		}
		parentContext := rc.Context
		rc.Context = guard.Context()
		unlock := func() { guard.Release(); rc.Context = parentContext }
		defer unlock()
		if result, denied := require("nelvi.bundles.manage"); denied {
			return result, true
		}
		if !technicalAdmin(user) {
			return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
		}
		if err := lockservice.ContextError(guard.Context()); err != nil {
			return immediate(guardFailure(request.ID, err)), true
		}
		// Persist cleanup intent before touching NAR state. Dispatch is serialized
		// by this same lifecycle guard and verifies that the generation is absent.
		current, exists, err := s.narStore.Get(strings.TrimSpace(input.ID))
		if err != nil {
			return immediate(stateFailure(request.ID, err)), true
		}
		if exists {
			if err := s.enqueueInstalledOAuthCleanup(rc.Context, current); err != nil {
				return immediate(stateFailure(request.ID, err)), true
			}
		}
		inst, err := s.narStore.UninstallWithFinalize(rc.Context, strings.TrimSpace(input.ID), input.DeleteArtifacts, func(inst narstore.Installation) error {
			_, cleanupErr := s.store.UnassignAllOrganizationBundlesByInstallation(rc.Context, inst.ID)
			return cleanupErr
		})
		unlock()
		if err != nil {
			return immediate(failureResponse(request.ID, protocol.Error{Code: "NAR_ARTIFACT_UNINSTALL_FAILED", Message: err.Error(), Category: "conflict", Retryable: false}, err)), true
		}
		s.wakeNARRuntimes()
		s.broadcastNARInstallation("uninstalled", inst)
		return immediate(protocol.OK(request.ID, map[string]any{"installation": inst})), true
	}
	return dispatchResult{}, false
}
