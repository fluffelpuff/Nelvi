package server

import (
	"errors"
	"reflect"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/repository"
)

// Derive the exact app-scoped APK requests from the trusted original NAR.
// A repository may not alter native app component bytes or the signed install declaration. APK repository
// trust is a separate authority; NAR publisher trust does not approve APK keys.
func (s *Server) trustedNativeAPKDeclarations(preview narstore.ArtifactPreview, raw []byte, repositoryID string) ([]nar.NativeInstallDeclaration, repository.PublisherKey, string, error) {
	var zero repository.PublisherKey
	if s.repositories == nil || len(raw) == 0 {
		return nil, zero, "", errors.New("native APK publisher trust unavailable")
	}
	original, err := narstore.InspectArtifact("", raw)
	if err != nil {
		return nil, zero, "", err
	}
	if !original.Signed || !original.NativeInstallV2 || !preview.NativeInstallV2 || original.ID != preview.ID || len(original.NativeInstallDeclarations) == 0 || !reflect.DeepEqual(original.NativeInstallDeclarations, preview.NativeInstallDeclarations) {
		return nil, zero, "", errors.New("native APK declaration differs from signed artifact")
	}
	key, source, err := s.repositories.NativePublisherTrust(raw, repositoryID)
	if err != nil {
		return nil, zero, "", err
	}
	if !s.repositories.NativePublisherKeyCurrent(source, key.Publisher, key.Fingerprint) {
		return nil, zero, "", errors.New("native APK publisher trust changed")
	}
	return original.NativeInstallDeclarations, key, source, nil
}
