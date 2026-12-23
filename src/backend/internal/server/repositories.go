package server

import (
	"nelvi/internal/authz"

	"errors"
	"fmt"
	"strings"
	"time"

	"nelvi/internal/narstore"
	"nelvi/internal/protocol"
	"nelvi/internal/repository"
	"nelvi/internal/store"
)

func (s *Server) dispatchRepositories(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	r := rc.request
	require := func(p string) (dispatchResult, bool) {
		permissionAuthority1, permissionAuthorityErr1 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr1 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr1)), true
		}
		if !permissionAuthority1.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority1.User
		if authz.DecideSnapshot(permissionAuthority1, p).Allowed {
			return dispatchResult{}, false
		}
		return immediate(permissionDenied(r.ID, p)), true
	}
	switch r.Method {
	case "repositories.list", "repositories.catalog", "repositories.sync-status":
		if x, d := require("nelvi.repositories.read"); d {
			return x, true
		}
		if r.Method == "repositories.list" {
			return immediate(protocol.OK(r.ID, map[string]any{"repositories": s.repositories.Sources(), "localPublisherTrust": s.repositories.LocalPublisherSource()})), true
		}
		if r.Method == "repositories.sync-status" {
			updates, err := s.repositoryUpdates()
			if err != nil {
				return immediate(applicationError(r.ID, "REPOSITORY_SYNC_STATUS_FAILED", err)), true
			}
			s.repositorySyncMu.Lock()
			last := s.repositorySyncLast
			s.repositorySyncMu.Unlock()
			status := RepositorySyncStatusView{Enabled: s.cfg.RepositorySyncInterval > 0, IntervalSeconds: int64(s.cfg.RepositorySyncInterval / time.Second), UpdateCount: len(updates), Updates: updates}
			if !last.IsZero() {
				status.LastCheck = last.Format(time.RFC3339)
			}
			return immediate(protocol.OK(r.ID, status)), true
		}
		return immediate(protocol.OK(r.ID, map[string]any{"entries": s.repositories.Catalog()})), true
	case "repositories.add":
		if x, d := require("nelvi.repositories.manage"); d {
			return x, true
		}
		var in struct {
			Name string `json:"name"`
			URL  string `json:"url"`
		}
		if err := decode(r.Params, &in); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		src, err := s.repositories.Add(in.Name, in.URL)
		if err != nil {
			return immediate(failureResponse(r.ID, protocol.Error{Code: "REPOSITORY_ADD_FAILED", Message: err.Error(), Category: "validation"}, err)), true
		}
		return immediate(protocol.OK(r.ID, map[string]any{"repository": src})), true
	case "repositories.remove", "repositories.refresh":
		if x, d := require("nelvi.repositories.manage"); d {
			return x, true
		}
		var in struct {
			ID string `json:"id"`
		}
		if err := decode(r.Params, &in); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		if r.Method == "repositories.remove" {
			if err := s.repositories.Remove(strings.TrimSpace(in.ID)); err != nil {
				return immediate(failureResponse(r.ID, protocol.Error{Code: "REPOSITORY_REMOVE_FAILED", Message: err.Error(), Category: "conflict"}, err)), true
			}
			return immediate(protocol.OK(r.ID, map[string]any{"removed": true})), true
		}
		src, err := s.repositories.Refresh(strings.TrimSpace(in.ID))
		if err != nil {
			return immediate(failureResponse(r.ID, protocol.Error{Code: "REPOSITORY_REFRESH_FAILED", Message: err.Error(), Category: "application", Retryable: true}, err)), true
		}
		return immediate(protocol.OK(r.ID, map[string]any{"repository": src})), true
	case "repositories.trust-key", "repositories.untrust-key", "repositories.trust-policy":
		if x, d := require("nelvi.repositories.manage"); d {
			return x, true
		}
		if !technicalAdmin(user) {
			return immediate(permissionDenied(r.ID, "nelvi.platform.manage")), true
		}
		var in struct {
			ID        string `json:"id"`
			Publisher string `json:"publisher"`
			KeyID     string `json:"keyId"`
			PublicKey string `json:"publicKey"`
			Mode      string `json:"mode"`
		}
		if err := decode(r.Params, &in); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		// Trust changes are serialized with installs on this Core so a key
		// cannot be revoked between final verification and installation.
		s.repositoryInstallMu.Lock()
		defer s.repositoryInstallMu.Unlock()
		var src repository.Source
		var err error
		switch r.Method {
		case "repositories.trust-key":
			src, err = s.repositories.TrustKey(in.ID, in.Publisher, in.KeyID, in.PublicKey)
		case "repositories.untrust-key":
			src, err = s.repositories.UntrustKey(in.ID, in.Publisher, in.KeyID)
		case "repositories.trust-policy":
			src, err = s.repositories.SetTrustMode(in.ID, in.Mode)
		}
		if err != nil {
			return immediate(failureResponse(r.ID, protocol.Error{Code: "REPOSITORY_TRUST_FAILED", Message: err.Error(), Category: "validation"}, err)), true
		}
		return immediate(protocol.OK(r.ID, map[string]any{"repository": src})), true
	case "repositories.install":
		if x, d := require("nelvi.repositories.manage"); d {
			return x, true
		}
		if !technicalAdmin(user) {
			return immediate(permissionDenied(r.ID, "nelvi.platform.manage")), true
		}
		var in struct {
			RepositoryID          string  `json:"repositoryId"`
			EntryID               string  `json:"entryId"`
			PreviewOAuth          bool    `json:"previewOAuth"`
			ApproveOAuth          bool    `json:"approveOAuth"`
			ExpectedSHA256        string  `json:"expectedSha256"`
			ExpectedCurrentSHA256 *string `json:"expectedCurrentSha256"`
		}
		if err := decode(r.Params, &in); err != nil {
			return immediate(invalidParams(r.ID, err)), true
		}
		// Serialize repository installs on this node to avoid two concurrent
		// version decisions based on the same stale installation state.
		s.repositoryInstallMu.Lock()
		defer s.repositoryInstallMu.Unlock()
		entry, ok := s.repositories.Entry(in.RepositoryID, in.EntryID)
		if !ok {
			return immediate(notFound(r.ID, "REPOSITORY_ENTRY_NOT_FOUND", "Repository-Eintrag wurde nicht gefunden.")), true
		}
		// The UI is advisory. Enforce stable identity and version precedence
		// on the server before allowing a remote catalog to replace a package.
		existing, present, err := s.narStore.Get(entry.ID)
		if err != nil {
			return immediate(failureResponse(r.ID, protocol.Error{Code: "REPOSITORY_INSTALL_CHECK_FAILED", Message: err.Error(), Category: "application"}, err)), true
		}
		if err := checkRepositoryUpgrade(entry, existing, present); err != nil {
			return immediate(failureResponse(r.ID, protocol.Error{Code: "REPOSITORY_VERSION_CONFLICT", Message: err.Error(), Category: "conflict"}, err)), true
		}
		var name string
		var raw []byte
		if rc.nativeInstall != nil {
			name, raw, err = s.narStore.ReadNativeInstallArtifact(rc.nativeInstall.StageKey, rc.nativeInstall.ArtifactSHA256)
			if err == nil && entry.SHA256 != "" && !strings.EqualFold(entry.SHA256, rc.nativeInstall.ArtifactSHA256) {
				err = errors.New("repository catalog artifact changed")
			}
		} else {
			name, raw, err = s.repositories.Download(entry)
		}
		if err != nil {
			return immediate(failureResponse(r.ID, protocol.Error{Code: "REPOSITORY_ARTIFACT_DOWNLOAD_FAILED", Message: err.Error(), Category: "application", Retryable: true}, err)), true
		}
		preview, err := narstore.InspectArtifact(name, raw)
		if err != nil {
			return immediate(failureResponse(r.ID, protocol.Error{Code: "REPOSITORY_ARTIFACT_INVALID", Message: err.Error(), Category: "validation"}, err)), true
		}
		if preview.ID != entry.ID || preview.ArtifactKind != entry.Kind || preview.Version != entry.Version {
			return immediate(protocol.FailWith(r.ID, protocol.Error{Code: "REPOSITORY_ARTIFACT_MISMATCH", Message: "Paket-ID, Typ oder Version stimmen nicht mit dem Repository-Index überein.", Category: "validation"})), true
		}
		// Trust is enforced on the Core, never delegated to the App Store UI.
		// A valid self-signature alone does not establish publisher identity.
		if err := s.repositories.VerifyArtifact(entry, raw); err != nil {
			return immediate(failureResponse(r.ID, protocol.Error{Code: "REPOSITORY_PUBLISHER_UNTRUSTED", Message: err.Error(), Category: "permission"}, err)), true
		}
		// A second check handles changes while the HTTPS download was in flight.
		existing, present, err = s.narStore.Get(entry.ID)
		if err != nil {
			return immediate(failureResponse(r.ID, protocol.Error{Code: "REPOSITORY_INSTALL_CHECK_FAILED", Message: err.Error(), Category: "application"}, err)), true
		}
		if err := checkRepositoryUpgrade(entry, existing, present); err != nil {
			return immediate(failureResponse(r.ID, protocol.Error{Code: "REPOSITORY_VERSION_CONFLICT", Message: err.Error(), Category: "conflict"}, err)), true
		}
		// Cross-entry and direct NAR mutations share the same node-wide lock.
		guard, lockErr := s.locks.Acquire(rc.Context, "nar.component-store")
		if lockErr != nil {
			return immediate(lockFailure(r.ID, lockErr)), true
		}
		parentContext := rc.Context
		rc.Context = guard.Context()
		unlock := func() { guard.Release(); rc.Context = parentContext }
		defer unlock()
		if result, denied := require("nelvi.repositories.manage"); denied {
			return result, true
		}
		if !technicalAdmin(user) {
			return immediate(permissionDenied(r.ID, "nelvi.platform.manage")), true
		}
		// Recheck while holding the lock: another local API could have changed
		// this installation between the prior check and activation.
		existing, present, err = s.narStore.Get(entry.ID)
		if err != nil {
			unlock()
			return immediate(applicationError(r.ID, "REPOSITORY_INSTALL_CHECK_FAILED", err)), true
		}
		if err := checkRepositoryUpgrade(entry, existing, present); err != nil {
			unlock()
			return immediate(failureResponse(r.ID, protocol.Error{Code: "REPOSITORY_VERSION_CONFLICT", Message: err.Error(), Category: "conflict"}, err)), true
		}
		if in.ApproveOAuth && (!strings.EqualFold(in.ExpectedSHA256, preview.SHA256) || in.ExpectedCurrentSHA256 == nil) {
			unlock()
			return immediate(protocol.FailWith(r.ID, protocol.Error{Code: "NAR_ARTIFACT_CHANGED", Message: "Paket hat sich seit der Prüfung geändert.", Category: "conflict"})), true
		}
		if oauthInstallNeedsApproval(preview.Components, existing.Components) && !in.ApproveOAuth {
			unlock()
			if in.PreviewOAuth {
				return immediate(protocol.OK(r.ID, map[string]any{"oauthApproval": true, "artifact": preview, "currentSha256": existing.SHA256})), true
			}
			return immediate(protocol.FailWith(r.ID, protocol.Error{Code: "OAUTH_INTEGRATION_APPROVAL_REQUIRED", Message: "OAuth-Integrationen im Installationsdialog prüfen und bestätigen.", Category: "permission"})), true
		}
		if err := s.queueNativeInstall(rc, user, preview, preview, raw, entry.RepositoryID, existing.SHA256); err != nil {
			unlock()
			return immediate(nativeImagePreparationFailed(r.ID, err)), true
		}
		if err := s.prepareNativeArtifactImages(rc, user, preview, raw, entry.RepositoryID); err != nil {
			unlock()
			return immediate(nativeImagePreparationFailed(r.ID, err)), true
		}
		inst, err := s.narStore.InstallManualWithNativePublications(rc.Context, name, raw, false, in.ExpectedCurrentSHA256, nil, rc.nativeAPKPublications)
		unlock()
		if errors.Is(err, narstore.ErrInstallationChanged) {
			return immediate(protocol.FailWith(r.ID, protocol.Error{Code: "NAR_INSTALLATION_CHANGED", Message: "Installation hat sich seit der Prüfung geändert.", Category: "conflict"})), true
		}
		if err != nil {
			return immediate(failureResponse(r.ID, protocol.Error{Code: "REPOSITORY_ARTIFACT_INSTALL_FAILED", Message: err.Error(), Category: "validation"}, err)), true
		}
		s.wakeNARRuntimes()
		s.broadcastNARInstallation("installed", inst)
		s.provisionInstalledOAuth(rc, user, inst)
		return immediate(protocol.OK(r.ID, map[string]any{"installation": inst})), true
	}
	return dispatchResult{}, false
}

// checkRepositoryUpgrade is intentionally server-side; clients cannot force a
// downgrade or overwrite a distribution-managed, non-replaceable artifact.
func checkRepositoryUpgrade(entry repository.Entry, existing narstore.Installation, present bool) error {
	if !present {
		return nil
	}
	if existing.ArtifactKind != entry.Kind && !(entry.Kind == "app" && existing.ArtifactKind == "bundle" && hasEmbeddedApp(existing, entry.ID)) {
		return fmt.Errorf("installed package %s has type %s (catalog: %s)", entry.ID, existing.ArtifactKind, entry.Kind)
	}
	if !existing.Replaceable {
		return fmt.Errorf("installed package %s cannot be replaced", entry.ID)
	}
	cmp, err := repository.CompareVersions(entry.Version, existing.Version)
	if err != nil {
		return err
	}
	if cmp <= 0 {
		return fmt.Errorf("catalog version %s is not newer than installed version %s", entry.Version, existing.Version)
	}
	return nil
}

// A prior auto-bundle may own the same NAPP on subsequent updates.
func hasEmbeddedApp(installation narstore.Installation, appID string) bool {
	for _, component := range installation.Components {
		if component.ID == appID && component.Kind == "app" {
			return true
		}
	}
	return false
}
