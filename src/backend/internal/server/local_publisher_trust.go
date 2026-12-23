package server

import (
	"context"
	"errors"
	"nelvi/internal/authz"
	"strings"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/protocol"
	"nelvi/internal/repository"
	"nelvi/internal/store"
)

func requiresLocalPublisherTrust(preview narstore.ArtifactPreview) bool {
	if preview.NativeInstallV2 {
		return true
	}
	if len(preview.NativeImages) == 0 {
		return false
	}
	if preview.Signed {
		return true
	}
	for _, spec := range preview.NativeImages {
		if nar.IsNativeBuildReference(spec.Image) {
			return true
		}
	}
	return false
}

func (s *Server) previewLocalPublisher(ctx context.Context, user store.PublicUser, preview narstore.ArtifactPreview, raw []byte) (*repository.LocalPublisherPreview, error) {
	if !requiresLocalPublisherTrust(preview) {
		return nil, nil
	}
	if s.repositories == nil {
		return &repository.LocalPublisherPreview{Status: "blocked"}, nil
	}
	result, err := s.repositories.PreviewLocalPublisher(raw)
	authority, authorityErr := s.store.AuthorizationSnapshot(ctx, user.ID, user.OrganizationID, "")
	if authorityErr != nil {
		return nil, authorityErr
	}
	if err != nil || (result.Status == "confirmation-required" && !authz.DecideSnapshot(authority, "nelvi.repositories.manage").Allowed) {
		result.Status = "blocked"
	}
	return &result, nil
}

func localPublisherFailure(id, code, message string) *protocol.Response {
	response := protocol.FailWith(id, protocol.Error{Code: code, Message: message, Category: "permission", Retryable: false})
	return &response
}

// Only the interactive file-install request may establish trust, after the
// exact uploaded and current installed revisions have been pinned. Worker
// replay must check the existing anchor, never repeat a revoked approval.
func (s *Server) confirmLocalPublisher(rc *requestContext, user store.PublicUser, preview narstore.ArtifactPreview, raw []byte, expectedSHA string, expectedCurrent *string, currentSHA, fingerprint string) *protocol.Response {
	trust, readErr := s.previewLocalPublisher(rc.Context, user, preview, raw)
	if readErr != nil {
		response := stateFailure(rc.request.ID, readErr)
		return &response
	}
	if trust == nil || trust.Status == "trusted" {
		return nil
	}
	id := rc.request.ID
	if trust.Status == "blocked" {
		return localPublisherFailure(id, "NATIVE_PUBLISHER_TRUST_REJECTED", "Publisher key is invalid, revoked, conflicting or cannot be approved by this administrator.")
	}
	if rc.nativeInstall != nil || fingerprint == "" {
		return localPublisherFailure(id, "NATIVE_PUBLISHER_CONFIRMATION_REQUIRED", "Confirm the publisher key in the local package installation dialog.")
	}
	if expectedSHA != preview.SHA256 || expectedCurrent == nil || !strings.EqualFold(*expectedCurrent, currentSHA) || fingerprint != trust.Fingerprint {
		return localPublisherFailure(id, "NATIVE_PUBLISHER_CONFIRMATION_CHANGED", "Package or publisher changed. Inspect the package again.")
	}
	if err := s.repositories.ConfirmLocalPublisher(raw, expectedSHA, fingerprint); err != nil {
		switch {
		case errors.Is(err, repository.ErrLocalPublisherRejected):
			return localPublisherFailure(id, "NATIVE_PUBLISHER_TRUST_REJECTED", "Publisher key is revoked or conflicts with an existing key.")
		case errors.Is(err, repository.ErrLocalPublisherConfirmation):
			return localPublisherFailure(id, "NATIVE_PUBLISHER_CONFIRMATION_CHANGED", "Package or publisher changed. Inspect the package again.")
		default:
			return localPublisherFailure(id, "NATIVE_PUBLISHER_TRUST_FAILED", "Publisher approval could not be saved.")
		}
	}
	return nil
}
