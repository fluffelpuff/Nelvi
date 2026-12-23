package repository

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	"nelvi/internal/nar"
)

// LocalPublisherScope is a trust scope, not a catalog or remote repository.
const LocalPublisherScope = "local-publishers"

var (
	ErrLocalPublisherRejected     = errors.New("local publisher key is revoked, colliding or invalid")
	ErrLocalPublisherConfirmation = errors.New("local publisher confirmation required")
)

type LocalPublisherPreview struct {
	Publisher   string `json:"publisher"`
	KeyID       string `json:"keyId"`
	Fingerprint string `json:"fingerprint"`
	Status      string `json:"status"`
}

func localCandidate(doc *nar.Document) (PublisherKey, error) {
	if doc.Signature == nil || doc.Signature.Algorithm != "ed25519" || strings.TrimSpace(doc.Metadata.Publisher) == "" || len(doc.Metadata.Publisher) > 160 || strings.ContainsAny(doc.Metadata.Publisher, "\r\n") || !nar.ValidIdentifier(doc.Signature.KeyID) {
		return PublisherKey{}, ErrLocalPublisherRejected
	}
	sum := sha256.Sum256(doc.Signature.PublicKey)
	return PublisherKey{Publisher: doc.Metadata.Publisher, KeyID: doc.Signature.KeyID, PublicKey: hex.EncodeToString(doc.Signature.PublicKey), Fingerprint: hex.EncodeToString(sum[:])}, nil
}

// Caller holds the canonical repository lock. A removed key cannot be silently
// reintroduced by local installation; an existing key ID cannot be substituted.
func (s *Service) localKeyRejectedLocked(candidate PublisherKey) bool {
	for _, key := range s.st.RevokedLocalPublisherKeys {
		if key.Fingerprint == candidate.Fingerprint || (key.Publisher == candidate.Publisher && key.KeyID == candidate.KeyID) {
			return true
		}
	}
	collides := func(keys []PublisherKey) bool {
		for _, key := range keys {
			if key.Publisher == candidate.Publisher && key.KeyID == candidate.KeyID && key.PublicKey != candidate.PublicKey {
				return true
			}
		}
		return false
	}
	if collides(s.st.LocalPublisherKeys) {
		return true
	}
	for _, source := range s.st.Sources {
		if collides(source.TrustedKeys) {
			return true
		}
	}
	return false
}

func (s *Service) localPublisherStatusLocked(doc *nar.Document, key PublisherKey) string {
	if s.localKeyRejectedLocked(key) {
		return "blocked"
	}
	for _, old := range s.st.LocalPublisherKeys {
		if matchesPublisherKey(doc, old) {
			return "trusted"
		}
	}
	for _, source := range s.st.Sources {
		if !source.Enabled || source.Builtin || source.TrustMode != TrustRequired {
			continue
		}
		for _, old := range source.TrustedKeys {
			if matchesPublisherKey(doc, old) {
				return "trusted"
			}
		}
	}
	return "confirmation-required"
}

func (s *Service) PreviewLocalPublisher(raw []byte) (LocalPublisherPreview, error) {
	doc, err := nar.Decode(raw)
	if err != nil {
		return LocalPublisherPreview{Status: "blocked"}, err
	}
	key, err := localCandidate(doc)
	if err != nil {
		return LocalPublisherPreview{Status: "blocked"}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return LocalPublisherPreview{Publisher: key.Publisher, KeyID: key.KeyID, Fingerprint: key.Fingerprint, Status: s.localPublisherStatusLocked(doc, key)}, nil
}

// ConfirmLocalPublisher is only called by the authorized local installation
// handler after the administrator has confirmed the exact inspected artifact.
// A worker must never call this method to recreate a missing trust anchor.
func (s *Service) ConfirmLocalPublisher(raw []byte, expectedSHA, fingerprint string) error {
	sum := sha256.Sum256(raw)
	doc, err := nar.Decode(raw)
	if err != nil {
		return err
	}
	key, err := localCandidate(doc)
	if err != nil {
		return err
	}
	if expectedSHA != hex.EncodeToString(sum[:]) || fingerprint != key.Fingerprint {
		return ErrLocalPublisherConfirmation
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch s.localPublisherStatusLocked(doc, key) {
	case "blocked":
		return ErrLocalPublisherRejected
	case "trusted":
		return nil
	}
	old := s.st.LocalPublisherKeys
	s.st.LocalPublisherKeys = append(append([]PublisherKey(nil), old...), key)
	if err := s.saveLocked(); err != nil {
		s.st.LocalPublisherKeys = old
		return err
	}
	return nil
}

func (s *Service) localPublisherSourceLocked() Source {
	return Source{ID: LocalPublisherScope, Name: "Local publishers", Provider: "local-publishers", Enabled: true, TrustMode: TrustRequired, TrustedKeys: append([]PublisherKey(nil), s.st.LocalPublisherKeys...)}
}
func (s *Service) LocalPublisherSource() Source {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.localPublisherSourceLocked()
}

func (s *Service) revokeLocalPublisherLocked(publisher, keyID string) (Source, error) {
	for i, key := range s.st.LocalPublisherKeys {
		if key.Publisher != publisher || key.KeyID != keyID {
			continue
		}
		old, revoked := s.st.LocalPublisherKeys, s.st.RevokedLocalPublisherKeys
		s.st.LocalPublisherKeys = append(append([]PublisherKey(nil), old[:i]...), old[i+1:]...)
		s.st.RevokedLocalPublisherKeys = append(append([]PublisherKey(nil), revoked...), key)
		if err := s.saveLocked(); err != nil {
			s.st.LocalPublisherKeys = old
			s.st.RevokedLocalPublisherKeys = revoked
			return Source{}, err
		}
		return s.localPublisherSourceLocked(), nil
	}
	return Source{}, errors.New("local publisher key not found")
}
